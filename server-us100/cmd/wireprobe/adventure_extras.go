package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"sort"
	"time"
)

// mergeRawStateFields overlays specific top-level JSON fields onto a raw
// character state object without re-encoding unrelated fields.
func mergeRawStateFields(raw json.RawMessage, patch map[string]any) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	for k, v := range patch {
		enc, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		obj[k] = enc
	}
	return json.Marshal(obj)
}

// extractLegacySpace2A pulls legacy per-character Space 0x2a Arad Adventure /
// event currencies out of Bag.Space2A so they can be migrated atomically into
// the account-shared us224_account_space2a table.
func extractLegacySpace2A(role storage.Character) (json.RawMessage, map[uint32]uint32, error) {
	bag, err := inventory.ReadBag(role.State)
	if err != nil || len(bag.Space2A) == 0 {
		return role.State, nil, err
	}
	deltas := make(map[uint32]uint32)
	for _, tpl := range inventory.AradAdventureSpace2ATemplates {
		if n := bag.Space2A[tpl]; n > 0 {
			deltas[tpl] = n
			delete(bag.Space2A, tpl)
		}
	}
	if len(deltas) == 0 {
		return role.State, nil, nil
	}
	nextState, err := inventory.SaveBag(role.State, bag)
	if err != nil {
		return nil, nil, err
	}
	return nextState, deltas, nil
}

// adventureClubStatBonus returns the PVF-verified STR/INT/VIT/SPR bonus from
// etc/adventurersystem/adventurersystem2018.etc [attribute list].
func adventureClubStatBonus(clubLevel uint32) uint16 {
	switch {
	case clubLevel >= 40:
		return 290
	case clubLevel >= 35:
		return 280
	case clubLevel >= 30:
		return 270
	case clubLevel >= 25:
		return 260
	case clubLevel >= 20:
		return 250
	case clubLevel >= 18:
		return 240
	case clubLevel >= 16:
		return 230
	case clubLevel >= 12:
		return 220
	case clubLevel >= 11:
		return 210
	case clubLevel >= 10:
		return 200
	case clubLevel >= 9:
		return 190
	case clubLevel >= 8:
		return 180
	case clubLevel >= 7:
		return 170
	case clubLevel >= 6:
		return 160
	case clubLevel >= 5:
		return 150
	case clubLevel >= 4:
		return 140
	case clubLevel >= 3:
		return 125
	case clubLevel >= 2:
		return 110
	case clubLevel >= 1:
		return 100
	default:
		return 0
	}
}

// adventureClubClearExpBonusPct returns the PVF dungeon clear EXP bonus rate.
func adventureClubClearExpBonusPct(clubLevel uint32) float64 {
	if clubLevel >= 41 {
		return 0.15
	}
	if clubLevel >= 2 {
		return 0.10
	}
	return 0
}

// townAIClubLevel unifies the synthetic Explorer Club level used by both
// CMD 1395 and CMD 375 when inspecting Town AI players.
func townAIClubLevel(level byte) uint32 {
	lv := uint32(level)/3 + 5
	if lv < 1 {
		lv = 1
	}
	if lv > 40 {
		lv = 40
	}
	return lv
}

func (w *worldSession) accountClubName(account int64, fallbackCharName string) string {
	if w != nil && w.characters != nil && w.characters.Store != nil && account > 0 {
		var st persistedAdventureClub
		if ok, err := w.characters.Store.Database().Get(adventureClubTable, adventureClubKey(account), &st); err == nil && ok {
			if len(st.ClubNameRaw) > 0 {
				return string(st.ClubNameRaw)
			}
			if st.ClubName != "" {
				return st.ClubName
			}
		}
	}
	return protocol.SanitizeWireASCII(fallbackCharName+"Club", 16)
}

func isValidClubName(name string) bool {
	if len(name) == 0 || len(name) > 16 {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return false
		}
	}
	return true
}

