package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// 512 is an existing 513 ticket source. The isolated variant keeps its
// original CMD680 layout and commits the account grid and the opted-in
// delivery mode together. Neither upstream News event is enabled by this.
func (w *worldSession) handlePairedWelcomeMining(ctx context.Context, cmd uint16, wire []byte,
	req protocol.EventCommand, now time.Time,
) ([]outboundPacket, error) {
	refuse := outboundPacket{"event_512_refused", 1, cmd, protocol.EventCommandRefused(cmd, 2, uint32(eventIDSeriaWelcome))}
	if cmd != protocol.CmdEventAction || (len(wire) != 12 && (len(wire) != 16 || len(req.Args) < 3 || req.Args[2] != 0)) ||
		len(req.Args) < 2 || req.Args[0] > 3 || req.Args[1] > 4 || !w.eventPolicy().Extra.SeriaWelcomeEnabled ||
		w.characters == nil || w.characters.Store == nil || w.loot == nil || w.loot.Store != w.characters.Store ||
		w.spacetime == nil || w.account <= 0 || w.role.AccountID != w.account || w.role.ID <= 0 ||
		w.wisdom.source != w.role.ConfigVersion || w.loot.Catalog.Source.Checksum != w.wisdom.source ||
		w.spacetime.tickets.Source.Checksum != w.wisdom.source {
		return []outboundPacket{refuse}, nil
	}
	if w.wisdom.miningMail != nil {
		scope := w.welcomeMiningMailScope()
		if scope == nil {
			return []outboundPacket{refuse}, nil
		}
		_, st, applied, err := w.characters.Store.QueueWelcomeMiningMail(ctx, *scope, req.Args[0], req.Args[1], now)
		if err != nil {
			return nil, err
		}
		status := welcomeMiningStatus(st)
		if !applied {
			return []outboundPacket{refuse, status}, nil
		}
		// No grant or standalone mailbox snapshot. CMD96 reads the one
		// combined inbox and CMD134 is the only attachment-to-bag path.
		return []outboundPacket{status, welcomeMiningPing(st)}, nil
	}
	var update []byte
	saved, st, applied, err := w.characters.Store.PrepareWelcomeMiningPreview(ctx, w.account, w.role.ID,
		w.wisdom.source, *w.wisdom.mining, req.Args[0], req.Args[1],
		func(active storage.Character, reward catalog.WelcomeMiningReward) (json.RawMessage, error) {
			if reward.Template == 0 {
				return active.State, nil
			}
			src := w.loot.Catalog
			entry := localCatalogEntry(src, reward.Template, reward.Count)
			if reward.Template == catalog.SpacetimeTicketAccount {
				entry = w.spacetime.tickets.Items[reward.Template]
				if entry.Kind != "stackable" || entry.ID != reward.Template || entry.StackableType != "[material]" ||
					entry.Script.SHA256 != "232bb6211896076e75dea5aa977d5244f927dfbcfd586412336b3999e1bed228" {
					return nil, fmt.Errorf("512 ticket has no authenticated material template")
				}
			}
			bag, err := inventory.ReadBag(active.State)
			if err != nil {
				return nil, err
			}
			bag, slot, err := bag.Add(catalog.LootCatalog{Source: src.Source, Items: map[uint32]catalog.LootItem{
				reward.Template: entry,
			}}, w.loot.BagRules, entry.ID, reward.Count)
			if err != nil {
				return nil, err
			}
			if update, err = stackUpdate(bag, slot); err != nil {
				return nil, err
			}
			return inventory.SaveBag(active.State, bag)
		})
	if err != nil {
		return nil, err
	}
	status := welcomeMiningStatus(st)
	if !applied {
		return []outboundPacket{refuse, status}, nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	out := make([]outboundPacket, 0, 3)
	if update != nil {
		out = append(out, outboundPacket{"event_512_paired_reward", 0, 14, update})
	}
	return append(out, status, welcomeMiningPing(st)), nil
}

func welcomeMiningStatus(st storage.WelcomeMiningView) outboundPacket {
	return outboundPacket{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining,
		protocol.Ev512DungeonMiningStatus(st.Pickaxes, st.Stages)}
}

func welcomeMiningPing(st storage.WelcomeMiningView) outboundPacket {
	return outboundPacket{"event_388_mining_ping", 0, protocol.NotiEv388MiningPing,
		protocol.Ev388MiningPing(uint16(st.Pickaxes))}
}

func (w *worldSession) welcomeMiningMailScope() *storage.WelcomeMiningMailScope {
	if w == nil || !w.legacyBatchPreview || w.wisdom == nil || !w.wisdom.combinedClient ||
		w.wisdom.mining == nil || w.wisdom.miningMail == nil || w.spacetime == nil ||
		w.characters == nil || w.characters.Store == nil || w.loot == nil || w.loot.Store != w.characters.Store ||
		w.account <= 0 || w.role.AccountID != w.account || w.role.ID <= 0 ||
		w.role.ConfigVersion != w.wisdom.source || w.loot.Catalog.Source.Checksum != w.wisdom.source ||
		w.spacetime.tickets.Source.Checksum != w.wisdom.source {
		return nil
	}
	return &storage.WelcomeMiningMailScope{Account: w.account, Role: w.role.ID, Source: w.wisdom.source,
		Rules: *w.wisdom.mining, Items: *w.wisdom.miningMail}
}

func (w *worldSession) grantWelcomeMiningAttachment(role storage.Character, item catalog.LootItem, amount uint32) (json.RawMessage, error) {
	if role.ConfigVersion != w.loot.Catalog.Source.Checksum || item.Kind != "stackable" || !item.RewardOnly ||
		(item.StackableType != "[booster]" && item.StackableType != "[material]") {
		return nil, fmt.Errorf("invalid 512 attachment grant scope")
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
