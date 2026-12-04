package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func (v *spacetimeRuntime) verifyTerminalDropProof(path string) error {
	if v == nil || v.terminalDrops == nil || v.client.candidateSHA == "" || !v.client.rewardSprites {
		return fmt.Errorf("Spacetime terminal drop proof requires the matched reward client")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var p struct {
		Status     string              `json:"status"`
		Client     string              `json:"candidate_sha256"`
		Bundle     string              `json:"source_rules_sha256"`
		Items      int                 `json:"items"`
		Frames     int                 `json:"distinct_frames"`
		Missing    []string            `json:"missing"`
		Unresolved []json.RawMessage   `json:"unresolved_owners"`
		Difference []json.RawMessage   `json:"non_expiry_semantic_delta"`
		Dated      map[uint32][]string `json:"original_dated_items"`
	}
	if err := json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&p); err != nil {
		return err
	}
	if p.Status != "static_only" || p.Client != v.client.candidateSHA || p.Bundle != v.bundleSHA ||
		p.Items != len(v.sourceDrops.Equipment)+len(v.sourceDrops.Stackable) || p.Frames != 332 ||
		len(p.Missing) != 0 || len(p.Unresolved) != 0 || len(p.Difference) != 0 ||
		len(p.Dated) != len(v.terminalDrops.blocked) {
		return fmt.Errorf("unmatched or incomplete Spacetime terminal drop proof")
	}
	for id, dates := range p.Dated {
		if len(dates) != 1 || !v.terminalDrops.blocked[id] {
			return fmt.Errorf("unmatched Spacetime dated drop proof for %d", id)
		}
	}
	return nil
}

type spacetimeDropRuntime struct {
	tables   map[uint32]events.SpacetimeTerminalTable
	material catalog.LootCatalog
	blocked  map[uint32]bool
}

// The candidate launch identifies the same archive for both handler and
// inventory. Never insert these 244 reward gears into ordinary item rolls.
func (v *spacetimeRuntime) configureTerminalDrops(base *inventory.EquipmentCatalog, bag inventory.BagRules) (*inventory.EquipmentCatalog, error) {
	if v == nil || v.terminalDrops != nil || bag.Source != v.catalog.Source.Checksum ||
		bag.EquipmentSlots[0] == 0 || bag.EquipmentSlots[0] > bag.EquipmentSlots[1] ||
		len(v.sourceDrops.Equipment) != 244 || len(v.sourceDrops.Stackable) != 14 {
		return nil, fmt.Errorf("Spacetime drops require their exact source bundle and inventory policy")
	}
	gear, err := base.WithScriptedRewardEquipment(v.catalog.Source.Checksum, v.sourceDrops.Equipment)
	if err != nil {
		return nil, err
	}
	result := &spacetimeDropRuntime{
		tables: map[uint32]events.SpacetimeTerminalTable{}, blocked: map[uint32]bool{},
		material: catalog.LootCatalog{Source: v.catalog.Source, Items: map[uint32]catalog.LootItem{}},
	}
	seenGear, seenStack := map[uint32]bool{}, map[uint32]bool{}
	for _, pool := range v.rules.DropPools {
		for _, id := range pool.Items {
			if _, found := v.sourceDrops.Equipment[id]; !found || seenGear[id] {
				return nil, fmt.Errorf("missing/duplicate Spacetime equipment projection %d", id)
			}
			_, rarity, ok := gear.Meta(id)
			if !ok || (pool.Index == 4 && rarity != 7) || (pool.Index != 4 && rarity != 4) {
				return nil, fmt.Errorf("Spacetime rarity/definition mismatch for %d", id)
			}
			seenGear[id] = true
		}
		for _, row := range pool.Extras {
			id := row.Template
			if seenStack[id] {
				continue
			}
			seenStack[id] = true
			src := v.sourceDrops.Stackable[id]
			item, err := catalog.ParseSpacetimeDropStackable(id, src)
			if err != nil {
				return nil, err
			}
			for _, cell := range src.Cells {
				if cell.Type == 3 && cell.Text == "[expiration date]" {
					// Leave its probability mass in the table. The dated
					// legacy items are already expired; don't replace/reroll.
					result.blocked[id] = true
				}
			}
			if result.blocked[id] {
				continue
			}
			slot := item.StackableType
			if alias, ok := bag.SlotAliases[slot]; ok {
				slot = alias
			}
			if bag.Slots[slot][0] == 0 {
				return nil, fmt.Errorf("unmapped Spacetime material category %s", slot)
			}
			result.material.Items[id] = item
		}
	}
	if len(seenGear) != len(v.sourceDrops.Equipment) || len(seenStack) != len(v.sourceDrops.Stackable) {
		return nil, fmt.Errorf("Spacetime drop catalog includes unrelated records")
	}
	for _, route := range v.rules.Routes {
		if route.ID == catalog.SpacetimeFinalDungeon {
			continue
		}
		table, err := events.BuildSpacetimeTerminalTable(v.rules, route.ID)
		if err != nil {
			return nil, err
		}
		result.tables[route.ID] = table
	}
	v.terminalDrops = result
	return gear, nil
}

func (w *worldSession) spacetimeTerminalDrops(entity uint16) ([]protocol.SceneDrop, error) {
	if !w.nativeSpacetimeRun() || w.spacetime.terminalDrops == nil || !w.spacetimeTerminalCleared() {
		return nil, nil
	}
	run, drops := w.activeDungeon, w.spacetime.terminalDrops
	if run.Definition.ID == catalog.SpacetimeFinalDungeon {
		return nil, nil
	}
	table, found := drops.tables[run.Definition.ID]
	if !found || w.loot == nil || w.loot.Equipment == nil || w.characters == nil || w.characters.Store == nil {
		return nil, fmt.Errorf("incomplete Spacetime terminal drop runtime")
	}
	if w.spacetimeRunSeason == "" {
		return nil, fmt.Errorf("missing Spacetime drop season")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	paid, err := w.characters.Store.RecordSpacetimeTerminalDrop(ctx, w.account, w.role.ID, w.role.ConfigVersion,
		w.spacetimeRunSeason, run.RunID, w.spacetime.rules, storage.SpacetimeTerminalDrop{
			DungeonID: run.Definition.ID, Room: run.Room.Map, Fixture: w.spacetime.fixtures[run.Definition.ID], Stage: w.spacetimeRunStage,
		}, func() (events.SpacetimeDropAward, error) {
			a, err := table.Roll()
			if drops.blocked[a.Template] {
				return events.SpacetimeDropAward{}, err
			}
			return a, err
		})
	if err != nil {
		return nil, err
	}
	if drops.blocked[paid.Award.Template] {
		return nil, fmt.Errorf("Spacetime receipt names an expired item")
	}
	if w.drops == nil || w.drops.Run != run.RunID {
		w.drops = loot.NewSession(drops.material, w.loot.Tables, w.loot.Rules, w.loot.Equipment, run.RunID, w.account, w.role.ID, w.role.WireID)
	}
	return w.drops.PlaceScriptedTerminalDrop(run, entity, loot.Award{Template: paid.Award.Template, Amount: paid.Award.Amount})
}
