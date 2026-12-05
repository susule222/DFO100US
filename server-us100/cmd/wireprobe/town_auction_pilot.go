package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const townAuctionCatalog = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"

func townAuctionMaterial(id uint32) bool {
	switch id {
	case 3019, 3020, 3021, 3022, 3023, 3027, 3028, 3030, 3049, 3166, 3167, 3300, 3301:
		return true
	default:
		return false
	}
}

func townAuctionMailboxCommand(id uint16) bool {
	return id == protocol.CmdAuctionMailboxOpen || id == protocol.CmdAuctionMailboxCollect
}

func isTownAuctionSequentialID(id uint64) bool {
	const base = uint64(1) << 62
	return id > base && id-base < (uint64(1)<<32)
}

func (w *worldSession) buildTownAuctionInventory() (storage.TownAuctionInventory, *[]byte, error) {
	if w == nil || w.loot == nil {
		return storage.TownAuctionInventory{}, nil, storage.ErrAuctionItem
	}
	rules := w.loot.BagRules
	slots := rules.Slots["[material]"]
	matLimit := rules.DefaultStackLimitForCategory("[material]")
	if rules.Source != townAuctionCatalog || w.loot.Catalog.Source.Checksum != rules.Source ||
		w.role.ConfigVersion != rules.Source || slots[0] == 0 || slots[1] < slots[0] || matLimit == 0 {
		return storage.TownAuctionInventory{}, nil, storage.ErrAuctionItem
	}
	var changes [][protocol.CurrentItemRecordSize]byte
	save := func(role storage.Character, b inventory.Bag) (json.RawMessage, error) {
		return inventory.SaveBag(role.State, b)
	}
	read := func(role storage.Character) (inventory.Bag, error) {
		if role.ConfigVersion != rules.Source {
			return inventory.Bag{}, storage.ErrAuctionItem
		}
		return inventory.ReadBag(role.State)
	}
	var inventoryPacket []byte
	inv := storage.TownAuctionInventory{
		Take: func(role storage.Character, slot uint16, item, count uint32) (json.RawMessage, error) {
			if !townAuctionMaterial(item) || slot < slots[0] || slot > slots[1] || count > matLimit {
				return nil, storage.ErrAuctionItem
			}
			b, err := read(role)
			if err != nil {
				return nil, err
			}
			for i, row := range b.Items {
				if row.Slot != slot {
					continue
				}
				if row.Template != item || row.Amount < count || !townAuctionUnlocked(row) {
					return nil, storage.ErrAuctionItem
				}
				if row.Amount == count {
					b.Items = append(b.Items[:i], b.Items[i+1:]...)
					changes = append(changes, protocol.EmptySlotItem(slot))
				} else {
					b.Items[i].Amount -= count
					changes = append(changes, protocol.OrdinaryItem(slot, item, b.Items[i].Amount))
				}
				return save(role, b)
			}
			return nil, storage.ErrAuctionItem
		},
		Pay: func(role storage.Character, total uint32) (json.RawMessage, error) {
			b, err := read(role)
			if err != nil {
				return nil, err
			}
			if b.Gold < total {
				return nil, storage.ErrAuctionFunds
			}
			b.Gold -= total
			changes = append(changes, protocol.OrdinaryItem(0, 0, b.Gold))
			return save(role, b)
		},
	}
	inv.Grant = func(role storage.Character, mail storage.TownAuctionDelivery) (json.RawMessage, error) {
		b, err := read(role)
		if err != nil {
			return nil, err
		}
		if mail.Kind == "proceeds" && mail.Template == 0 && mail.Count == 0 && mail.Gold > 0 {
			if uint64(b.Gold)+uint64(mail.Gold) > math.MaxUint32 {
				return nil, storage.ErrAuctionFull
			}
			b.Gold += mail.Gold
			changes = append(changes, protocol.OrdinaryItem(0, 0, b.Gold))
			return save(role, b)
		}
		if (mail.Kind != "purchase" && mail.Kind != "return") || mail.Gold != 0 ||
			!townAuctionMaterial(mail.Template) || mail.Count == 0 || mail.Count > matLimit {
			return nil, storage.ErrAuctionItem
		}
		// Unlike the general award path, never merge delivered items into
		// a locked stack or write beyond the verified material slot range.
		occupied := make(map[uint16]bool, len(b.Items)+len(b.Equipment))
		for _, row := range b.Equipment {
			occupied[row.Slot] = true
		}
		for i, row := range b.Items {
			occupied[row.Slot] = true
			if row.Template == mail.Template && row.Slot >= slots[0] && row.Slot <= slots[1] &&
				townAuctionUnlocked(row) && uint64(row.Amount)+uint64(mail.Count) <= uint64(matLimit) {
				b.Items[i].Amount += mail.Count
				changes = append(changes, protocol.OrdinaryItem(row.Slot, row.Template, b.Items[i].Amount))
				return save(role, b)
			}
		}
		for k := uint32(slots[0]); k <= uint32(slots[1]); k++ {
			slot := uint16(k)
			if !occupied[slot] {
				b.Items = append(b.Items, inventory.BagItem{Slot: slot, Template: mail.Template, Amount: mail.Count})
				changes = append(changes, protocol.OrdinaryItem(slot, mail.Template, mail.Count))
				return save(role, b)
			}
		}
		return nil, storage.ErrAuctionFull
	}
	inv.Prepare = func(role storage.Character) error {
		if _, err := read(role); err != nil {
			return err
		}
		// Several attachments in one collection may merge into the same
		// slot. NOTI14 must contain only the final value for each slot.
		index := make(map[uint16]int, len(changes))
		var rows [][protocol.CurrentItemRecordSize]byte
		for _, row := range changes {
			slot := binary.LittleEndian.Uint16(row[:])
			if i, ok := index[slot]; ok {
				rows[i] = row
			} else {
				index[slot] = len(rows)
				rows = append(rows, row)
			}
		}
		if len(rows) == 0 {
			return nil
		}
		var err error
		inventoryPacket, err = protocol.US224InventoryUpdate(rows)
		return err
	}
	return inv, &inventoryPacket, nil
}

