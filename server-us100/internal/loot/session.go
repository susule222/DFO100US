package loot

import (
	"crypto/rand"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"encoding/binary"
	"fmt"
	"sync"
)

type Drop struct {
	Run    string
	Map    uint32
	Owner  uint16
	Object uint32
	Slot   uint16
	Award  Award
}
type Session struct {
	Abyss              *AbyssRule
	GlobalDrop         *GlobalDropPolicy
	HellParty          *events.HellPartyPolicy
	WishEpics          []uint32 // character's Epic Wish templates (rarity 4 bias)
	DropMultiplier     float64
	GoldMultiplier     float64
	UnstableRiftActive bool
	hellRoomDropped    bool
	fixedBoss          *fixedBossAwards
	fixedBossPaid      bool
	terminalDrop       bool
	terminalReport     uint16
	terminalResult     Award
	terminalRows       []protocol.SceneDrop
	mu                 sync.Mutex
	Catalog            catalog.LootCatalog
	Tables             Tables
	Rules              Rules
	Equipment          *inventory.EquipmentCatalog
	Run                string
	Account, Character int64
	Actor              uint16
	next               uint32
	seeds              map[uint32]uint32
	deaths             map[uint16][]protocol.SceneDrop
	Objects            map[uint32]Drop
	Skipped            map[uint16][]string
	extraStackables    map[uint32]catalog.LootItem
	picked             map[uint32]bool
}

// PlaceScriptedTerminalDrop publishes a single pre-recorded reward through
// the ordinary owned scene object path. No monster/global roll is performed.
func (s *Session) PlaceScriptedTerminalDrop(d *dungeon.Session, report uint16, a Award) ([]protocol.SceneDrop, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d == nil || d.RunID != s.Run || !d.Loaded || !d.Completed() || !d.Room.Boss || report == 0 || !d.Dead[report] || s.fixedBoss != nil ||
		(a.Template == 0) != (a.Amount == 0) {
		return nil, fmt.Errorf("invalid scripted terminal drop")
	}
	if s.terminalDrop {
		if a != s.terminalResult {
			return nil, fmt.Errorf("scripted terminal drop changed after issuance")
		}
		if report != s.terminalReport {
			return nil, nil
		}
		return append([]protocol.SceneDrop(nil), s.terminalRows...), nil
	}
	if a.Template != 0 {
		if d.NextEntity == 0 || d.NextEntity >= 65534 || s.next == 0 || s.next >= 65534 {
			return nil, fmt.Errorf("terminal drop identity exhausted")
		}
		slot := uint16(s.next)
		item := protocol.OrdinaryItem(slot, a.Template, a.Amount)
		if !s.stackable(a.Template) {
			if s.Equipment == nil || a.Amount != 1 {
				return nil, fmt.Errorf("invalid terminal equipment")
			}
			durability, err := s.Equipment.Reward(a.Template)
			if err != nil {
				return nil, err
			}
			item = inventory.EquipmentRow(inventory.BagEquipment{Slot: slot, Template: a.Template, Durability: durability})
		}
		object := uint32(d.NextEntity)
		d.NextEntity++
		s.next++
		s.Objects[object] = Drop{s.Run, d.Room.Map, s.Actor, object, slot, a}
		s.terminalRows = []protocol.SceneDrop{{Object: object, Item: item, Sentinel: 65535, Owner: s.Actor}}
	}
	s.terminalDrop, s.terminalReport, s.terminalResult = true, report, a
	return append([]protocol.SceneDrop(nil), s.terminalRows...), nil
}

// WishEpicReplaceChance is the percentage chance for a non-wished rarity-4
// (epic) equipment drop to be replaced by one of the character's wished epics.
const WishEpicReplaceChance = 25