func isClubNameTakenByOtherAccount(store *storage.Store, myAccount int64, name string) (bool, error) {
	if store == nil || name == "" {
		return false, nil
	}
	myKey := adventureClubKey(myAccount)
	taken := false
	store.Database().Each(adventureClubTable, func(k string, raw json.RawMessage) bool {
		if k == myKey {
			return true
		}
		var other struct {
			ClubName    string `json:"club_name"`
			ClubNameRaw []byte `json:"club_name_raw"`
		}
		if json.Unmarshal(raw, &other) != nil {
			return true
		}
		otherName := other.ClubName
		if len(other.ClubNameRaw) > 0 {
			otherName = string(other.ClubNameRaw)
		}
		if otherName == name {
			taken = true
			return false
		}
		return true
	})
	return taken, nil
}

// buildDefaultWeeklyMarkers aligns Markers[0..4] with the 5 pinned weekly
// dungeon columns and fills Markers[5..19] with remaining distinct IDs (0..29).
func buildDefaultWeeklyMarkers(cols [5]byte) [protocol.AdventureMarkerMaxSlots][3]byte {
	var markers [protocol.AdventureMarkerMaxSlots][3]byte
	used := make(map[byte]bool, protocol.AdventureMarkerMaxSlots)
	idx := 0
	for i := 0; i < 5 && idx < protocol.AdventureMarkerMaxSlots; i++ {
		c := cols[i]
		if c == 0 && i > 0 {
			continue
		}
		if used[c] {
			continue
		}
		markers[idx] = [3]byte{c, 0, 0}
		used[c] = true
		idx++
	}
	for c := byte(0); c < 30 && idx < protocol.AdventureMarkerMaxSlots; c++ {
		if used[c] {
			continue
		}
		markers[idx] = [3]byte{c, 0, 0}
		used[c] = true
		idx++
	}
	return markers
}

// raidMasteryIndexFor maps known raid dungeon IDs to ContentMastery[2..5]:
// 2 = Fiend War, 3 = Prey-Isys, 4 = Sirocco, 5 = Ozma.
func raidMasteryIndexFor(dungeonID uint32) (int, bool) {
	switch dungeonID {
	case 4001, 4002, 4003, 4004, 4005: // Fiend War
		return 2, true
	case 4101, 4102, 4103, 4104, 4105: // Prey-Isys
		return 3, true
	case 4201, 4202, 4203, 4204, 4205, 4210: // Sirocco
		return 4, true
	case 4301, 4302, 4303, 4304, 4305: // Ozma
		return 5, true
	default:
		return 0, false
	}
}

// weeklyDungeonColumnFor maps a cleared dungeon ID to its Tab 7 column index
// matching PVF [weekly dungeon info config align] / defaultWeeklyDungeonCols.
func weeklyDungeonColumnFor(dungeonID uint32) (byte, bool) {
	switch {
	case dungeonID >= 4301 && dungeonID <= 4305: // Ozma
		return 26, true
	case dungeonID >= 4201 && dungeonID <= 4210: // Sirocco
		return 24, true
	case dungeonID >= 4101 && dungeonID <= 4105: // Prey-Isys
		return 22, true
	case dungeonID >= 4001 && dungeonID <= 4005: // Fiend War
		return 19, true
	case dungeonID >= 30001 && dungeonID <= 30007: // Oculus
		return 14, true
	case dungeonID >= 30008 && dungeonID <= 30014: // Exile Mountains
		return 10, true
	default:
		return 0, false
	}
}

// applyCharOrderToChars reorders roster slices according to saved CMD 782 CharOrder.
func applyCharOrderToChars(chars []storage.Character, order []string) []storage.Character {
	if len(order) == 0 || len(chars) <= 1 {
		return chars
	}
	pos := make(map[string]int, len(order))
	for i, name := range order {
		if _, exists := pos[name]; !exists {
			pos[name] = i
		}
	}
	out := append([]storage.Character(nil), chars...)
	sort.SliceStable(out, func(i, j int) bool {
		pi, oki := pos[out[i].Name]
		pj, okj := pos[out[j].Name]
		if oki && okj {
			return pi < pj
		}
		if oki != okj {
			return oki
		}
		return false
	})
	return out
}

