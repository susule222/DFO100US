package main

import (
	"context"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// applyWisdomInventory uses the known native request/reply pair in isolation.
// The server supplies an authenticated owner, day/week and a new receipt;
// the client supplies only the slots and what it was displaying. The final
// panel initializer/wallet refresh is not wired.
func applyWisdomInventory(ctx context.Context, store *storage.Store, who storage.WisdomOwner, period storage.WisdomRunPeriod,
	rules catalog.LegacyWisdomRules, receipt string, body []byte,
) (events.WisdomState, []byte, error) {
	if store == nil || receipt == "" {
		return events.WisdomState{}, nil, fmt.Errorf("missing Wisdom inventory session")
	}
	req, err := protocol.DecodeWisdomInventoryAction(body)
	if err != nil {
		return events.WisdomState{}, nil, err
	}
	if req.Action == protocol.WisdomActionSwap && req.Source.Container != protocol.WisdomInventoryContainer {
		return events.WisdomState{}, nil, fmt.Errorf("unverified Wisdom swap direction")
	}
	var result []byte
	next, applied, err := store.MutateWisdomSimulator(ctx, who.Account, who.Role, who.Source, who.Season, "inv-"+receipt, func(st *events.WisdomState) error {
		if err := st.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		slot := int(req.Source.Slot)
		expected := catalog.WisdomItemID(req.Source.Item)
		switch req.Action {
		case protocol.WisdomActionSwap:
			a, b := req.Source, req.Destination
			expectedTo := catalog.WisdomItemID(b.Item)
			if b.Container == protocol.WisdomEquippedContainer {
				// Only project the action actually sent by the inventory
				// right-click path; removal-only input is unverified.
				if expected == 0 {
					return fmt.Errorf("empty Wisdom inventory source cannot equip")
				}
				if err := st.SwapEquipped(rules, slot, b.Slot, expected, expectedTo); err != nil {
					return err
				}
				name, _ := events.WisdomNativeEquippedSlot(b.Slot)
				b.Item = uint32(st.Equipment[name])
			} else {
				to := int(b.Slot)
				if err := st.SwapInventory(rules, slot, to, expected, expectedTo); err != nil {
					return err
				}
				b.Item = uint32(st.Inventory[to])
			}
			a.Item = uint32(st.Inventory[slot])
			result, err = protocol.WisdomInventorySwapAck(a, b)
			return err
		case protocol.WisdomActionDisassemble:
			if err := st.Disassemble(rules, slot, expected); err != nil {
				return err
			}
			result, err = protocol.WisdomDisassembleAck(req.Source.Slot)
			return err
		}
		return fmt.Errorf("not a supported Wisdom inventory action")
	})
	if err != nil || !applied {
		return next, nil, err // do not send a stale ACK or play a duplicate effect
	}
	return next, result, nil
}
