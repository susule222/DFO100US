package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	WisdomActionSwap         uint32 = 2
	WisdomActionDisassemble  uint32 = 3
	WisdomInventoryContainer uint32 = 1
	WisdomEquippedContainer  uint32 = 2
)

type WisdomInventoryRef struct {
	Container uint32
	Slot      uint32
	Item      uint32
}

type WisdomInventoryAction struct {
	Action              uint32
	Source, Destination WisdomInventoryRef
}

func validWisdomInventoryRef(p WisdomInventoryRef) bool {
	return p.Item <= 170 && ((p.Container == WisdomInventoryContainer && p.Slot < 48) ||
		(p.Container == WisdomEquippedContainer && p.Slot < 11))
}

// The seven-word swap is emitted at 0x14113B8EB and 0x14113C089.
// The latter sends two inventory rows (type 1). The former uses one
// inventory row and one equipment row (type 2). Disassemble emits three
// words at 0x14113B94F. Item parameters are expected IDs, not grants.
func DecodeWisdomInventoryAction(p []byte) (WisdomInventoryAction, error) {
	var action WisdomInventoryAction
	if len(p) < 8 || binary.LittleEndian.Uint32(p) != EventIDWisdomSimulator {
		return action, fmt.Errorf("invalid Wisdom inventory event")
	}
	get := func(i int) uint32 { return binary.LittleEndian.Uint32(p[i*4:]) }
	action.Action = get(1)
	switch action.Action {
	case WisdomActionSwap:
		if !legacyEventQuerySize(p, 32) {
			return WisdomInventoryAction{}, fmt.Errorf("invalid Wisdom swap length")
		}
		action.Source = WisdomInventoryRef{get(2), get(3), get(4)}
		action.Destination = WisdomInventoryRef{get(5), get(6), get(7)}
		if !validWisdomInventoryRef(action.Source) || !validWisdomInventoryRef(action.Destination) ||
			(action.Source.Container == action.Destination.Container && action.Source.Slot == action.Destination.Slot) ||
			(action.Source.Item == 0 && action.Destination.Item == 0) {
			return WisdomInventoryAction{}, fmt.Errorf("invalid Wisdom swap slots")
		}
	case WisdomActionDisassemble:
		if !legacyEventQuerySize(p, 16) {
			return WisdomInventoryAction{}, fmt.Errorf("invalid Wisdom disassembly length")
		}
		action.Source = WisdomInventoryRef{WisdomInventoryContainer, get(2), get(3)}
		if !validWisdomInventoryRef(action.Source) || action.Source.Item == 0 {
			return WisdomInventoryAction{}, fmt.Errorf("invalid Wisdom disassembly slot")
		}
	default:
		return WisdomInventoryAction{}, fmt.Errorf("unsupported Wisdom inventory action %d", action.Action)
	}
	return action, nil
}

// ACK681 branch 2 at 0x141138445 updates the two confirmed rows using the
// given post-swap IDs. Never copy the client's claimed IDs into an ACK.
func WisdomInventorySwapAck(a, b WisdomInventoryRef) ([]byte, error) {
	if !validWisdomInventoryRef(a) || !validWisdomInventoryRef(b) ||
		(a.Container == b.Container && a.Slot == b.Slot) {
		return nil, fmt.Errorf("invalid Wisdom swap result")
	}
	return EventActionSuccess(EventIDWisdomSimulator, [10]uint32{WisdomActionSwap,
		a.Container, a.Slot, a.Item, b.Container, b.Slot, b.Item}), nil
}

// ACK681 branch 3 at 0x14113849F replaces one inventory slot and plays the
// effect. The wallet is NOT part of this reply; do not place it in spare words.
func WisdomDisassembleAck(slot uint32) ([]byte, error) {
	if slot >= 48 {
		return nil, fmt.Errorf("invalid Wisdom disassembly result slot")
	}
	return EventActionSuccess(EventIDWisdomSimulator, [10]uint32{WisdomActionDisassemble, slot, 0}), nil
}