func (s *Session) applyWishBias(result *Outcome) {
	if s.Equipment == nil || len(s.WishEpics) == 0 {
		return
	}
	var cands []uint32
	inCands := make(map[uint32]bool, len(s.WishEpics))
	for _, id := range s.WishEpics {
		if id == 0 || inCands[id] {
			continue
		}
		_, rar, ok := s.Equipment.Meta(id)
		if !ok || rar != 4 {
			continue
		}
		if _, err := s.Equipment.Reward(id); err != nil {
			continue
		}
		inCands[id] = true
		cands = append(cands, id)
	}
	if len(cands) == 0 {
		return
	}
	rng := RNG{Seed: result.NextSeed}
	for i, a := range result.Awards {
		if s.stackable(a.Template) {
			continue
		}
		_, rar, ok := s.Equipment.Meta(a.Template)
		if !ok || rar != 4 || inCands[a.Template] {
			continue
		}
		if rng.Next(100) < WishEpicReplaceChance {
			result.Awards[i].Template = cands[rng.Next(uint32(len(cands)))]
		}
	}
	result.NextSeed = rng.Seed
}

func (s *Session) usesSceneRewardCatalog() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fixedBoss != nil || s.terminalDrop
}

func NewSession(c catalog.LootCatalog, t Tables, r Rules, equipment *inventory.EquipmentCatalog, run string, account, character int64, actor uint16) *Session {
	return &Session{
		Catalog:         c,
		Tables:          t,
		Rules:           r,
		Equipment:       equipment,
		Run:             run,
		Account:         account,
		Character:       character,
		Actor:           actor,
		next:            1,
		seeds:           map[uint32]uint32{},
		deaths:          map[uint16][]protocol.SceneDrop{},
		Objects:         map[uint32]Drop{},
		Skipped:         map[uint16][]string{},
		extraStackables: map[uint32]catalog.LootItem{},
		picked:          map[uint32]bool{},
	}
}

func (s *Session) registerQuestStackableLocked(id uint32) {
	if id == 0 || s.Catalog.Items[id].Kind == "stackable" {
		return
	}
	if s.extraStackables == nil {
		s.extraStackables = map[uint32]catalog.LootItem{}
	}
	if _, ok := s.extraStackables[id]; !ok {
		s.extraStackables[id] = catalog.LootItem{
			ID:            id,
			Kind:          "stackable",
			StackableType: "[quest]",
			StackLimit:    1000,
		}
	}
}

// RegisterQuestStackable ensures template id can drop and be picked up as a
// [quest] stackable item even when absent from monster drop tables.
func (s *Session) RegisterQuestStackable(id uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.registerQuestStackableLocked(id)
}

// MarkPicked records that scene object has been picked up so it is excluded
// from PendingItemCounts for subsequent quest drop cap checks.
func (s *Session) MarkPicked(object uint32) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.picked == nil {
		s.picked = map[uint32]bool{}
	}
	s.picked[object] = true
}

// PendingItemCounts returns the total unpicked ground drop quantities per
// template currently sitting in mapID of this session.
func (s *Session) PendingItemCounts(mapID uint32) map[uint32]uint32 {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out map[uint32]uint32
	for obj, drop := range s.Objects {
		if drop.Map != mapID || s.picked[obj] || drop.Award.Template == 0 || drop.Award.Amount == 0 {
			continue
		}
		if out == nil {
			out = map[uint32]uint32{}
		}
		out[drop.Award.Template] += drop.Award.Amount
	}
	return out
}

