package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const mailSendPostage uint32 = 1000

var (
	errMailBagFull = errors.New("mailbox bag full")
	errMailGoldCap = errors.New("mailbox gold limit reached")
)

type mailboxError struct {
	code uint16
	err  error
}

func (e mailboxError) Error() string { return e.err.Error() }
func (e mailboxError) Unwrap() error { return e.err }

func mailErrCode(err error) uint16 {
	var me mailboxError
	if errors.As(err, &me) && me.code != 0 {
		return me.code
	}
	switch {
	case errors.Is(err, errMailBagFull), errors.Is(err, storage.ErrAuctionFull):
		return protocol.MailErrBagFull
	case errors.Is(err, errMailGoldCap), errors.Is(err, storage.ErrAuctionFunds):
		return protocol.MailErrGoldLimit
	case errors.Is(err, storage.ErrMailNotFound), errors.Is(err, storage.ErrAuctionOwner):
		return protocol.MailErrNotFound
	case errors.Is(err, storage.ErrMailRecipient):
		return protocol.MailErrRecipientNotFound
	case errors.Is(err, storage.ErrAuctionItem):
		return protocol.MailErrInvalidItem
	default:
		return protocol.MailErrGeneric
	}
}

func mailRefusalPacket(cmd uint16, err error) outboundPacket {
	code := mailErrCode(err)
	switch cmd {
	case protocol.CmdMailboxReceive:
		return outboundPacket{Name: "mailbox_receive_refused", Kind: 1, ID: cmd, Payload: protocol.MailboxReceiveRefused(code)}
	case protocol.CmdMailboxOpen:
		return outboundPacket{Name: "mailbox_open_refused", Kind: 1, ID: cmd, Payload: protocol.MailboxOpenRefused(code)}
	case protocol.CmdMailboxStateChange:
		return outboundPacket{Name: "mailbox_state_refused", Kind: 1, ID: cmd, Payload: protocol.MailboxStateChangeRefused(code)}
	case protocol.CmdMailSendSingle, protocol.CmdMailSendMulti:
		return outboundPacket{Name: "mail_send_refused", Kind: 1, ID: cmd, Payload: protocol.MailSendRefused(code)}
	default:
		return outboundPacket{Name: "mailbox_refused", Kind: 1, ID: cmd, Payload: protocol.Refusal(code)}
	}
}

func (w *worldSession) liveMailboxEnabled() bool {
	return w != nil && w.characters != nil && w.characters.Store != nil &&
		w.account > 0 && w.role.ID > 0 && w.role.AccountID == w.account
}

func remainDaysFromExpiry(expiresAt, now time.Time) uint32 {
	if expiresAt.IsZero() {
		return 15
	}
	if !expiresAt.After(now) {
		return 0
	}
	d := int(math.Ceil(expiresAt.Sub(now).Hours() / 24.0))
	if d < 1 {
		return 1
	}
	return uint32(d)
}

func (w *worldSession) buildLiveMailInventoryUpdate(ctx context.Context, role storage.Character) ([]byte, error) {
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return nil, err
	}
	rows := bag.Rows()
	if w.characters != nil && w.characters.Store != nil {
		if acctMats, merr := w.characters.Store.AccountMaterials(w.account); merr == nil && len(acctMats) > 0 {
			rows = inventory.MergeAccountCubeSoulRows(rows, acctMats)
		}
	}
	return protocol.US224InventoryUpdate(rows)
}

func (w *worldSession) buildLiveAuctionCollectInventory() (storage.TownAuctionInventory, error) {
	if inv, _, err := w.buildTownAuctionInventory(); err == nil {
		return inv, nil
	}
	// Fallback for gold-only DMarket proceeds when townAuctionCatalog checksum does not match.
	return storage.TownAuctionInventory{
		Grant: func(role storage.Character, mail storage.TownAuctionDelivery) (json.RawMessage, error) {
			if mail.Kind == "proceeds" && mail.Template == 0 && mail.Count == 0 && mail.Gold > 0 {
				b, err := inventory.ReadBag(role.State)
				if err != nil {
					return nil, err
				}
				if uint64(b.Gold)+uint64(mail.Gold) > math.MaxUint32 {
					return nil, errMailGoldCap
				}
				b.Gold += mail.Gold
				return inventory.SaveBag(role.State, b)
			}
			return nil, storage.ErrAuctionItem
		},
		Prepare: func(role storage.Character) error { return nil },
	}, nil
}

