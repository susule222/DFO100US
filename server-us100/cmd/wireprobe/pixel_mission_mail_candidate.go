package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// pixelMissionMailboxReplay exercises only the attachment handlers on a
// trusted isolated owner. It is not the live mailbox or an event dispatcher.
type pixelMissionMailboxReplay struct {
	store *storage.Store
	owner storage.PixelFatigueOwner
	prize catalog.PixelKillMissionReward
	bag   inventory.BagRules
}

func (r pixelMissionMailboxReplay) matches(role storage.Character) bool {
	return r.store != nil && role.AccountID == r.owner.Account && role.ID == r.owner.Role && role.ConfigVersion == r.owner.Source
}

func (r pixelMissionMailboxReplay) open(ctx context.Context, role storage.Character, now time.Time, p []byte) ([]outboundPacket, error) {
	if !r.matches(role) {
		return nil, fmt.Errorf("Pixel mailbox actor/source mismatch")
	}
	if err := protocol.DecodeMailboxOpen(p); err != nil {
		return nil, err
	}
	m, pending, err := r.store.ReadPixelKillMissionMail(ctx, r.owner, r.prize, now)
	if err != nil {
		return nil, err
	}
	var entries []protocol.PassMailboxListEntry
	if pending {
		// The ordinary V224 mail reader uses narrow CP437 text. Preserve
		// the original UV keys in storage, and keep this fallback isolated.
		entries = append(entries, protocol.PassMailboxListEntry{
			ID: m.ID, Template: m.Template, Amount: m.Amount, Label: "Arcade Legend Online",
			Body: "Your limited mission reward is attached.",
		})
	}
	body, err := protocol.PassMailboxFullList(entries)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{"candidate_pixel_mailbox_list", 0, protocol.NotiMailboxList, body},
		{"candidate_pixel_mailbox_open", 1, protocol.CmdMailboxOpen, protocol.PassMailboxOpenOK()},
	}, nil
}

func (r pixelMissionMailboxReplay) collect(ctx context.Context, role storage.Character, now time.Time, p []byte) (storage.Character, []outboundPacket, error) {
	if !r.matches(role) {
		return role, nil, fmt.Errorf("Pixel mailbox actor/source mismatch")
	}
	ids, err := protocol.DecodeMailboxAttachments(p)
	if err != nil || len(ids) != 1 {
		return role, nil, fmt.Errorf("isolated Pixel mailbox accepts its single attachment only")
	}
	ack, err := protocol.MailboxAttachmentsCollected(ids)
	if err != nil {
		return role, nil, err
	}
	inventoryBody := func(b inventory.Bag) ([]byte, error) { return protocol.US224InventoryUpdate(b.Rows()) }
	var update []byte
	saved, applied, err := r.store.CollectPixelKillMissionMail(ctx, r.owner, r.prize, now, ids[0],
		func(c storage.Character, item catalog.LootItem, count uint32) (json.RawMessage, error) {
			b, err := inventory.ReadBag(c.State)
			if err != nil {
				return nil, err
			}
			cat := catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: r.owner.Source}, Items: map[uint32]catalog.LootItem{item.ID: item}}
			b, _, err = b.Add(cat, r.bag, item.ID, count)
			if err != nil {
				return nil, err
			}
			update, err = inventoryBody(b)
			if err != nil {
				return nil, err
			}
			return inventory.SaveBag(c.State, b)
		})
	if err != nil {
		return role, nil, err
	}
	if !applied {
		b, err := inventory.ReadBag(saved.State)
		if err != nil {
			return role, nil, err
		}
		update, err = inventoryBody(b)
		if err != nil {
			return role, nil, err
		}
	}
	saved.WireID = role.WireID
	return saved, []outboundPacket{
		{"candidate_pixel_mail_inventory", 0, 14, update},
		{"candidate_pixel_mail_attachment", 1, protocol.CmdMailboxAttachments, ack},
	}, nil
}