func townAuctionCode(err error) uint16 {
	switch {
	case errors.Is(err, storage.ErrAuctionFunds):
		return 0x90
	case errors.Is(err, storage.ErrAuctionItem):
		return 0x91
	case errors.Is(err, storage.ErrAuctionOffer):
		return 0x96
	case errors.Is(err, storage.ErrAuctionPrice):
		return 0x98
	case errors.Is(err, storage.ErrAuctionFull):
		return 0x9e
	default:
		return protocol.AuctionBadRequest
	}
}

func townAuctionAck(id uint16, payload []byte) outboundPacket {
	return outboundPacket{Name: "auction_ack", Kind: 1, ID: id, Payload: payload}
}

func townAuctionReject(id uint16, code uint16) []outboundPacket {
	// The dedicated native mailbox ACK reads a status byte on failure;
	// auction commands use their separate two-byte DSTR failure family.
	if townAuctionMailboxCommand(id) {
		return []outboundPacket{townAuctionAck(id, []byte{0, 0})}
	}
	return []outboundPacket{townAuctionAck(id, protocol.AuctionFailure(code))}
}

func townAuctionUnlocked(row inventory.BagItem) bool {
	return !row.SortLocked && row.ItemLock == 0 && row.UnlockAt == 0
}

// The caller has already verified the session and selected character. Keep
// transactional decisions on the persisted bag, not the world-session copy.
func (w *worldSession) townAuctionPlan(ctx context.Context, id uint16, body, raw []byte) ([]outboundPacket, string) {
	if id == protocol.CmdRaidAuctionBid || id == protocol.CmdAuctionPriceInfo || id == protocol.CmdAuctionBidList {
		p, result := auctionCommandPlan(id, body)
		return []outboundPacket{p}, result
	}
	if w == nil || w.characters == nil || w.characters.Store == nil || w.loot == nil ||
		w.activeDungeon != nil || w.selectingDungeon || w.inTutorial {
		return townAuctionReject(id, protocol.AuctionClosed), "town_market_unavailable"
	}
	inv, inventoryPacketPtr, err := w.buildTownAuctionInventory()
	if err != nil {
		return townAuctionReject(id, protocol.AuctionClosed), "town_market_unsupported_inventory"
	}
	store := w.characters.Store
	bad := func() ([]outboundPacket, string) {
		return townAuctionReject(id, protocol.AuctionBadRequest), "invalid_body"
	}
	refused := func(err error) ([]outboundPacket, string) {
		return townAuctionReject(id, townAuctionCode(err)), err.Error()
	}
	finish := func(saved storage.Character, reply []byte, label string) ([]outboundPacket, string) {
		saved.WireID = w.role.WireID
		w.role = saved
		// Purchase ACK precedes NOTI14: the client first estimates its
		// gold on ACK, then receives the persisted authoritative amount.
		out := []outboundPacket{townAuctionAck(id, reply)}
		if len(*inventoryPacketPtr) != 0 {
			update := outboundPacket{Name: "auction_inventory", Kind: 0, ID: 14, Payload: *inventoryPacketPtr}
			if id == protocol.CmdAuctionMailboxCollect {
				return []outboundPacket{update, out[0]}, label
			}
			out = append(out, update)
		}
		return out, label
	}
	switch id {
	case protocol.CmdAuctionSearch, protocol.CmdAuctionSellerList:
		var filter map[uint32]bool
		var err error
		own := id == protocol.CmdAuctionSellerList
		if own {
			err = protocol.ValidateAuctionRequest(id, body)
		} else {
			filter, err = protocol.AuctionSearchTemplates(body)
		}
		if err != nil {
			return bad()
		}
		offers, err := store.TownAuctionOffers(ctx, w.account, w.role.ID, own, filter)
		if err != nil {
			return refused(err)
		}
		rows := make([]protocol.AuctionMaterialRow, 0, len(offers))
		for _, o := range offers {
			if townAuctionMaterial(o.Template) {
				rows = append(rows, protocol.AuctionMaterialRow{ID: o.ID, Template: o.Template, Count: o.Count, TotalPrice: o.Count * o.UnitPrice})
			}
		}
		payload, err := protocol.AuctionMaterialList(id, rows)
		if err != nil {
			return refused(err)
		}
		return []outboundPacket{townAuctionAck(id, payload)}, "town_market_list"
	case protocol.CmdAuctionMailboxOpen:
		if len(body) != 0 {
			return bad()
		}
		deliveries, err := store.TownAuctionDeliveries(ctx, w.account, w.role.ID)
		if err != nil {
			return refused(err)
		}
		rows := make([]protocol.AuctionMailboxAttachment, len(deliveries))
		for i, d := range deliveries {
			rows[i] = protocol.AuctionMailboxAttachment{ID: d.ID, Template: d.Template, Count: d.Count, Gold: d.Gold}
		}
		payload, err := protocol.AuctionMailboxSnapshot(rows)
		if err != nil {
			return refused(err)
		}
		return []outboundPacket{
			{Name: "auction_mailbox", Kind: 0, ID: protocol.NotiAuctionMailbox, Payload: payload},
			townAuctionAck(id, []byte{1, 0, 0}),
		}, "town_auction_mailbox"
	case protocol.CmdAuctionMailboxCollect:
		ids, err := protocol.DecodeAuctionMailboxCollect(body)
		if err != nil {
			return bad()
		}
		saved, err := store.CollectTownAuctionDelivery(ctx, w.account, w.role.ID, ids, inv)
		if err != nil {
			return refused(err)
		}
		return finish(saved, protocol.AuctionMailboxCollected(ids), "town_auction_delivery")
	}
	if len(raw) == 0 {
		return bad()
	}
	a := storage.TownAuctionAction{Key: fmt.Sprintf("%x", sha256.Sum256(raw))}
	switch id {
	case protocol.CmdAuctionListItem:
		x, err := protocol.DecodeAuctionListing(body)
		if err != nil {
			return bad()
		}
		a.Mode, a.Slot, a.Template, a.Count, a.UnitPrice, a.QuotedTotal = "list", x.Slot, x.Template, x.Count, x.UnitPrice, x.Total
	case protocol.CmdAuctionCancel:
		if protocol.ValidateAuctionRequest(id, body) != nil {
			return bad()
		}
		a.Mode, a.ID = "cancel", binary.LittleEndian.Uint64(body)
	case protocol.CmdAuctionPurchase, protocol.CmdAuctionPurchaseQty:
		x, err := protocol.DecodeAuctionPurchase(id, body)
		if err != nil {
			return bad()
		}
		a.Mode, a.ID, a.Template, a.Count, a.QuotedTotal = "buy", x.ID, x.Template, x.Count, x.Total
	default:
		return bad()
	}
	saved, err := store.ApplyTownAuction(ctx, w.account, w.role.ID, a, inv)
	if err != nil {
		return refused(err)
	}
	return finish(saved, []byte{1}, "town_auction_"+a.Mode)
}
