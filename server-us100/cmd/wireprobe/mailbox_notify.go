package main

import (
	"context"
	"time"

	"dfolan/internal/game/protocol"
)

func (w *worldSession) mailboxNotificationEnabled() bool {
	return w != nil && w.characters != nil && w.characters.Store != nil &&
		w.account > 0 && w.role.ID > 0 && w.role.AccountID == w.account &&
		(w.legacyMailboxEnabled() || w.townAuctionEnabled)
}

func (w *worldSession) pendingLiveMailIDs(ctx context.Context, now time.Time) (map[uint64]struct{}, error) {
	ids := make(map[uint64]struct{})
	if !w.mailboxNotificationEnabled() {
		return ids, nil
	}
	store := w.characters.Store
	if w.legacyMailboxEnabled() && w.loot != nil && w.role.ConfigVersion == w.loot.Catalog.Source.Checksum {
		mail, err := store.ListLegacyPreviewMailbox(ctx, w.legacyMailboxScope(now), now)
		if err != nil {
			return nil, err
		}
		for _, m := range mail {
			ids[m.ID] = struct{}{}
		}
	}
	if w.townAuctionEnabled {
		deliveries, err := store.TownAuctionDeliveries(ctx, w.account, w.role.ID)
		if err != nil {
			return nil, err
		}
		for _, d := range deliveries {
			ids[d.ID] = struct{}{}
		}
	}
	return ids, nil
}

func (w *worldSession) mailEntryNotifyPackets(ctx context.Context, now time.Time) []outboundPacket {
	if !w.mailboxNotificationEnabled() {
		return nil
	}
	ids, err := w.pendingLiveMailIDs(ctx, now)
	if err != nil {
		return nil
	}
	w.lastKnownMailIDs = ids
	w.mailTrackerInit = true
	return []outboundPacket{{"mailbox_new_mail_sync", 0, protocol.NotiNewMail, protocol.NewMailNotify(len(ids))}}
}

func (w *worldSession) syncNewMailNotifyPackets(ctx context.Context, now time.Time) []outboundPacket {
	if !w.mailboxNotificationEnabled() {
		return nil
	}
	ids, err := w.pendingLiveMailIDs(ctx, now)
	if err != nil {
		return nil
	}
	if !w.mailTrackerInit {
		w.lastKnownMailIDs = ids
		w.mailTrackerInit = true
		if len(ids) == 0 {
			return nil
		}
		return []outboundPacket{{"mailbox_new_mail_notify", 0, protocol.NotiNewMail, protocol.NewMailNotify(len(ids))}}
	}
	hasNew := false
	for id := range ids {
		if _, seen := w.lastKnownMailIDs[id]; !seen {
			hasNew = true
			break
		}
	}
	w.lastKnownMailIDs = ids
	if !hasNew {
		return nil
	}
	return []outboundPacket{{"mailbox_new_mail_notify", 0, protocol.NotiNewMail, protocol.NewMailNotify(len(ids))}}
}

func (w *worldSession) refreshKnownMailIDs(ctx context.Context, now time.Time) {
	if !w.mailboxNotificationEnabled() {
		return
	}
	ids, err := w.pendingLiveMailIDs(ctx, now)
	if err != nil {
		return
	}
	w.lastKnownMailIDs = ids
	w.mailTrackerInit = true
}

func (w *worldSession) pushNewMailIfAny(now time.Time, send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if !w.mailboxNotificationEnabled() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	pkts := w.syncNewMailNotifyPackets(ctx, now)
	cancel()
	for _, pkt := range pkts {
		if send != nil {
			if err := send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
				return err
			}
		}
		if event != nil {
			event(map[string]any{"kind": pkt.Name, "character_id": w.role.ID, "id": pkt.ID})
		}
	}
	return nil
}
