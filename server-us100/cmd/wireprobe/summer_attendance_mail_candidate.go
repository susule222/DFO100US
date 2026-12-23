package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func (w *worldSession) summerMailScope(start, end time.Time) storage.SummerMailScope {
	return storage.SummerMailScope{Account: w.account, Role: w.role.ID, Source: w.role.ConfigVersion, Start: start, End: end}
}

func (w *worldSession) legacyMailboxEnabled() bool {
	return w != nil && (w.summerMailboxCandidate || (w.legacyBatchPreview && len(w.legacyPassMailFlows) != 0) ||
		w.welcomeMiningMailScope() != nil || w.wisdomQuestMailScope() != nil || w.pixelMissionMailScope() != nil)
}

func (w *worldSession) pixelMissionMailScope() *storage.PixelMissionMailScope {
	if w == nil || !w.legacyBatchPreview || w.wisdom == nil || !w.wisdom.combinedClient ||
		w.wisdom.pixelOpen == nil || w.wisdom.pixelOpen.missionMail == nil || w.characters == nil || w.characters.Store == nil ||
		w.loot == nil || w.loot.Store != w.characters.Store || w.account <= 0 || w.role.ID <= 0 || w.role.AccountID != w.account ||
		w.role.ConfigVersion != w.wisdom.source || w.loot.Catalog.Source.Checksum != w.wisdom.source {
		return nil
	}
	start, end, _ := w.wisdom.pixelOpen.window.ActiveWindow(time.Time{})
	if start.IsZero() || end.Sub(start) != 42*24*time.Hour {
		return nil
	}
	return &storage.PixelMissionMailScope{Owner: storage.PixelFatigueOwner{Account: w.account, Role: w.role.ID,
		Source: w.wisdom.source, Season: events.SummerSeasonKey(start)}, Start: start, End: end, Prize: *w.wisdom.pixelOpen.missionMail}
}

func (w *worldSession) grantPreviewSourceAttachment(role storage.Character, item catalog.LootItem, amount uint32) (json.RawMessage, error) {
	if item.ID != catalog.PixelKillMissionRewardItem {
		return w.grantWelcomeMiningAttachment(role, item, amount)
	}
	scope := w.pixelMissionMailScope()
	if scope == nil || role.ID != scope.Owner.Role || role.AccountID != scope.Owner.Account ||
		role.ConfigVersion != scope.Owner.Source || item.Kind != "stackable" || !item.RewardOnly ||
		item.StackableType != "[waste]" || amount != 1 {
		return nil, fmt.Errorf("invalid paired 617 attachment")
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return nil, err
	}
	bag, _, err = bag.Add(catalog.LootCatalog{Source: w.loot.Catalog.Source,
		Items: map[uint32]catalog.LootItem{item.ID: item}}, w.loot.BagRules, item.ID, amount)
	if err != nil {
		return nil, err
	}
	return inventory.SaveBag(role.State, bag)
}

func (w *worldSession) wisdomQuestMailScope() *storage.WisdomQuestMailScope {
	if w == nil || !w.legacyBatchPreview || w.wisdom == nil || !w.wisdom.combinedClient || w.wisdom.questMail == nil ||
		w.account <= 0 || w.role.ID <= 0 || w.role.AccountID != w.account || w.role.ConfigVersion != w.wisdom.source ||
		w.characters == nil || w.characters.Store == nil || w.loot == nil || w.loot.Store != w.characters.Store ||
		w.loot.Catalog.Source.Checksum != w.wisdom.source {
		return nil
	}
	start, end, _ := w.wisdom.window.ActiveWindow(time.Time{})
	if start.IsZero() || !end.After(start) {
		return nil
	}
	return &storage.WisdomQuestMailScope{Owner: storage.WisdomOwner{Account: w.account, Role: w.role.ID,
		Source: w.wisdom.source, Season: events.SummerSeasonKey(start)}, Start: start, End: end, Rules: *w.wisdom.questMail}
}

func (w *worldSession) legacyMailboxScope(now time.Time) storage.LegacyPreviewMailbox {
	scope := storage.LegacyPreviewMailbox{Account: w.account, Role: w.role.ID, Source: w.role.ConfigVersion}
	if w.summerMailboxCandidate {
		if policy := w.eventPolicy().SummerAttendance; policy.Enabled {
			start, end, _ := policy.ActiveWindow(now)
			// Existing owned 612 mail remains collectible after the earn window.
			s := w.summerMailScope(start, end)
			scope.Summer = &s
		}
	}
	if w.legacyBatchPreview {
		scope.Passes = w.legacyPassMailFlows
		scope.Mining = w.welcomeMiningMailScope()
		scope.Wisdom = w.wisdomQuestMailScope()
		scope.Pixel = w.pixelMissionMailScope()
	}
	return scope
}

