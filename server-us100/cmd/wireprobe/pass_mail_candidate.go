package main

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// legacyPassMailboxReplay is only called by the isolated harness. It owns
// the entire preview mailbox and never replaces the live ordinary mailbox.
type legacyPassMailboxReplay struct {
	store *storage.Store
	flows []storage.LegacyPassFlow
	bag   inventory.LegacyPassBag
}

func (r legacyPassMailboxReplay) list(ctx context.Context, role storage.Character, now time.Time, p []byte) ([]storage.LegacyPassMailboxEntry, error) {
	if err := protocol.DecodeMailboxOpen(p); err != nil {
		return nil, err
	}
	if r.store == nil {
		return nil, fmt.Errorf("missing isolated mailbox storage")
	}
	return r.store.ListLegacyPassMailbox(ctx, r.flows, role.AccountID, role.ID, now)
}

func (r legacyPassMailboxReplay) open(ctx context.Context, role storage.Character, now time.Time, p []byte) ([]outboundPacket, error) {
	entries, err := r.list(ctx, role, now, p)
	if err != nil {
		return nil, err
	}
	items := make([]protocol.PassMailboxListEntry, 0, len(entries))
	for _, entry := range entries {
		award := entry.Reward
		item, err := formatPassMailboxItem(r.flows, storage.LegacyPreviewMail{
			ID: entry.ID, Event: entry.Event, Template: award.Template, Amount: award.Amount, Title: award.Title, Body: award.Message,
		})
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	notify, err := protocol.PassMailboxFullList(items)
	if err != nil {
		return nil, err
	}
	// Populate the local cache before the successful ACK opens the window.
	// Order is an isolated candidate plan, not a retained network capture.
	return []outboundPacket{
		{"candidate_mailbox_list", 0, protocol.NotiMailboxList, notify},
		{"candidate_mailbox_open_ack", 1, protocol.CmdMailboxOpen, protocol.PassMailboxOpenOK()},
	}, nil
}

func formatPassMailboxItem(flows []storage.LegacyPassFlow, entry storage.LegacyPreviewMail) (protocol.PassMailboxListEntry, error) {
	var label, body, prefix string
	// Preserve the source UV keys. The stock CP437 reader needs an ASCII
	// fallback, not UTF-8 bytes misrendered as a Chinese mailbox.
	switch entry.Event {
	case 516:
		prefix, label, body = "AradPass", "Arad Pass Rewards", "Your Arad Pass level rewards are attached."
	case 802:
		prefix, label, body = "NewChrPass", "Blitz Pass Rewards", "Your Blitz Pass level rewards are attached."
	default:
		return protocol.PassMailboxListEntry{}, fmt.Errorf("unsupported pass mailbox event")
	}
	if entry.Title != prefix+"_lettertitle_000" || entry.Body != prefix+"_lettermsg_000" {
		return protocol.PassMailboxListEntry{}, fmt.Errorf("unverified pass mail text source")
	}
	for _, flow := range flows {
		if flow.Rules.Event != entry.Event {
			continue
		}
		v, ok := flow.Items[entry.Template]
		if !ok || v.Item.ID != entry.Template || v.Item.Kind != "stackable" || !v.Item.RewardOnly {
			continue
		}
		switch v.Item.StackableType {
		case "[booster]", "[booster selection]", "[etc]", "[expert town potion]":
			return protocol.PassMailboxListEntry{ID: entry.ID, Template: entry.Template, Amount: entry.Amount, Label: label, Body: body}, nil
		}
	}
	return protocol.PassMailboxListEntry{}, fmt.Errorf("unverified non-creature pass attachment %d", entry.Template)
}

func (r legacyPassMailboxReplay) collect(ctx context.Context, role storage.Character, now time.Time, p []byte) (
	storage.Character, []outboundPacket, int, error,
) {
	if r.store == nil {
		return role, nil, 0, fmt.Errorf("missing isolated mailbox storage")
	}
	ids, err := protocol.DecodeMailboxAttachments(p)
	if err != nil {
		return role, nil, 0, err
	}
	reply, err := protocol.MailboxAttachmentsCollected(ids)
	if err != nil {
		return role, nil, 0, err
	}
	var inv []byte
	saved, n, err := r.store.PrepareLegacyPassMailboxCollection(ctx, r.flows, role.AccountID, role.ID, now, ids, r.bag.Grant,
		func(next storage.Character) error {
			bag, err := inventory.ReadBag(next.State)
			if err != nil {
				return err
			}
			inv, err = protocol.US224InventoryUpdate(bag.Rows())
			return err
		})
	if err != nil {
		return role, nil, 0, err
	}
	saved.WireID = role.WireID
	return saved, []outboundPacket{
		{"candidate_mailbox_inventory", 0, 14, inv},
		{"candidate_mailbox_attachments_ack", 1, protocol.CmdMailboxAttachments, reply},
	}, n, nil
}