func (w *worldSession) grantPlayerMailAttachment(role storage.Character, m storage.PlayerMail) (json.RawMessage, error) {
	b, err := inventory.ReadBag(role.State)
	if err != nil {
		return nil, err
	}
	if m.Gold > 0 {
		if uint64(b.Gold)+uint64(m.Gold) > math.MaxUint32 {
			return nil, errMailGoldCap
		}
		b.Gold += m.Gold
	}
	if m.Item != nil && m.Item.Template > 0 && m.Item.Count > 0 {
		it := m.Item
		occupied := make(map[uint16]bool, len(b.Items)+len(b.Equipment))
		for _, row := range b.Equipment {
			occupied[row.Slot] = true
		}
		for _, row := range b.Items {
			occupied[row.Slot] = true
		}
		if it.ItemKind == "avatar" || (it.ItemKind != "equipment" && inventory.IsAvatarTemplate(it.Template)) {
			if len(it.Equipment) > 0 && string(it.Equipment) != "null" && it.Count == 1 {
				nextBag, slots, aerr := b.AddAvatars([]uint32{it.Template})
				if aerr != nil || len(slots) == 0 {
					return nil, errMailBagFull
				}
				restored := auctionEquipmentRecord(it.Template, it.Durability, it.Upgrade, it.Equipment)
				restored.Slot = slots[0]
				for idx := range nextBag.Avatars {
					if nextBag.Avatars[idx].Slot == slots[0] {
						nextBag.Avatars[idx] = restored
						break
					}
				}
				b = nextBag
			} else {
				ids := make([]uint32, it.Count)
				for k := range ids {
					ids[k] = it.Template
				}
				nextBag, _, aerr := b.AddAvatars(ids)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			}
		} else if it.ItemKind == "equipment" || (len(it.Equipment) > 0 && string(it.Equipment) != "null") {
			if it.Count != 1 {
				return nil, storage.ErrAuctionItem
			}
			eqRange := [2]uint16{9, 64}
			if w.loot != nil {
				if w.loot.BagRules.EquipmentSlots[1] > 0 {
					eqRange = w.loot.BagRules.EquipmentSlots
				} else if w.loot.BagRules.Slots["[equipment]"][1] > 0 {
					eqRange = w.loot.BagRules.Slots["[equipment]"]
				}
			}
			placed := false
			for k := uint32(eqRange[0]); k <= uint32(eqRange[1]); k++ {
				slot := uint16(k)
				if !occupied[slot] {
					dur := it.Durability
					if dur == 0 {
						dur = 35
					}
					eq := auctionEquipmentRecord(it.Template, dur, it.Upgrade, it.Equipment)
					eq.Slot = slot
					b.Equipment = append(b.Equipment, eq)
					placed = true
					break
				}
			}
			if !placed {
				return nil, errMailBagFull
			}
		} else {
			switch {
			case inventory.IsAvatarTemplate(it.Template):
				ids := make([]uint32, it.Count)
				for k := range ids {
					ids[k] = it.Template
				}
				nextBag, _, aerr := b.AddAvatars(ids)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsCreatureTemplate(it.Template):
				ids := make([]uint32, it.Count)
				for k := range ids {
					ids[k] = it.Template
				}
				nextBag, _, aerr := b.AddCreatures(ids)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsCreatureArtifactTemplate(it.Template):
				ids := make([]uint32, it.Count)
				for k := range ids {
					ids[k] = it.Template
				}
				nextBag, _, aerr := b.AddCreatureArtifacts(ids)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsCreatureStackableTemplate(it.Template):
				nextBag, _, aerr := b.AddCreatureItems(it.Template, it.Count)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsInsigniaTemplate(it.Template):
				ids := make([]uint32, it.Count)
				for k := range ids {
					ids[k] = it.Template
				}
				nextBag, _, aerr := b.AddInsignias(ids)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsFlagGemTemplate(it.Template):
				nextBag, _, aerr := b.AddGems(it.Template, it.Count)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsRuneTemplate(it.Template):
				nextBag, _, aerr := b.AddRunes(it.Template, it.Count)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case inventory.IsTalismanTemplate(it.Template):
				ids := make([]uint32, it.Count)
				for k := range ids {
					ids[k] = it.Template
				}
				nextBag, _, aerr := b.AddTalismans(ids)
				if aerr != nil {
					return nil, errMailBagFull
				}
				b = nextBag
			case w.loot != nil && len(w.loot.Catalog.Items) > 0:
				if nextBag, _, aerr := b.AddWithUpgrade(w.loot.Catalog, w.loot.BagRules, it.Template, it.Count, it.Upgrade); aerr == nil {
					b = nextBag
				} else {
					if _, ok := w.loot.Catalog.Items[it.Template]; ok {
						return nil, errMailBagFull
					}
					if _, ok := inventory.LookupStackableMeta(it.Template); ok {
						return nil, errMailBagFull
					}
					if err := placeFallbackStackableWithUpgrade(&b, occupied, it.Template, it.Count, it.Upgrade, w.loot.BagRules); err != nil {
						return nil, err
					}
				}
			default:
				var rules inventory.BagRules
				if w.loot != nil {
					rules = w.loot.BagRules
				}
				if err := placeFallbackStackableWithUpgrade(&b, occupied, it.Template, it.Count, it.Upgrade, rules); err != nil {
					return nil, err
				}
			}
		}
	}
	return inventory.SaveBag(role.State, b)
}