// handleLegacyPreviewMailbox is shared by the disposable batch preview and
// the isolated replay. This is one full snapshot for all configured ledgers.
// NOTI97 replaces the native mail cache. This owns the whole preview inbox
// and must not be attached to an ordinary/shared mailbox as a second list.
func (w *worldSession) handleLegacyPreviewMailbox(ctx context.Context, cmd uint16, body []byte, now time.Time) ([]outboundPacket, error) {
	if !w.legacyMailboxEnabled() || w.characters == nil || w.characters.Store == nil || w.loot == nil ||
		w.role.AccountID != w.account || w.role.ID == 0 || w.role.ConfigVersion != w.loot.Catalog.Source.Checksum {
		return nil, fmt.Errorf("legacy preview mailbox is not in scope")
	}
	scope := w.legacyMailboxScope(now)
	store := w.characters.Store
	switch cmd {
	case protocol.CmdMailboxOpen:
		if err := protocol.DecodeMailboxOpen(body); err != nil {
			return nil, err
		}
		mail, err := store.ListLegacyPreviewMailbox(ctx, scope, now)
		if err != nil {
			return nil, err
		}
		items := make([]protocol.PassMailboxListEntry, 0, len(mail))
		for _, m := range mail {
			if uint32(m.Event) == protocol.EventIDPixelWarrior {
				if scope.Pixel == nil || m.Template != catalog.PixelKillMissionRewardItem ||
					m.Title != "event_617_mail_title_02" || m.Body != "event_617_mail_msg_02" {
					return nil, fmt.Errorf("unpaired 617 reward attachment")
				}
				items = append(items, protocol.PassMailboxListEntry{ID: m.ID, Template: m.Template, Amount: m.Amount,
					Label: "Arcade Legend Online", Body: "Your limited mission reward is attached."})
				continue
			}
			if uint32(m.Event) == protocol.EventIDWisdomSimulator {
				if scope.Wisdom == nil || m.Template != catalog.WisdomStoneTemplate {
					return nil, fmt.Errorf("unpaired simulator wallet attachment")
				}
				items = append(items, protocol.PassMailboxListEntry{ID: m.ID, Template: m.Template, Amount: m.Amount,
					Label: "Wisdom Simulator", Body: "Quest reward attached."})
				continue
			}
			if m.Event == 512 {
				if m.Title != catalog.WelcomeMiningMailTitle || m.Body != catalog.WelcomeMiningMailBody {
					return nil, fmt.Errorf("unverified mining mail text source")
				}
				// The original UV references are retained out of band.
				// Stock 96/97 reads a narrow string: use visible ASCII.
				items = append(items, protocol.PassMailboxListEntry{ID: m.ID, Template: m.Template, Amount: m.Amount,
					Label: "Welcome Mining", Body: "Your mining reward is attached."})
				continue
			}
			if m.Event == 612 {
				items = append(items, protocol.PassMailboxListEntry{ID: m.ID, Template: m.Template, Amount: m.Amount,
					Label: "Summer Attendance", Body: "Your Summer Attendance reward is attached."})
				continue
			}
			item, err := formatPassMailboxItem(scope.Passes, m)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		var auctionDeliveries []storage.TownAuctionDelivery
		if w.townAuctionEnabled {
			auctionDeliveries, err = store.TownAuctionDeliveries(ctx, w.account, w.role.ID)
			if err != nil {
				return nil, err
			}
			for _, d := range auctionDeliveries {
				bodyText := "Your auction material is attached."
				if d.ItemKind == "equipment" {
					bodyText = "Your auction equipment is attached."
				} else if d.Gold != 0 {
					bodyText = "Your auction proceeds are attached."
				}
				entry := protocol.PassMailboxListEntry{
					ID:       d.ID,
					Template: d.Template,
					Amount:   d.Count,
					Gold:     d.Gold,
					Label:    "Auction",
					Body:     bodyText,
				}
				if d.ItemKind == "equipment" && d.Template != 0 {
					row := inventory.EquipmentRow(auctionEquipmentRecord(d.Template, d.Durability, d.Upgrade, d.Equipment))
					entry.Amount = 1
					entry.ItemRecord = &row
				}
				items = append(items, entry)
			}
		}
		encodeList := func(entries []protocol.PassMailboxListEntry) ([]byte, error) {
			if len(auctionDeliveries) > 0 {
				return protocol.UnifiedLiveMailboxFullList(entries)
			}
			if scope.Wisdom != nil || scope.Pixel != nil {
				return protocol.WisdomPreviewMailboxFullList(entries)
			}
			return protocol.PassMailboxFullList(entries)
		}
		list, err := encodeList(items)
		if err != nil && len(items) > 172 && (scope.Wisdom != nil || scope.Pixel != nil || len(auctionDeliveries) > 0) {
			// Keep the full list on a single native update. Do not drop
			// rows or send a second snapshot that clears the first.
			for i := range items {
				items[i].Body = "Reward."
				if i < len(mail) {
					switch mail[i].Event {
					case 516:
						items[i].Label = "Arad Pass"
					case 802:
						items[i].Label = "Blitz Pass"
					}
				}
			}
			list, err = encodeList(items)
		}
		if err != nil {
			return nil, err
		}
		w.refreshKnownMailIDs(ctx, now)
		return []outboundPacket{{"legacy_preview_mailbox_list", 0, protocol.NotiMailboxList, list},
			{"legacy_preview_mailbox_open", 1, cmd, protocol.PassMailboxOpenOK()}}, nil
	case protocol.CmdMailboxReceive, protocol.CmdMailboxAttachments:
		var ids []uint64
		var err error
		if cmd == protocol.CmdMailboxReceive {
			ids, err = protocol.DecodeMailboxReceive(body)
		} else {
			ids, err = protocol.DecodeMailboxAttachments(body)
		}
		if err != nil {
			return nil, err
		}
		if cmd == protocol.CmdMailboxReceive {
			if _, err := protocol.MailboxReceiveCollected(ids); err != nil {
				return nil, err
			}
		} else if _, err := protocol.MailboxAttachmentsCollected(ids); err != nil {
			return nil, err
		}
		var legacyIDs, auctionIDs []uint64
		if !w.townAuctionEnabled {
			legacyIDs = ids
		} else {
			deliveries, derr := store.TownAuctionDeliveries(ctx, w.account, w.role.ID)
			if derr != nil {
				return nil, derr
			}
			auctionSet := make(map[uint64]bool, len(deliveries))
			for _, d := range deliveries {
				auctionSet[d.ID] = true
			}
			legacyMail, lerr := store.ListLegacyPreviewMailbox(ctx, scope, now)
			if lerr != nil {
				return nil, lerr
			}
			legacySet := make(map[uint64]bool, len(legacyMail))
			for _, m := range legacyMail {
				legacySet[m.ID] = true
			}
			for _, id := range ids {
				if auctionSet[id] || (!legacySet[id] && isTownAuctionSequentialID(id)) {
					auctionIDs = append(auctionIDs, id)
				} else {
					legacyIDs = append(legacyIDs, id)
				}
			}
		}
		var committed []uint64
		var inv []byte
		var wallet *outboundPacket
		saved := w.role
		if len(legacyIDs) > 0 {
			passBag := inventory.LegacyPassBag{Rules: w.loot.BagRules}
			saved, _, err = store.CollectLegacyPreviewMailboxWithWallet(ctx, scope, now, legacyIDs,
				func(role storage.Character, template uint32) (json.RawMessage, error) {
					state, _, err := w.prepareSummerReward(role, template)
					return state, err
				}, passBag.Grant, w.grantPreviewSourceAttachment, func(role storage.Character, stones *uint32) error {
					bag, err := inventory.ReadBag(role.State)
					if err != nil {
						return err
					}
					inv, err = protocol.US224InventoryUpdate(bag.Rows())
					if err != nil {
						return err
					}
					if stones != nil {
						pkt, err := wisdomWalletPacket(*stones)
						if err != nil {
							return err
						}
						wallet = &pkt
					}
					return nil
				})
			if err != nil {
				return nil, err
			}
			saved.WireID = w.role.WireID
			w.role = saved
			committed = append(committed, legacyIDs...)
		}
		if len(auctionIDs) > 0 {
			if w.activeDungeon != nil || w.selectingDungeon || w.inTutorial {
				if len(committed) == 0 {
					return nil, fmt.Errorf("town auction mailbox delivery unavailable outside town")
				}
			} else if auctionInv, _, aerr := w.buildTownAuctionInventory(); aerr != nil {
				if len(committed) == 0 {
					return nil, aerr
				}
			} else if nextSaved, cerr := store.CollectTownAuctionDelivery(ctx, w.account, w.role.ID, auctionIDs, auctionInv); cerr != nil {
				if len(committed) == 0 {
					return nil, cerr
				}
			} else {
				saved = nextSaved
				saved.WireID = w.role.WireID
				w.role = saved
				bag, berr := inventory.ReadBag(saved.State)
				if berr != nil {
					return nil, berr
				}
				rows := bag.Rows()
				if acctMats, merr := store.AccountMaterials(w.account); merr == nil && len(acctMats) > 0 {
					rows = inventory.MergeAccountCubeSoulRows(rows, acctMats)
				}
				inv, err = protocol.US224InventoryUpdate(rows)
				if err != nil {
					return nil, err
				}
				committed = append(committed, auctionIDs...)
			}
		}
		if len(committed) > 0 && len(inv) == 0 {
			bag, berr := inventory.ReadBag(w.role.State)
			if berr != nil {
				return nil, berr
			}
			inv, err = protocol.US224InventoryUpdate(bag.Rows())
			if err != nil {
				return nil, err
			}
		}
		var ack []byte
		if cmd == protocol.CmdMailboxReceive {
			ack, err = protocol.MailboxReceiveCollected(committed)
		} else {
			ack, err = protocol.MailboxAttachmentsCollected(committed)
		}
		if err != nil {
			return nil, err
		}
		out := []outboundPacket{{"legacy_preview_mailbox_inventory", 0, 14, inv}}
		if wallet != nil {
			out = append(out, *wallet)
		}
		w.refreshKnownMailIDs(ctx, now)
		return append(out, outboundPacket{"legacy_preview_mailbox_attachment", 1, cmd, ack}), nil
	default:
		return nil, fmt.Errorf("unsupported legacy preview mailbox command: %d", cmd)
	}
}