// resolveSquadCharSlots recomputes 0-based SquadCharSlots from durable SquadCharIDs.
func resolveSquadCharSlots(st *persistedAdventureClub, roster []storage.Character) {
	if st == nil || len(st.SquadCharIDs) == 0 {
		return
	}
	idxByID := make(map[int64]byte, len(roster))
	for i, ch := range roster {
		if i <= 0xff {
			idxByID[ch.ID] = byte(i)
		}
	}
	slots := make([]protocol.SquadSlot, 0, len(st.SquadCharIDs))
	for i, cid := range st.SquadCharIDs {
		if cid == 0 {
			continue
		}
		if idx, ok := idxByID[cid]; ok {
			slots = append(slots, protocol.SquadSlot{SlotIdx: idx, SlotType: uint16(i + 1)})
		}
	}
	st.SquadCharSlots = slots
}

// cleanupAdventureOnCharacterDelete removes deleted character references from
// Squad, Arad presets/overrides, CharOrder, and empty-class collection tombstones.
func cleanupAdventureOnCharacterDelete(ctx context.Context, store *storage.Store, account, deletedID int64, deletedName string, now time.Time) {
	if store == nil || account <= 0 {
		return
	}
	st, _, err := loadAdventureClub(ctx, store, account, now)
	if err != nil {
		return
	}
	dirty := false
	if len(st.SquadCharIDs) > 0 {
		for i, cid := range st.SquadCharIDs {
			if cid == deletedID {
				st.SquadCharIDs[i] = 0
				dirty = true
			}
		}
	}
	if chars, cerr := store.Characters(ctx, account); cerr == nil {
		if len(st.SquadCharIDs) > 0 {
			resolveSquadCharSlots(&st, chars)
			dirty = true
		}
		pruneAdventureCollectionTombstones(store, account, chars)
	}
	if len(st.AradCharOverrides) > 0 && deletedID > 0 {
		if _, ok := st.AradCharOverrides[uint32(deletedID)]; ok {
			delete(st.AradCharOverrides, uint32(deletedID))
			dirty = true
		}
	}
	if len(st.CharOrder) > 0 && deletedName != "" {
		kept := make([]string, 0, len(st.CharOrder))
		for _, n := range st.CharOrder {
			if n == deletedName {
				dirty = true
				continue
			}
			kept = append(kept, n)
		}
		st.CharOrder = kept
	}
	if dirty {
		_ = saveAdventureClub(store, account, st)
	}
}

// isSquadModeDungeon reports whether dungeonID belongs to Squad-capable content.
func isSquadModeDungeon(dungeonID uint32) bool {
	return (dungeonID >= 30001 && dungeonID <= 30014) || (dungeonID >= 4201 && dungeonID <= 4210)
}

// loadSquadAITeammates loads up to 3 configured Squad alt characters with their
// real persisted level, job, advancement, awakening, fame, and worn gear.
func (w *worldSession) loadSquadAITeammates(ctx context.Context) []townAIPlayer {
	if w == nil || w.characters == nil || w.characters.Store == nil {
		return nil
	}
	st, _, err := loadAdventureClub(ctx, w.characters.Store, w.account, time.Now())
	if err != nil || (len(st.SquadCharIDs) == 0 && len(st.SquadCharSlots) == 0) {
		return nil
	}
	chars, err := w.characters.Store.Characters(ctx, w.account)
	if err != nil || len(chars) == 0 {
		return nil
	}
	byID := make(map[int64]storage.Character, len(chars))
	for _, ch := range chars {
		byID[ch.ID] = ch
	}
	var ids []int64
	if len(st.SquadCharIDs) > 0 {
		ids = st.SquadCharIDs
	} else {
		for _, s := range st.SquadCharSlots {
			if int(s.SlotIdx) < len(chars) {
				ids = append(ids, chars[s.SlotIdx].ID)
			}
		}
	}
	var out []townAIPlayer
	seen := map[int64]bool{w.role.ID: true}
	for i, cid := range ids {
		if cid == 0 || seen[cid] || len(out) >= 3 {
			continue
		}
		ch, ok := byID[cid]
		if !ok {
			continue
		}
		seen[cid] = true
		var cs character.State
		_ = json.Unmarshal(ch.State, &cs)
		lv := cs.Level
		if lv == 0 {
			lv = 1
		}
		var fame uint32
		if w.characters.Equipment != nil {
			fame = w.characters.Equipment.AdventurerFame(ch.State)
		}
		out = append(out, townAIPlayer{
			ActorID:     uint16(0xf900 + i),
			Name:        ch.Name,
			Profession:  ch.Profession,
			Advancement: cs.Advancement,
			Awakening:   cs.Awakening,
			Level:       lv,
			Fame:        fame,
			MoveSpeed:   1200,
			ActiveSpeed: 1200,
		})
	}
	return out
}

