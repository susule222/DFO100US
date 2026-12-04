package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/dungeon"
)

type assetRef struct {
	Path  string `json:"path"`
	SHA   string `json:"sha256"`
	Cells int    `json:"cells"`
}

type activityCandidate struct {
	Source           pvf.ArchiveSnapshot                          `json:"source"`
	State            string                                       `json:"state"`
	Assets           map[uint16][]assetRef                        `json:"assets"`
	EventDungeon     map[uint16][]uint32                          `json:"event_dungeons"`
	Passes           map[uint16]catalog.LegacyPassRules           `json:"passes"`
	PassItems        map[uint16]map[uint32]catalog.LegacyPassItem `json:"pass_items"`
	Halloween        []catalog.LegacyHalloweenDrop                `json:"halloween_drops"`
	HalloweenShop    catalog.LegacyHalloweenShop                  `json:"halloween_shop"`
	HalloweenWisp    uint32                                       `json:"halloween_wisp_template"`
	Spacetime        catalog.LegacySpacetimeRules                 `json:"spacetime"`
	SpacetimeFinal   catalog.LegacySpacetimeFinalChain            `json:"spacetime_final_quest"`
	SpacetimePrize   catalog.LegacySpacetimePrize                 `json:"spacetime_final_prize"`
	SpacetimeTickets map[uint32]catalog.ScriptRecord              `json:"spacetime_ticket_items"`
	SpacetimeDrops   catalog.SpacetimeDropItems                   `json:"spacetime_drop_items"`
	Pixel            catalog.LegacyPixelRules                     `json:"pixel_warrior"`
	Lotus            catalog.LegacyLotusRules                     `json:"lotus"`
	LotusRewards     map[uint32]catalog.ScriptRecord              `json:"lotus_reward_items"`
	PixelPotion      catalog.ScriptRecord                         `json:"pixel_fatigue_potion"`
	Wisdom           catalog.LegacyWisdomRules                    `json:"wisdom_simulator"`
	Unresolved       map[uint16][]uint32                          `json:"unresolved_reward_templates"`
}