func placeFallbackStackable(b *inventory.Bag, occupied map[uint16]bool, tmpl, count uint32, rules inventory.BagRules) error {
	return placeFallbackStackableWithUpgrade(b, occupied, tmpl, count, 0, rules)
}

func placeFallbackStackableWithUpgrade(b *inventory.Bag, occupied map[uint16]bool, tmpl, count uint32, upgrade byte, rules inventory.BagRules) error {
	limit := uint32(1000)
	if rules.MissingStackLimit > 0 {
		limit = rules.MissingStackLimit
	}
	slotRange := [2]uint16{65, 176}
	if cat, explicitLim, known := inventory.ResolveStackableCategory(rules, nil, tmpl); known {
		if rng, ok := rules.Slots[cat]; ok && rng[0] > 0 && rng[1] >= rng[0] {
			slotRange = rng
		}
		limit = inventory.EffectiveStackLimit(rules, cat, explicitLim)
	} else if r, ok := rules.Slots["[material]"]; ok && r[0] > 0 && r[1] >= r[0] {
		slotRange = r
	}
	for i, row := range b.Items {
		if row.Template == tmpl && row.Upgrade == upgrade && row.Slot >= slotRange[0] && row.Slot <= slotRange[1] &&
			townAuctionUnlocked(row) && uint64(row.Amount)+uint64(count) <= uint64(limit) {
			b.Items[i].Amount += count
			return nil
		}
	}
	for k := uint32(slotRange[0]); k <= uint32(slotRange[1]); k++ {
		slot := uint16(k)
		if !occupied[slot] {
			b.Items = append(b.Items, inventory.BagItem{Slot: slot, Template: tmpl, Amount: count, Upgrade: upgrade})
			occupied[slot] = true
			return nil
		}
	}
	return errMailBagFull
}

func itemRowsChanged(before, after [][protocol.CurrentItemRecordSize]byte) bool {
	if len(before) != len(after) {
		return true
	}
	for i := range before {
		if before[i] != after[i] {
			return true
		}
	}
	return false
}