func aradPartyHasMember(parties [protocol.AradAdventurePartyBlobSize]byte) bool {
	for _, b := range parties {
		if b != 0 {
			return true
		}
	}
	return false
}

func aradPartyMemberIDs(parties [protocol.AradAdventurePartyBlobSize]byte) []uint32 {
	seen := map[uint32]bool{}
	var out []uint32
	for off := 0; off+8 <= len(parties); off += 8 {
		kind := binary.LittleEndian.Uint32(parties[off : off+4])
		id := binary.LittleEndian.Uint32(parties[off+4 : off+8])
		if kind == 0 || id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func computeAradPartyPower(st persistedAdventureClub, chars []storage.Character, eq *inventory.EquipmentCatalog, parties [protocol.AradAdventurePartyBlobSize]byte, traits [5]uint32) uint32 {
	charPower := make(map[uint32]uint32, len(chars))
	for _, ch := range chars {
		var cs character.State
		_ = json.Unmarshal(ch.State, &cs)
		p := uint32(cs.Level) * 150
		if eq != nil {
			if fame := eq.AdventurerFame(ch.State); fame > p {
				p = fame
			}
		}
		if ov, ok := st.AradCharOverrides[uint32(ch.ID)]; ok {
			p += ov.BonusPower
		}
		charPower[uint32(ch.ID)] = p
	}
	mercPower := make(map[uint32]uint32, len(st.AradMercs))
	for _, m := range st.AradMercs {
		p := m.Power
		if p == 0 {
			p = aradMercGradeAntievil[min(m.Grade, uint32(len(aradMercGradeAntievil)-1))]
		}
		mercPower[m.UID] = p
	}
	var total uint32
	for off := 0; off+8 <= len(parties); off += 8 {
		kind := binary.LittleEndian.Uint32(parties[off : off+4])
		id := binary.LittleEndian.Uint32(parties[off+4 : off+8])
		if kind == 1 && id != 0 {
			if p, ok := charPower[id]; ok {
				total += p
			} else {
				total += 1500
			}
		} else if kind == 2 && id != 0 {
			if p, ok := mercPower[id]; ok {
				total += p
			} else {
				total += 1200
			}
		}
	}
	abilityBonus := (st.AradAbilityLevels[0] + st.AradAbilityLevels[1] + st.AradAbilityLevels[2] + st.AradAbilityLevels[3]) * 250
	traitCount := uint32(0)
	for _, t := range traits {
		if t != 0 {
			traitCount++
		}
	}
	if total == 0 {
		total = 3000
	}
	return total + abilityBonus + traitCount*100
}

func grantAradPartyExp(st *persistedAdventureClub, chars []storage.Character, parties [protocol.AradAdventurePartyBlobSize]byte, expGain uint32) {
	if st == nil || expGain == 0 {
		return
	}
	charLevelByID := make(map[uint32]uint32, len(chars))
	for _, ch := range chars {
		var cs character.State
		_ = json.Unmarshal(ch.State, &cs)
		charLevelByID[uint32(ch.ID)] = aradClampLevel(uint32(cs.Level))
	}
	for off := 0; off+8 <= len(parties); off += 8 {
		kind := binary.LittleEndian.Uint32(parties[off : off+4])
		id := binary.LittleEndian.Uint32(parties[off+4 : off+8])
		if kind == 1 && id != 0 {
			if st.AradCharOverrides == nil {
				st.AradCharOverrides = map[uint32]persistedAradCharOverride{}
			}
			baseLv := charLevelByID[id]
			if baseLv == 0 {
				baseLv = 1
			}
			ov := st.AradCharOverrides[id]
			if ov.Level < baseLv {
				ov.Level = baseLv
			}
			ov.Level, ov.Exp = aradNormalizeLevelExp(aradAdvGradeAdventure, ov.Level, ov.Exp)
			ov.Level, ov.Exp = aradNormalizeLevelExp(aradAdvGradeAdventure, ov.Level, ov.Exp+expGain)
			st.AradCharOverrides[id] = ov
		} else if kind == 2 && id != 0 {
			for i := range st.AradMercs {
				if st.AradMercs[i].UID == id {
					grade := min(st.AradMercs[i].Grade, uint32(len(aradMercGradeAntievil)-1))
					prevLv := st.AradMercs[i].Level
					newLv, newExp := aradNormalizeLevelExp(grade, prevLv, st.AradMercs[i].Exp+expGain)
					st.AradMercs[i].Level = newLv
					st.AradMercs[i].Exp = newExp
					if newLv > prevLv {
						st.AradMercs[i].Power += (newLv - prevLv) * aradAdvLevelAntievil
					}
					break
				}
			}
		}
	}
}

func (w *worldSession) adventureSyncOverviewAndAchievements(ctx context.Context, now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil
	}
	st, collection, err := loadAdventureClub(ctx, w.characters.Store, w.account, now)
	if err != nil {
		return nil
	}
	overview := buildAdventureOverviewPayload(w.characters.Store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
	return []outboundPacket{
		{
			Name:    "adventure_achievements_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureAchievements,
			Payload: protocol.EncodeAdventureAchievements(w.explorerAchievementSnapshot(ctx, st.MainChallengeID)),
		},
		{
			Name:    "adventure_overview_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
	}
}

func (w *worldSession) grantAdventureClubExp(ctx context.Context, expGain uint64, now time.Time) []outboundPacket {
	if expGain == 0 {
		return nil
	}
	return w.grantAdventureClubRawExp(ctx, uint64(float64(expGain)*adventureExpRate), now)
}

func (w *worldSession) grantAdventureClubRawExp(ctx context.Context, clubGain uint64, now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 || clubGain == 0 {
		return nil
	}
	st, collection, err := loadAdventureClub(ctx, w.characters.Store, w.account, now)
	if err != nil {
		return nil
	}
	prevLv := st.ClubLevel
	st.ClubLevel, st.ClubExp = addAdventureClubExp(st.ClubLevel, st.ClubExp, clubGain)
	if err := saveAdventureClub(w.characters.Store, w.account, st); err != nil {
		return nil
	}
	overview := buildAdventureOverviewPayload(w.characters.Store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
	out := []outboundPacket{
		{
			Name: "adventure_level_exp_updated",
			Kind: 0,
			ID:   protocol.NotiAdventureLevelExp,
			Payload: protocol.AdventureLevelExpUpdate(
				w.role.WireID, st.ClubLevel, st.ClubExp, adventureNextLevelExp(st.ClubLevel),
				st.GrowthCapsuleExp, st.GrowthCapsuleClaimed, [4]byte{},
			),
		},
		{
			Name:    "adventure_achievements_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureAchievements,
			Payload: protocol.EncodeAdventureAchievements(w.explorerAchievementSnapshot(ctx, st.MainChallengeID)),
		},
		{
			Name:    "adventure_overview_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
	}
	if st.ClubLevel > prevLv {
		out = append(out, statusRecalcPacket("adventure_levelup_status_recalculated"))
	}
	return out
}

func (w *worldSession) onAdventurePvPWin(ctx context.Context, now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil
	}
	st, collection, err := loadAdventureClub(ctx, w.characters.Store, w.account, now)
	if err != nil {
		return nil
	}
	st.ContentMastery[1]++
	if err := saveAdventureClub(w.characters.Store, w.account, st); err != nil {
		return nil
	}
	overview := buildAdventureOverviewPayload(w.characters.Store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
	return []outboundPacket{
		{
			Name:    "adventure_overview_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
	}
}