// PickupCatalog returns the catalog to resolve stackable pickup slots against,
// merging any session-registered [quest] drop templates into base.
func (s *Session) PickupCatalog(base catalog.LootCatalog) catalog.LootCatalog {
	if s == nil {
		return base
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cat := base
	if s.fixedBoss != nil || s.terminalDrop {
		cat = s.Catalog
	}
	if len(s.extraStackables) == 0 {
		return cat
	}
	merged := make(map[uint32]catalog.LootItem, len(cat.Items)+len(s.extraStackables))
	for k, v := range cat.Items {
		merged[k] = v
	}
	for k, v := range s.extraStackables {
		if merged[k].Kind != "stackable" {
			merged[k] = v
		}
	}
	cat.Items = merged
	return cat
}

type fixedBossAwards struct {
	dungeon, monster uint32
	rows             []Award
}

// ConfigureFixedBossAwards restricts the owned run to source-validated event
// rewards. Configure once before any death; all pickup IDs and receipts still
// use the ordinary run/room/character ownership path.
func (s *Session) ConfigureFixedBossAwards(dungeon, monster uint32, rows []Award) error {
	if s == nil || dungeon == 0 || monster == 0 || len(rows) == 0 || len(rows) > 8 {
		return fmt.Errorf("invalid fixed boss drop table")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fixedBoss != nil || len(s.deaths) != 0 {
		return fmt.Errorf("cannot reconfigure boss drops")
	}
	for _, a := range rows {
		if a.Template == 0 || a.Amount == 0 || !s.stackable(a.Template) {
			return fmt.Errorf("invalid fixed boss drop")
		}
	}
	s.fixedBoss = &fixedBossAwards{dungeon: dungeon, monster: monster, rows: append([]Award(nil), rows...)}
	return nil
}

func (s *Session) Death(d *dungeon.Session, entity uint16) ([]protocol.SceneDrop, error) {
	return s.DeathWithExtra(d, entity, nil)
}

func (s *Session) DeathWithExtra(d *dungeon.Session, entity uint16, extra []Award) ([]protocol.SceneDrop, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d == nil || d.RunID != s.Run || !d.Loaded || !d.Dead[entity] {
		return nil, fmt.Errorf("drop without owned confirmed death")
	}
	var monster *protocol.DungeonMonster
	for _, m := range d.Monsters {
		if m.Entity == entity {
			v := m
			monster = &v
			break
		}
	}
	if monster == nil {
		return nil, fmt.Errorf("drop target outside current room")
	}
	if p, ok := s.deaths[entity]; ok {
		return append([]protocol.SceneDrop(nil), p...), nil
	}
	if monster.NonCombat {
		s.deaths[entity] = nil
		return nil, nil
	}
	var result Outcome
	if s.fixedBoss != nil {
		fixed := s.fixedBoss
		if fixed.dungeon != d.Definition.ID {
			return nil, fmt.Errorf("fixed boss drops outside their source dungeon")
		}
		if !s.fixedBossPaid && d.Room.Boss && protocol.IsBossRank(monster.Rank) && monster.Template == fixed.monster && !d.Unowned[entity] {
			result.Awards = fixed.rows
		}
	} else {
		seed, ok := s.seeds[d.Room.Map]
		if !ok {
			if e := binary.Read(rand.Reader, binary.LittleEndian, &seed); e != nil {
				return nil, e
			}
		}
		diff := d.Difficulty
		if int(diff) >= len(s.Rules.DifficultyBonus) {
			diff = byte(len(s.Rules.DifficultyBonus) - 1)
		}
		rollLevel := monster.Level
		if (s.GlobalDrop != nil || (s.HellParty != nil && s.HellParty.Enabled)) && s.Catalog.MaximumGrade > 3 && uint32(rollLevel)+3 > s.Catalog.MaximumGrade {
			rollLevel = byte(s.Catalog.MaximumGrade - 3)
		}
		dropMult := s.DropMultiplier
		if dropMult <= 0 {
			dropMult = 1.0
		}
		goldMult := s.GoldMultiplier
		if goldMult <= 0 {
			goldMult = 1.0
		}
		rolled, e := RollWithMultipliers(s.Catalog, s.Tables, s.Rules, s.Equipment.DropPool(), seed, rollLevel, monster.Rank, diff, dropMult, goldMult)
		if e != nil {
			return nil, e
		}
		result = rolled
		s.GlobalDrop.apply(d, monster, s.Equipment, s.Catalog, &result)
		s.applyHellPartyDrop(d, monster, &result)
		s.Abyss.bonus(d.Room.Map, &result)
		s.applyWishBias(&result)
	}
	for _, a := range extra {
		if a.Template == 0 || a.Amount == 0 {
			continue
		}
		s.registerQuestStackableLocked(a.Template)
		result.Awards = append(result.Awards, a)
	}
	if d.NextEntity == 0 || uint64(d.NextEntity)+uint64(len(result.Awards)) >= 65535 || uint64(s.next)+uint64(len(result.Awards)) >= 65535 {
		return nil, fmt.Errorf("drop identity exhausted")
	}
	var rows []protocol.SceneDrop
	for _, a := range result.Awards {
		// Scene drops and monsters share the native object namespace. Consume
		// the run's allocator so a later room cannot reuse a drop identity.
		object := uint32(d.NextEntity)
		d.NextEntity++
		slot := uint16(s.next)
		s.next++
		drop := Drop{s.Run, d.Room.Map, s.Actor, object, slot, a}
		s.Objects[object] = drop
		// Gear carries its source durability in the scene row, exactly as it
		// does in a bag row; a stackable carries its amount instead.
		item := protocol.OrdinaryItem(slot, a.Template, a.Amount)
		if s.Equipment != nil && !s.stackable(a.Template) {
			durability, err := s.Equipment.Reward(a.Template)
			if err != nil {
				return nil, err
			}
			item = inventory.EquipmentRow(inventory.BagEquipment{Slot: slot, Template: a.Template, Durability: durability})
		}
		rows = append(rows, protocol.SceneDrop{Object: object, Item: item, Sentinel: 65535, Owner: s.Actor})
	}
	s.seeds[d.Room.Map] = result.NextSeed
	s.deaths[entity] = rows
	s.Skipped[entity] = result.SkippedKinds
	if s.fixedBoss != nil && len(rows) != 0 {
		s.fixedBossPaid = true
	}
	return append([]protocol.SceneDrop(nil), rows...), nil
}

// stackable reports whether this identity belongs to the ordinary stackable
// pool or session-registered quest drops. The two source lists have independent
// identity spaces, so a stackable always wins and gear is only assumed for
// identities it does not claim.
func (s *Session) stackable(id uint32) bool {
	return id == 0 || s.Catalog.Items[id].Kind == "stackable" || s.extraStackables[id].Kind == "stackable"
}

// applyHellPartyDrop bursts Hell Party epic/mythic drops when the last combat
// monster in the Hell Party / Temporal Rift room is defeated.
func (s *Session) applyHellPartyDrop(d *dungeon.Session, monster *protocol.DungeonMonster, result *Outcome) {
	eventEnabled := s.HellParty != nil && s.HellParty.Enabled
	if s.hellRoomDropped || (!d.HellMode && !eventEnabled) || !d.IsHellRoom() || s.Equipment == nil || monster == nil || monster.NonCombat {
		return
	}
	for _, m := range d.Monsters {
		if !m.NonCombat && !d.Dead[m.Entity] {
			return
		}
	}
	s.hellRoomDropped = true
	count := 2
	epicWeight := 85
	mythicWeight := 15
	if s.HellParty != nil {
		if s.HellParty.DropCount >= 1 {
			count = s.HellParty.DropCount
		}
		if s.HellParty.EpicWeight > 0 || s.HellParty.MythicWeight > 0 {
			epicWeight = s.HellParty.EpicWeight
			mythicWeight = s.HellParty.MythicWeight
		}
	}
	if s.UnstableRiftActive {
		count++
	}
	if count > 6 {
		count = 6
	}
	pool := s.Equipment.RewardPool()
	if len(pool) == 0 {
		return
	}
	rng := RNG{Seed: result.NextSeed}
	helper := &GlobalDropPolicy{
		Lv100Abyss: Lv100AbyssPolicy{
			Enabled:      true,
			EpicWeight:   epicWeight,
			MythicWeight: mythicWeight,
			PoolMode:     "lv100_all",
		},
	}
	for i := 0; i < count; i++ {
		if id := helper.pickLv100AbyssItem(&rng, pool, s.Catalog); id != 0 {
			result.Awards = append(result.Awards, Award{id, 1})
		}
	}
	result.NextSeed = rng.Seed
}

func (s *Session) Owned(d *dungeon.Session, account, character int64, actor uint16, object uint32) (Drop, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.Objects[object]
	if !ok || d == nil || !d.Loaded || d.RunID != s.Run || v.Map != d.Room.Map || account != s.Account || character != s.Character || actor != s.Actor || actor != v.Owner {
		return Drop{}, fmt.Errorf("pickup object is not owned in current room")
	}
	return v, nil
}