func put(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(data, '\n'))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func build(a *pvf.Archive) (activityCandidate, catalog.DungeonCatalog, error) {
	raw := map[uint16][]catalog.ScriptRecord{}
	out := activityCandidate{
		Source: a.Snapshot(), State: "source_only_not_enabled",
		Assets: map[uint16][]assetRef{}, EventDungeon: map[uint16][]uint32{},
		Passes: map[uint16]catalog.LegacyPassRules{}, Unresolved: map[uint16][]uint32{},
	}
	for _, id := range []uint16{513, 516, 612, 617, 618, 651, 802, 4165} {
		for _, path := range catalog.LegacyActivitySources[id] {
			s, err := catalog.ReadScript(a, path)
			if err != nil {
				return out, catalog.DungeonCatalog{}, fmt.Errorf("event %d: %w", id, err)
			}
			raw[id] = append(raw[id], s)
			out.Assets[id] = append(out.Assets[id], assetRef{s.Path, s.SHA256, len(s.Cells)})
		}
	}
	for _, id := range []uint16{516, 802} {
		rules, err := catalog.ParseLegacyPass(id, raw[id][0])
		if err != nil {
			return out, catalog.DungeonCatalog{}, fmt.Errorf("event %d: %w", id, err)
		}
		out.Passes[id] = rules
	}
	var dungeonIDs []uint32
	for _, id := range []uint16{513, 651} {
		ids, err := catalog.ParseLegacyEventDungeons(id, raw[id][0])
		if err != nil {
			return out, catalog.DungeonCatalog{}, err
		}
		out.EventDungeon[id] = ids
		dungeonIDs = append(dungeonIDs, ids...)
	}
	var err error
	out.Pixel, err = catalog.ParseLegacyPixel(raw[617][0])
	if err != nil {
		return out, catalog.DungeonCatalog{}, fmt.Errorf("event 617: %w", err)
	}
	out.Lotus, err = catalog.ParseLegacyLotus(raw[618][0])
	if err != nil {
		return out, catalog.DungeonCatalog{}, fmt.Errorf("event 618: %w", err)
	}
	out.Wisdom, err = catalog.ParseLegacyWisdom(raw[4165][0], raw[4165][1])
	if err != nil {
		return out, catalog.DungeonCatalog{}, fmt.Errorf("event 4165: %w", err)
	}
	out.Spacetime, err = catalog.ParseLegacySpacetime(raw[513][0])
	if err != nil {
		return out, catalog.DungeonCatalog{}, err
	}
	out.SpacetimeTickets = map[uint32]catalog.ScriptRecord{}
	for _, id := range out.Spacetime.Tickets {
		s, e := catalog.ReadScript(a, catalog.SpacetimeTicketScript(id))
		if e != nil {
			return out, catalog.DungeonCatalog{}, e
		}
		if _, e = catalog.ParseLegacySpacetimeTicket(id, s); e != nil {
			return out, catalog.DungeonCatalog{}, e
		}
		out.SpacetimeTickets[id] = s
		out.Assets[513] = append(out.Assets[513], assetRef{s.Path, s.SHA256, len(s.Cells)})
	}
	out.SpacetimeFinal, err = catalog.ParseLegacySpacetimeFinalChain(raw[513][1], raw[513][2])
	if err != nil {
		return out, catalog.DungeonCatalog{}, err
	}
	var prize [2]catalog.ScriptRecord
	for i, path := range [2]string{catalog.SpacetimeFinalRewardPath, catalog.SpacetimeFinalAuraPath} {
		prize[i], err = catalog.ReadScript(a, path)
		if err != nil {
			return out, catalog.DungeonCatalog{}, err
		}
		out.Assets[513] = append(out.Assets[513], assetRef{prize[i].Path, prize[i].SHA256, len(prize[i].Cells)})
	}
	out.SpacetimePrize, err = catalog.ParseLegacySpacetimePrize(prize[0], prize[1])
	if err != nil {
		return out, catalog.DungeonCatalog{}, err
	}
	for _, path := range out.SpacetimePrize.AuraEffect {
		effect, err := catalog.ReadScript(a, strings.ToLower(path))
		if err != nil {
			return out, catalog.DungeonCatalog{}, err
		}
		out.Assets[513] = append(out.Assets[513], assetRef{effect.Path, effect.SHA256, len(effect.Cells)})
	}
	out.Halloween, err = catalog.ParseLegacyHalloweenDrops(raw[651][0], out.EventDungeon[651])
	if err != nil {
		return out, catalog.DungeonCatalog{}, err
	}
	var shopSources []catalog.ScriptRecord
	out.HalloweenShop, shopSources, err = catalog.ReadLegacyHalloweenShop(a)
	if err != nil {
		return out, catalog.DungeonCatalog{}, err
	}
	for _, s := range shopSources {
		out.Assets[651] = append(out.Assets[651], assetRef{s.Path, s.SHA256, len(s.Cells)})
	}
	fire, err := catalog.ReadLegacyHalloweenWisp(a)
	if err != nil {
		return out, catalog.DungeonCatalog{}, err
	}
	out.HalloweenWisp = catalog.LegacyHalloweenWispTemplate
	out.Assets[651] = append(out.Assets[651], assetRef{fire.Path, fire.SHA256, len(fire.Cells)})
	dungeons, err := catalog.ImportDungeons(a, dungeonIDs)
	if err != nil {
		return out, dungeons, err
	}
	dungeons.Expanded = map[uint32][]byte{}
	for _, id := range dungeonIDs {
		d := dungeons.Dungeons[id]
		for _, maze := range d.Mazes {
			if err := dungeon.CheckEntryRoute(dungeons, d, maze); err != nil {
				return out, dungeons, fmt.Errorf("legacy dungeon %d maze %d: %w", id, maze.Index, err)
			}
			dungeons.Expanded[id] = append(dungeons.Expanded[id], maze.Index)
		}
	}
	templates := map[uint32]string{}
	byIndex := map[string]map[uint32]string{}
	for _, index := range []string{"list/stackable.lst", "list/equipment.lst"} {
		s, err := catalog.ReadScript(a, index)
		if err != nil {
			return out, dungeons, err
		}
		rows, err := catalog.ParseIndex(s.Cells)
		if err != nil {
			return out, dungeons, err
		}
		byIndex[index] = map[uint32]string{}
		for _, r := range rows {
			templates[r.ID] = r.Path
			byIndex[index][r.ID] = r.Path
		}
	}
	wanted := map[uint16]map[uint32]bool{612: {10323957: true, 10323961: true, 10323962: true}, 651: {}}
	out.PassItems = map[uint16]map[uint32]catalog.LegacyPassItem{}
	for id, pass := range out.Passes {
		wanted[id] = map[uint32]bool{}
		for _, reward := range pass.Rewards {
			wanted[id][reward.Template] = true
		}
		for _, item := range pass.PassTemplates {
			if item != 0 {
				wanted[id][item] = true
			}
		}
		keys := make([]uint32, 0, len(wanted[id]))
		for item := range wanted[id] {
			keys = append(keys, item)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		out.PassItems[id] = make(map[uint32]catalog.LegacyPassItem, len(keys))
		for _, item := range keys {
			rec, err := catalog.ResolveScript(a, templates[item])
			if err != nil {
				return out, dungeons, fmt.Errorf("pass %d source item %d: %w", id, item, err)
			}
			parsed, err := catalog.ParseLegacyPassItem(item, rec)
			if err != nil {
				return out, dungeons, err
			}
			out.PassItems[id][item] = parsed
			out.Assets[id] = append(out.Assets[id], assetRef{rec.Path, rec.SHA256, len(rec.Cells)})
		}
	}
	for _, drop := range out.Halloween {
		wanted[651][drop.Template] = true
	}
	for _, item := range out.HalloweenShop.Items {
		wanted[651][item.Template] = true
	}
	wanted[651][10338108] = true
	wanted[618] = map[uint32]bool{}
	out.LotusRewards = map[uint32]catalog.ScriptRecord{}
	for _, reward := range out.Lotus.NormalRewards {
		wanted[618][reward.Template] = true
		if _, ok := out.LotusRewards[reward.Template]; ok {
			continue
		}
		source, err := catalog.ResolveScript(a, templates[reward.Template])
		if err != nil {
			return out, dungeons, err
		}
		if _, err = catalog.ParseLegacyLotusRewardItem(reward.Template, source); err != nil {
			return out, dungeons, err
		}
		out.LotusRewards[reward.Template] = source
		out.Assets[618] = append(out.Assets[618], assetRef{source.Path, source.SHA256, len(source.Cells)})
	}
	if err = catalog.ValidateLegacyLotusFinalBox(out.LotusRewards[10325974]); err != nil {
		return out, dungeons, err
	}
	out.PixelPotion, err = catalog.ResolveScript(a, templates[catalog.PixelFatiguePotionTemplate])
	if err != nil {
		return out, dungeons, err
	}
	if _, _, err = catalog.ParsePixelFatiguePotion(out.PixelPotion); err != nil {
		return out, dungeons, err
	}
	out.Assets[617] = append(out.Assets[617], assetRef{out.PixelPotion.Path, out.PixelPotion.SHA256, len(out.PixelPotion.Cells)})
	wanted[617] = map[uint32]bool{catalog.PixelFatiguePotionTemplate: true}
	wanted[513] = map[uint32]bool{out.Spacetime.Tickets[0]: true, out.Spacetime.Tickets[1]: true, out.SpacetimeFinal.Reward: true,
		out.SpacetimePrize.Contents: true}
	out.SpacetimeDrops = catalog.SpacetimeDropItems{Equipment: map[uint32]catalog.ScriptRecord{}, Stackable: map[uint32]catalog.ScriptRecord{}}
	for _, pool := range out.Spacetime.DropPools {
		for _, item := range pool.Items {
			wanted[513][item] = true
			if _, known := out.SpacetimeDrops.Equipment[item]; known {
				continue
			}
			rec, err := catalog.ResolveScript(a, byIndex["list/equipment.lst"][item])
			if err != nil || !strings.HasPrefix(rec.Path, "equipment/") || !strings.HasSuffix(rec.Path, ".equ") {
				return out, dungeons, fmt.Errorf("Spacetime gear %d has no exact EQU: %v", item, err)
			}
			out.SpacetimeDrops.Equipment[item] = rec
			out.Assets[513] = append(out.Assets[513], assetRef{rec.Path, rec.SHA256, len(rec.Cells)})
		}
		for _, item := range pool.Extras {
			wanted[513][item.Template] = true
			if _, known := out.SpacetimeDrops.Stackable[item.Template]; known {
				continue
			}
			rec, err := catalog.ResolveScript(a, byIndex["list/stackable.lst"][item.Template])
			if err != nil {
				return out, dungeons, fmt.Errorf("Spacetime material %d has no exact STK: %w", item.Template, err)
			}
			if _, err = catalog.ParseSpacetimeDropStackable(item.Template, rec); err != nil {
				return out, dungeons, err
			}
			out.SpacetimeDrops.Stackable[item.Template] = rec
			out.Assets[513] = append(out.Assets[513], assetRef{rec.Path, rec.SHA256, len(rec.Cells)})
		}
	}
	for id, group := range wanted {
		missing := []uint32{}
		for template := range group {
			path := templates[template]
			if path == "" {
				missing = append(missing, template)
			} else if _, err := catalog.ResolveScript(a, path); err != nil {
				missing = append(missing, template)
			}
		}
		sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
		out.Unresolved[id] = missing
	}
	return out, dungeons, nil
}

func main() {
	pvfPath := flag.String("source", "", "read-only US100 baseline inner PVF")
	sha := flag.String("require-source", "", "required baseline checksum from current server catalog")
	out := flag.String("out", "", "new output directory; never points at a live catalog")
	flag.Parse()
	if *pvfPath == "" || len(*sha) != 64 || *out == "" {
		log.Fatal("require -source, -require-source and -out")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *pvfPath, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	if !strings.EqualFold(*sha, a.Snapshot().Checksum) {
		log.Fatalf("source mismatch: %s != %s", a.Snapshot().Checksum, *sha)
	}
	report, dungeons, err := build(a)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.Mkdir(*out, 0700); err != nil {
		log.Fatal(err)
	}
	if err := put(filepath.Join(*out, "dungeon-overlay.json"), dungeons); err != nil {
		log.Fatal(err)
	}
	if err := put(filepath.Join(*out, "source-rules.json"), report); err != nil {
		log.Fatal(err)
	}
	log.Printf("source activity bundle only: %d event script sets, %d route-checked dungeons, %d maps", len(report.Assets), len(dungeons.Dungeons), len(dungeons.Maps))
}