func (w *worldSession) handleLiveMailbox(ctx context.Context, cmd uint16, body []byte, now time.Time) ([]outboundPacket, error) {
	if !w.liveMailboxEnabled() {
		return nil, mailboxError{protocol.MailErrGeneric, fmt.Errorf("live mailbox not ready")}
	}
	store := w.characters.Store

	switch cmd {
	case protocol.CmdMailboxOpen: // 96
		if err := protocol.DecodeMailboxOpen(body); err != nil {
			return nil, mailboxError{protocol.MailErrGeneric, err}
		}
		readSet, _ := store.ReadMailIDSet(ctx, w.role.ID)
		var entries []protocol.LiveMailboxEntry

		// 1) Unified player / system mails.
		if pMails, err := store.ListPlayerMails(ctx, w.account, w.role.ID, now); err == nil {
			for _, m := range pMails {
				state := m.State
				if state != 2 {
					state = 1
				}
				entry := protocol.LiveMailboxEntry{
					ID:         m.ID,
					Gold:       m.Gold,
					Label:      m.Title,
					Body:       m.Body,
					State:      state,
					MailType:   m.MailType,
					RemainDays: remainDaysFromExpiry(m.ExpiresAt, now),
				}
				if entry.Label == "" {
					entry.Label = m.SenderName
				}
				if !m.AttachedCollected && m.Item != nil && m.Item.Template > 0 && m.Item.Count > 0 {
					entry.Template = m.Item.Template
					entry.Amount = m.Item.Count
					entry.IsCreature = m.Item.IsCreature
					if m.Item.ItemKind == "equipment" || (len(m.Item.Equipment) > 0 && string(m.Item.Equipment) != "null") {
						row := inventory.EquipmentRow(auctionEquipmentRecord(m.Item.Template, m.Item.Durability, m.Item.Upgrade, m.Item.Equipment))
						entry.Amount = 1
						entry.ItemRecord = &row
					} else if m.Item.Upgrade > 0 {
						row := inventory.BagItemRow(inventory.BagItem{
							Template: m.Item.Template,
							Amount:   m.Item.Count,
							Upgrade:  m.Item.Upgrade,
						})
						entry.ItemRecord = &row
					}
				} else if m.AttachedCollected {
					entry.Gold = 0
				}
				entries = append(entries, entry)
			}
		}

		// 2) Town Auction / Avatar Market deliveries (always visible even without -town-auction-pilot).
		if deliveries, err := store.TownAuctionDeliveries(ctx, w.account, w.role.ID); err == nil {
			for _, d := range deliveries {
				bodyText := "Your auction material is attached."
				if d.ItemKind == "equipment" {
					bodyText = "Your auction equipment is attached."
				} else if d.Gold != 0 {
					bodyText = "Your auction proceeds are attached."
				}
				state := byte(1)
				if readSet[d.ID] {
					state = 2
				}
				entry := protocol.LiveMailboxEntry{
					ID:         d.ID,
					Template:   d.Template,
					Amount:     d.Count,
					Gold:       d.Gold,
					Label:      "Auction",
					Body:       bodyText,
					State:      state,
					MailType:   2,
					RemainDays: 15,
				}
				if d.ItemKind == "equipment" && d.Template != 0 {
					row := inventory.EquipmentRow(auctionEquipmentRecord(d.Template, d.Durability, d.Upgrade, d.Equipment))
					entry.Amount = 1
					entry.ItemRecord = &row
				}
				entries = append(entries, entry)
			}
		}

		// 3) Legacy preview event mails (when enabled and catalog matches).
		if w.legacyMailboxEnabled() && w.loot != nil && w.role.ConfigVersion == w.loot.Catalog.Source.Checksum {
			scope := w.legacyMailboxScope(now)
			if legacyMail, err := store.ListLegacyPreviewMailbox(ctx, scope, now); err == nil {
				for _, m := range legacyMail {
					state := byte(1)
					if readSet[m.ID] {
						state = 2
					}
					var label, bodyText string
					switch {
					case uint32(m.Event) == protocol.EventIDPixelWarrior:
						label, bodyText = "Arcade Legend Online", "Your limited mission reward is attached."
					case uint32(m.Event) == protocol.EventIDWisdomSimulator:
						label, bodyText = "Wisdom Simulator", "Quest reward attached."
					case m.Event == 512:
						label, bodyText = "Welcome Mining", "Your mining reward is attached."
					case m.Event == 612:
						label, bodyText = "Summer Attendance", "Your Summer Attendance reward is attached."
					default:
						if item, ferr := formatPassMailboxItem(scope.Passes, m); ferr == nil {
							label, bodyText = item.Label, item.Body
						} else {
							continue
						}
					}
					entries = append(entries, protocol.LiveMailboxEntry{
						ID:         m.ID,
						Template:   m.Template,
						Amount:     m.Amount,
						Label:      label,
						Body:       bodyText,
						State:      state,
						MailType:   2,
						RemainDays: 15,
					})
				}
			}
		}

		list, overflow, err := protocol.EncodeLiveMailboxList(entries)
		if err != nil {
			return nil, mailboxError{protocol.MailErrGeneric, err}
		}
		w.refreshKnownMailIDs(ctx, now)
		return []outboundPacket{
			{Name: "mailbox_list", Kind: 0, ID: protocol.NotiMailboxList, Payload: list},
			{Name: "mailbox_open_ack", Kind: 1, ID: protocol.CmdMailboxOpen, Payload: protocol.MailboxOpenOK(overflow)},
		}, nil

	case protocol.CmdMailboxReceive: // 95: receive/collect attachments & gold
		ids, err := protocol.DecodeMailboxReceive(body)
		if err != nil {
			return nil, mailboxError{protocol.MailErrGeneric, err}
		}
		if w.activeDungeon != nil || w.selectingDungeon || w.inTutorial {
			return nil, mailboxError{protocol.MailErrGeneric, fmt.Errorf("mailbox collection unavailable outside town")}
		}

		auctionSet := map[uint64]bool{}
		if deliveries, derr := store.TownAuctionDeliveries(ctx, w.account, w.role.ID); derr == nil {
			for _, d := range deliveries {
				auctionSet[d.ID] = true
			}
		}
		legacySet := map[uint64]bool{}
		var legacyScope storage.LegacyPreviewMailbox
		hasLegacy := w.legacyMailboxEnabled() && w.loot != nil && w.role.ConfigVersion == w.loot.Catalog.Source.Checksum
		if hasLegacy {
			legacyScope = w.legacyMailboxScope(now)
			if lmail, lerr := store.ListLegacyPreviewMailbox(ctx, legacyScope, now); lerr == nil {
				for _, m := range lmail {
					legacySet[m.ID] = true
				}
			}
		}

		var playerIDs, auctionIDs, legacyIDs []uint64
		for _, id := range ids {
			switch {
			case storage.IsPlayerMailID(id):
				playerIDs = append(playerIDs, id)
			case auctionSet[id] || (!legacySet[id] && isTownAuctionSequentialID(id)):
				auctionIDs = append(auctionIDs, id)
			default:
				legacyIDs = append(legacyIDs, id)
			}
		}

		beforeBag, beforeBagErr := inventory.ReadBag(w.role.State)
		var committed []uint64
		var wallet *outboundPacket
		var firstErr error

		if len(playerIDs) > 0 {
			saved, col, perr := store.CollectPlayerMails(ctx, w.account, w.role.ID, playerIDs, w.grantPlayerMailAttachment)
			if perr != nil {
				if firstErr == nil {
					firstErr = perr
				}
			} else {
				saved.WireID = w.role.WireID
				w.role = saved
				committed = append(committed, col...)
			}
		}

		if len(auctionIDs) > 0 {
			auctionInv, aerr := w.buildLiveAuctionCollectInventory()
			if aerr != nil {
				if firstErr == nil {
					firstErr = aerr
				}
			} else if nextSaved, cerr := store.CollectTownAuctionDelivery(ctx, w.account, w.role.ID, auctionIDs, auctionInv); cerr != nil {
				if firstErr == nil {
					firstErr = cerr
				}
			} else {
				nextSaved.WireID = w.role.WireID
				w.role = nextSaved
				committed = append(committed, auctionIDs...)
			}
		}

		if len(legacyIDs) > 0 {
			if !hasLegacy {
				if firstErr == nil {
					firstErr = storage.ErrMailNotFound
				}
			} else {
				passBag := inventory.LegacyPassBag{Rules: w.loot.BagRules}
				nextSaved, _, lerr := store.CollectLegacyPreviewMailboxWithWallet(ctx, legacyScope, now, legacyIDs,
					func(role storage.Character, template uint32) (json.RawMessage, error) {
						state, _, err := w.prepareSummerReward(role, template)
						return state, err
					}, passBag.Grant, w.grantPreviewSourceAttachment, func(role storage.Character, stones *uint32) error {
						if stones != nil {
							pkt, err := wisdomWalletPacket(*stones)
							if err != nil {
								return err
							}
							wallet = &pkt
						}
						return nil
					})
				if lerr != nil {
					if firstErr == nil {
						firstErr = lerr
					}
				} else {
					nextSaved.WireID = w.role.WireID
					w.role = nextSaved
					committed = append(committed, legacyIDs...)
				}
			}
		}

		if len(committed) == 0 {
			if firstErr == nil {
				firstErr = storage.ErrMailNotFound
			}
			return nil, firstErr
		}

		inv, ierr := w.buildLiveMailInventoryUpdate(ctx, w.role)
		if ierr != nil {
			return nil, mailboxError{protocol.MailErrGeneric, ierr}
		}
		ack, aerr := protocol.MailboxReceiveCollected(committed)
		if aerr != nil {
			return nil, mailboxError{protocol.MailErrGeneric, aerr}
		}
		out := []outboundPacket{{Name: "mailbox_inventory", Kind: 0, ID: 14, Payload: inv}}
		if beforeBagErr == nil {
			if afterBag, berr := inventory.ReadBag(w.role.State); berr == nil {
				if itemRowsChanged(beforeBag.AvatarRows(), afterBag.AvatarRows()) {
					if p, perr := protocol.US224AvatarUpdateWithEmblems(afterBag.AvatarRows(), afterBag.AvatarEmblemMap()); perr == nil {
						out = append(out, outboundPacket{Name: "mailbox_avatar_inventory", Kind: 0, ID: 14, Payload: p})
					}
				}
				if itemRowsChanged(beforeBag.CreatureRows(), afterBag.CreatureRows()) {
					if p, perr := protocol.US224CreatureUpdate(afterBag.CreatureRows()); perr == nil {
						out = append(out, outboundPacket{Name: "mailbox_creature_inventory", Kind: 0, ID: 14, Payload: p})
					}
				}
				if itemRowsChanged(beforeBag.InsigniaRows(), afterBag.InsigniaRows()) {
					if p, perr := protocol.US224InsigniaUpdate(afterBag.InsigniaRows()); perr == nil {
						out = append(out, outboundPacket{Name: "mailbox_insignia_inventory", Kind: 0, ID: 14, Payload: p})
					}
				}
				if itemRowsChanged(beforeBag.TalismanRows(), afterBag.TalismanRows()) {
					if p, perr := protocol.US224TalismanUpdate(afterBag.TalismanRows()); perr == nil {
						out = append(out, outboundPacket{Name: "mailbox_talisman_inventory", Kind: 0, ID: 14, Payload: p})
					}
				}
			}
		}
		if wallet != nil {
			out = append(out, *wallet)
		}
		out = append(out, outboundPacket{Name: "mailbox_receive_ack", Kind: 1, ID: cmd, Payload: ack})
		w.refreshKnownMailIDs(ctx, now)
		if len(w.lastKnownMailIDs) == 0 {
			out = append(out, outboundPacket{Name: "mailbox_new_mail_clear", Kind: 0, ID: protocol.NotiNewMail, Payload: protocol.NewMailNotify(0)})
		}
		return out, nil

	case protocol.CmdMailboxStateChange: // 134: 0=delete, 2=mark read, 3=return
		ids, mode, err := protocol.DecodeMailboxStateChange(body)
		if err != nil {
			return nil, mailboxError{protocol.MailErrGeneric, err}
		}
		switch mode {
		case protocol.MailStateRead: // 2: mark read only; never collect or delete
			if err := store.MarkMailsRead(ctx, w.account, w.role.ID, ids); err != nil {
				return nil, err
			}
			ack, err := protocol.MailboxStateChanged(ids, protocol.MailStateRead)
			if err != nil {
				return nil, mailboxError{protocol.MailErrGeneric, err}
			}
			w.refreshKnownMailIDs(ctx, now)
			out := []outboundPacket{{Name: "mailbox_mark_read_ack", Kind: 1, ID: cmd, Payload: ack}}
			if len(w.lastKnownMailIDs) == 0 {
				out = append(out, outboundPacket{Name: "mailbox_new_mail_clear", Kind: 0, ID: protocol.NotiNewMail, Payload: protocol.NewMailNotify(0)})
			}
			return out, nil

		case protocol.MailStateDelete: // 0: delete empty/collected mails; idempotent for auto-delete after CMD 95
			var playerIDs []uint64
			for _, id := range ids {
				if storage.IsPlayerMailID(id) {
					playerIDs = append(playerIDs, id)
				}
			}
			if len(playerIDs) > 0 {
				if _, err := store.DeletePlayerMails(ctx, w.account, w.role.ID, playerIDs); err != nil {
					if errors.Is(err, storage.ErrMailHasAttachment) {
						return nil, mailboxError{protocol.MailErrGeneric, err}
					}
					return nil, err
				}
			}
			// For auction/legacy IDs, reject only if still uncollected; if already collected, succeed idempotently.
			pendingSet := map[uint64]bool{}
			if deliveries, derr := store.TownAuctionDeliveries(ctx, w.account, w.role.ID); derr == nil {
				for _, d := range deliveries {
					pendingSet[d.ID] = true
				}
			}
			if w.legacyMailboxEnabled() && w.loot != nil && w.role.ConfigVersion == w.loot.Catalog.Source.Checksum {
				if lmail, lerr := store.ListLegacyPreviewMailbox(ctx, w.legacyMailboxScope(now), now); lerr == nil {
					for _, m := range lmail {
						pendingSet[m.ID] = true
					}
				}
			}
			for _, id := range ids {
				if !storage.IsPlayerMailID(id) && pendingSet[id] {
					return nil, mailboxError{protocol.MailErrGeneric, storage.ErrMailHasAttachment}
				}
			}
			ack, err := protocol.MailboxStateChanged(ids, protocol.MailStateDelete)
			if err != nil {
				return nil, mailboxError{protocol.MailErrGeneric, err}
			}
			w.refreshKnownMailIDs(ctx, now)
			out := []outboundPacket{{Name: "mailbox_delete_ack", Kind: 1, ID: cmd, Payload: ack}}
			if len(w.lastKnownMailIDs) == 0 {
				out = append(out, outboundPacket{Name: "mailbox_new_mail_clear", Kind: 0, ID: protocol.NotiNewMail, Payload: protocol.NewMailNotify(0)})
			}
			return out, nil

		case protocol.MailStateReturn: // 3: return player mail to sender
			returned, err := store.ReturnPlayerMails(ctx, w.account, w.role.ID, ids, now)
			if err != nil {
				return nil, mailboxError{protocol.MailErrGeneric, err}
			}
			for _, rm := range returned {
				if w.worldHub() != nil && rm.RecipientCharID > 0 {
					w.worldHub().NotifyNewMail(rm.RecipientCharID, 1)
				}
			}
			ack, err := protocol.MailboxStateChanged(ids, protocol.MailStateReturn)
			if err != nil {
				return nil, mailboxError{protocol.MailErrGeneric, err}
			}
			w.refreshKnownMailIDs(ctx, now)
			out := []outboundPacket{{Name: "mailbox_return_ack", Kind: 1, ID: cmd, Payload: ack}}
			if len(w.lastKnownMailIDs) == 0 {
				out = append(out, outboundPacket{Name: "mailbox_new_mail_clear", Kind: 0, ID: protocol.NotiNewMail, Payload: protocol.NewMailNotify(0)})
			}
			return out, nil
		}

	case protocol.CmdMailSendSingle, protocol.CmdMailSendMulti: // 94 / 315
		if w.activeDungeon != nil {
			return nil, mailboxError{protocol.MailErrGeneric, fmt.Errorf("cannot send mail inside dungeon")}
		}
		req, err := protocol.DecodeMailSend(cmd, body)
		if err != nil {
			return nil, mailboxError{protocol.MailErrGeneric, err}
		}
		recipient, found, err := store.LookupCharacterByName(ctx, req.Recipient)
		if err != nil {
			return nil, mailboxError{protocol.MailErrGeneric, err}
		}
		if !found {
			// Check Town AI player for text-only thank-you whisper.
			if ai, ok := w.lookupTownAIByName(req.Recipient); ok && ai != nil && len(req.Attachments) == 0 && req.Gold == 0 {
				saved, _, cerr := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion,
					fmt.Sprintf("mail_ai/%d/%d", w.role.ID, now.UnixNano()), "us100-mail-ai-v1",
					func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
						b, berr := inventory.ReadBag(cur.State)
						if berr != nil {
							return nil, nil, berr
						}
						if b.Gold < mailSendPostage {
							return nil, nil, errMailGoldCap
						}
						b.Gold -= mailSendPostage
						next, serr := inventory.SaveBag(cur.State, b)
						return next, json.RawMessage(`{"ai":true}`), serr
					})
				if cerr != nil {
					return nil, cerr
				}
				saved.WireID = w.role.WireID
				w.role = saved
				inv, _ := w.buildLiveMailInventoryUpdate(ctx, saved)
				out := []outboundPacket{
					{Name: "mailbox_inventory", Kind: 0, ID: 14, Payload: inv},
					{Name: "mail_send_ack", Kind: 1, ID: cmd, Payload: protocol.MailSendSuccess()},
				}
				if msg, merr := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, w.socialServerID(), "Got your mail, thanks!", ai.Name); merr == nil {
					out = append(out, outboundPacket{Name: "mail_send_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
				}
				return out, nil
			}
			return nil, mailboxError{protocol.MailErrRecipientNotFound, storage.ErrMailRecipient}
		}
		if recipient.ID == w.role.ID {
			return nil, mailboxError{protocol.MailErrSelfSend, fmt.Errorf("cannot send mail to self")}
		}
		if store.IsBlacklisted(ctx, recipient.ID, w.role.Name) {
			return nil, mailboxError{protocol.MailErrGeneric, fmt.Errorf("recipient has blacklisted sender")}
		}

		totalGold := uint64(mailSendPostage) + uint64(req.Gold)
		if totalGold > math.MaxUint32 {
			return nil, mailboxError{protocol.MailErrGoldLimit, errMailGoldCap}
		}

		savedSender, _, serr := store.SendPlayerMails(
			ctx,
			w.account, w.role.ID,
			recipient.AccountID, recipient.ID,
			w.role.Name, recipient.Name,
			req.Body,
			mailSendPostage, req.Gold,
			nil,
			now,
			func(cur storage.Character) (json.RawMessage, []storage.PlayerMailItem, error) {
				var extracted []storage.PlayerMailItem
				b, berr := inventory.ReadBag(cur.State)
				if berr != nil {
					return nil, nil, berr
				}
				if uint64(b.Gold) < totalGold {
					return nil, nil, mailboxError{protocol.MailErrGoldLimit, errMailGoldCap}
				}
				b.Gold -= uint32(totalGold)
				for _, att := range req.Attachments {
					if att.Space != 0 {
						return nil, nil, mailboxError{protocol.MailErrInvalidItem, storage.ErrAuctionItem}
					}
					taken := false
					for i, eq := range b.Equipment {
						if eq.Slot == att.Slot && eq.Template == att.ItemID && att.Count == 1 {
							if !townAuctionEquipmentUnlocked(eq) {
								return nil, nil, mailboxError{protocol.MailErrInvalidItem, storage.ErrAuctionItem}
							}
							rawEq, _ := json.Marshal(eq)
							extracted = append(extracted, storage.PlayerMailItem{
								Template:   eq.Template,
								Count:      1,
								ItemKind:   "equipment",
								Upgrade:    eq.EffectiveUpgrade(),
								Durability: eq.Durability,
								Equipment:  rawEq,
							})
							b.Equipment = append(b.Equipment[:i], b.Equipment[i+1:]...)
							taken = true
							break
						}
					}
					if taken {
						continue
					}
					for i, row := range b.Items {
						if row.Slot == att.Slot && row.Template == att.ItemID && row.Amount >= att.Count {
							if !townAuctionUnlocked(row) {
								return nil, nil, mailboxError{protocol.MailErrInvalidItem, storage.ErrAuctionItem}
							}
							kind := "material"
							if w.loot != nil {
								if meta, ok := w.loot.Catalog.Items[row.Template]; ok && meta.Kind != "" {
									kind = meta.Kind
								}
							}
							extracted = append(extracted, storage.PlayerMailItem{
								Template: row.Template,
								Count:    att.Count,
								ItemKind: kind,
								Upgrade:  row.Upgrade,
							})
							if row.Amount == att.Count {
								b.Items = append(b.Items[:i], b.Items[i+1:]...)
							} else {
								b.Items[i].Amount -= att.Count
							}
							taken = true
							break
						}
					}
					if !taken {
						return nil, nil, mailboxError{protocol.MailErrInvalidItem, storage.ErrAuctionItem}
					}
				}
				nextState, err := inventory.SaveBag(cur.State, b)
				return nextState, extracted, err
			},
		)
		if serr != nil {
			return nil, serr
		}

		savedSender.WireID = w.role.WireID
		w.role = savedSender

		if w.worldHub() != nil {
			w.worldHub().NotifyNewMail(recipient.ID, 1)
		}
		inv, _ := w.buildLiveMailInventoryUpdate(ctx, savedSender)
		return []outboundPacket{
			{Name: "mailbox_inventory", Kind: 0, ID: 14, Payload: inv},
			{Name: "mail_send_ack", Kind: 1, ID: cmd, Payload: protocol.MailSendSuccess()},
		}, nil
	}

	return nil, mailboxError{protocol.MailErrGeneric, fmt.Errorf("unsupported live mailbox command %d", cmd)}
}
