package character

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	SlotExpansionSubEquip   byte = 0x01 // bit 0: [slot expansion] 0 (Q649)
	SlotExpansionMagicStone byte = 0x02 // bit 1: [slot expansion] 1 (Q650)
	SlotExpansionEarring    byte = 0x10 // bit 4: [slot expansion] 2 (Q2636)
)

// SlotExpansionBitForReward maps a PVF [slot expansion] integer reward index to
// the client's [userInfo+0x1d8] bitmask.
func SlotExpansionBitForReward(slotIndex int32) byte {
	switch slotIndex {
	case 0:
		return SlotExpansionSubEquip
	case 1:
		return SlotExpansionMagicStone
	case 2:
		return SlotExpansionEarring
	default:
		return 0
	}
}

type Rules struct {
	MaxCharacters int  `json:"max_characters"`
	InitialLevel  byte `json:"initial_level"`
}
type State struct {
	Level                  byte               `json:"level"`
	Experience             uint64             `json:"experience,omitempty"`
	HonorLevel             uint32             `json:"honor_level,omitempty"`
	HonorExp               uint64             `json:"honor_exp,omitempty"`
	SkillPoints            [2]uint16          `json:"skill_points,omitempty"`
	TechniquePoints        [2]uint16          `json:"technique_points,omitempty"`
	CurrencySlot2          uint32             `json:"currency_slot2,omitempty"`
	Advancement            byte               `json:"advancement"`
	Awakening              byte               `json:"awakening,omitempty"`
	ExpertJob              byte               `json:"expert_job,omitempty"`
	ExpertJobExp           uint32             `json:"expert_job_exp,omitempty"`
	ExpertJobGiveupCount   byte               `json:"expert_job_giveup_count,omitempty"`
	ExpertJobRecipes       []uint32           `json:"expert_job_recipes,omitempty"`
	ExpertJobRarityRecipes []byte             `json:"expert_job_rarity_recipes,omitempty"`
	ExpertJobShopLevel     uint32             `json:"expert_job_shop_level,omitempty"`
	ExpertJobShopEndurance uint32             `json:"expert_job_shop_endurance,omitempty"`
	SkillStyleExpanded     bool               `json:"skill_style_expanded,omitempty"`
	ActiveSkillTree        byte               `json:"active_skill_tree,omitempty"`
	SPDiscountUnlocked     bool               `json:"sp_discount_unlocked,omitempty"`
	SlotExpansionMask      byte               `json:"slot_expansion_mask,omitempty"`
	Attributes             map[string]float32 `json:"attributes"`
	InitialSkills          []int32            `json:"initial_skill_cells"`
	// Only ranks bought above the natural level using an active Tactician contract.
	TacticianRanks   map[uint16]map[int]int `json:"tactician_paid_ranks"`
	LearnedSkills    [2]map[uint16]byte     `json:"learned_skills,omitempty"`
	SkillCommands    [2]map[uint16][]byte   `json:"custom_skill_commands,omitempty"`
	SkillSlots       [2]map[uint16]uint16   `json:"skill_slots,omitempty"`
	DarkKnightCombos [2]map[uint16][]uint16 `json:"dark_knight_combos,omitempty"`
	SourcePath       string                 `json:"source_path"`
	SourceSHA256     string                 `json:"source_sha256"`
	// Create equipment cells are intentionally unresolved until the native
	// grow-type/slot selection semantics are verified. Never substitute IDs.
	EquipmentPending bool               `json:"equipment_pending"`
	ExpBuffBonus     float64            `json:"exp_buff_bonus,omitempty"`
	ExpBuffUntil     int64              `json:"exp_buff_until,omitempty"`
	ProficiencyExp   uint64             `json:"proficiency_exp,omitempty"`
	PvPSkills        *PvPSkillTreeState `json:"pvp_skills,omitempty"`
}

// EffectiveHonorLevel returns a valid 1-based Honor/Training level in [1, 305]
// so HUD Mode 3 never divides by HonorTable[1] == 0.
func (s State) EffectiveHonorLevel() uint32 {
	if s.HonorLevel < 1 {
		return 1
	}
	if s.HonorLevel > 305 {
		return 305
	}
	return s.HonorLevel
}

type Service struct {
	Store     *storage.Store
	Catalog   catalog.Characters
	Rules     Rules
	Learning  *LearningCatalog
	Equipment *inventory.EquipmentCatalog
	// V224 selects the US100 (2.24.0.124) roster row layout. The 2.38 build
	// reads a different row, so the layout is per-client, not per-archive.
	V224 bool
	// RosterMarkers fills every unknown roster field with distinct markers
	// for semantic recovery; never enabled in gameplay.
	RosterMarkers bool
	// RosterLayoutProbe sends explicit post-name bytes so one client launch
	// can bisect which byte drives the character-select portrait. Semantic
	// recovery only; never enabled in gameplay.
	RosterLayoutProbe bool
}

func New(s *storage.Store, c catalog.Characters, r Rules) (*Service, error) {
	if s == nil || len(c.Professions) == 0 || r.MaxCharacters < 1 || r.MaxCharacters > 65534 || r.InitialLevel < 1 {
		return nil, errors.New("incomplete character service configuration")
	}
	return &Service{Store: s, Catalog: c, Rules: r}, nil
}
func (s *Service) CheckName(ctx context.Context, p []byte) ([]byte, error) {
	name, e := protocol.DecodeNameRequest(p)
	if e != nil {
		return nil, e
	}
	exists, e := s.Store.NameExists(ctx, name)
	if e != nil {
		return nil, e
	}
	if exists {
		return nil, errors.New("character name already exists; native refusal code pending")
	}
	return []byte{1}, nil
}

// AccountMaxCharacters returns the effective character slot cap for account:
// base Rules.MaxCharacters plus any persisted per-account expansion slots.
func (s *Service) AccountMaxCharacters(account int64) (int, error) {
	if s == nil {
		return 0, errors.New("nil character service")
	}
	if s.Store == nil {
		return s.Rules.MaxCharacters, nil
	}
	return s.Store.AccountCharacterCapacity(account, s.Rules.MaxCharacters)
}

func (s *Service) Create(ctx context.Context, account int64, p []byte) (storage.Character, error) {
	req, e := protocol.DecodeCreateRequest(p)
	if e != nil {
		return storage.Character{}, e
	}
	prof, ok := s.Catalog.Professions[req.Profession]
	if !ok {
		return storage.Character{}, fmt.Errorf("profession %d is absent from source data", req.Profession)
	}
	// A repeated confirmation for the same account/request returns its saved
	// role. Never reset an existing character's state on a client retry.
	existing, e := s.Store.Characters(ctx, account)
	if e != nil {
		return storage.Character{}, e
	}
	for _, c := range existing {
		if strings.EqualFold(c.Name, req.Name) {
			old, parseErr := protocol.DecodeCreateRequest(c.Request)
			if c.Name == req.Name && c.Profession == req.Profession && parseErr == nil && bytes.Equal(old.Options, req.Options) {
				return c, nil
			}
			return storage.Character{}, errors.New("character name already exists with another creation request")
		}
	}
	state, e := json.Marshal(State{Level: s.Rules.InitialLevel, Attributes: prof.InitialAttributes, InitialSkills: prof.InitialSkills, SourcePath: prof.Path, SourceSHA256: prof.RawSHA256, EquipmentPending: true})
	if e != nil {
		return storage.Character{}, e
	}
	maxChars, e := s.AccountMaxCharacters(account)
	if e != nil {
		return storage.Character{}, e
	}
	return s.Store.CreateCharacter(ctx, storage.Character{AccountID: account, Name: req.Name, Profession: req.Profession, Request: append([]byte(nil), p...), ConfigVersion: s.Catalog.Source.Checksum, State: state}, maxChars)
}
func (s *Service) List(ctx context.Context, account int64) ([]byte, error) {
	return s.ListWithFatigue(ctx, account, nil, time.Time{})
}

// RosterEquipment, when non-empty, is attached to every roster row (development
// knob driven by -roster-equip).
var RosterEquipment []protocol.Equipment

func (s *Service) ListWithFatigue(ctx context.Context, account int64, fatigue *FatigueService, now time.Time) ([]byte, error) {
	chars, e := s.Store.Characters(ctx, account)
	if e != nil {
		return nil, e
	}
	rows := make([]protocol.CharacterRow, 0, len(chars))
	for slot, c := range chars {
		var state State
		if e = json.Unmarshal(c.State, &state); e != nil {
			return nil, e
		}
		row := protocol.CharacterRow{Slot: uint16(slot), Name: c.Name, Profession: c.Profession, Advancement: state.Advancement, Awakening: state.Awakening, Level: state.Level}
		if fatigue != nil {
			fp, err := fatigue.State(ctx, account, c.ID, now)
			if err != nil {
				return nil, err
			}
			if fp.Limit > fp.Used {
				row.FatigueRemaining = fp.Limit - fp.Used
			}
		}
		// Development knob: put an appearance entry on every row. The KR client
		// never loads character body sprites with an empty appearance block, so
		// this tests whether the block is what makes a character drawable.
		if len(RosterEquipment) > 0 {
			row.Equipment = RosterEquipment
		} else if s.V224 {
			if bag, bagErr := inventory.ReadBag(c.State); bagErr == nil {
				row.Equipment = mode0Appearance(bag)
			}
			row.HideAura = s.isAuraExplicitlyHidden(account, c.ID)
		}
		rows = append(rows, row)
	}
	maxChars, e := s.AccountMaxCharacters(account)
	if e != nil {
		return nil, e
	}
	if s.RosterLayoutProbe {
		return protocol.CharacterListV224LayoutProbe(uint16(maxChars), probeRows(rows))
	}
	if s.RosterMarkers {
		return protocol.CharacterListV224Markers(uint16(maxChars), rows)
	}
	if s.V224 {
		return protocol.CharacterListV224(uint16(maxChars), rows)
	}
	return protocol.CharacterList(uint16(maxChars), rows)
}

// probeRows maps the first four roster slots onto the profession-byte
// candidates of the layout bisect. Every candidate carries the value 3 (mage)
// so a single character-select screen answers which byte the client renders:
// the control row keeps zeros, then f1, then f2's low nibble, then f2's bits
// 4-6. Slots beyond the fourth repeat the control row.
func probeRows(rows []protocol.CharacterRow) []protocol.V224ProbeRow {
	candidates := [4][3]byte{{0, 0, 0}, {3, 0, 0}, {0, 0x03, 0}, {0, 0x30, 0}}
	out := make([]protocol.V224ProbeRow, 0, len(rows))
	for i, r := range rows {
		c := candidates[len(candidates)-1]
		if i < len(candidates) {
			c = candidates[i]
		}
		probe := protocol.V224ProbeRow{Slot: r.Slot, Name: r.Name, FatigueRemaining: r.FatigueRemaining, FatigueBonus: r.FatigueBonus}
		probe.Bytes[0], probe.Bytes[1], probe.Bytes[2] = c[0], c[1], c[2]
		probe.Bytes[3] = r.Level
		out = append(out, probe)
	}
	return out
}

// RosterSlot deliberately resolves within the account's ordered roster. The
// database identity and legacy wire_id column remain durable storage keys.
func (s *Service) RosterSlot(ctx context.Context, account, characterID int64) (uint16, error) {
	roles, err := s.Store.Characters(ctx, account)
	if err != nil {
		return 0, err
	}
	for slot, role := range roles {
		if role.ID == characterID {
			return uint16(slot), nil
		}
	}
	return 0, errors.New("created character is absent from account roster")
}

func (s *Service) Select(ctx context.Context, account int64, p []byte) (storage.Character, error) {
	slot, e := protocol.DecodeSelectRequest(p)
	if e != nil {
		return storage.Character{}, e
	}
	roles, e := s.Store.Characters(ctx, account)
	if e != nil {
		return storage.Character{}, e
	}
	if uint64(slot) >= uint64(len(roles)) {
		return storage.Character{}, errors.New("selected slot is absent from account roster")
	}
	return s.settleTactician(ctx, roles[slot])
}

// EntryBasicProbe uses the persisted character identity, worn town appearance
// (avatars + weapon/title), and computed Adventurer Fame.
func (s *Service) EntryBasicProbe(role storage.Character, channelContext [2]byte) ([]byte, error) {
	return s.EntryBasicProbeWithDisguise(role, channelContext, 0, 0)
}

func (s *Service) EntryBasicProbeWithDisguise(role storage.Character, channelContext [2]byte, disguiseType byte, disguiseIndex uint32) ([]byte, error) {
	var state State
	if err := json.Unmarshal(role.State, &state); err != nil {
		return nil, err
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return nil, err
	}
	appearance := mode0Appearance(bag)
	var creatureTemplate, creatureSkinTemplate uint32
	for _, item := range bag.Worn {
		switch item.Slot {
		case inventory.WornCreatureSlot:
			if item.Template != 0 {
				creatureTemplate = item.Template
			}
		case 32:
			if item.Template != 0 {
				creatureSkinTemplate = item.Template
			}
		}
	}
	if creatureSkinTemplate == 0 {
		for _, item := range bag.WornAvatars {
			if item.Slot == 32 && item.Template != 0 {
				creatureSkinTemplate = item.Template
				break
			}
		}
	}
	var fame uint32
	var neoPremiumKind byte
	var partyFrame, partyReqFrame, weaponSkin uint32
	var guildID, guildMark uint32
	var guildName string
	var guildRight uint16
	var pvpGrade byte
	var pvpRP, pvpPlayCount uint32
	expertJob := state.ExpertJob
	expertJobExp := state.ExpertJobExp
	if s != nil {
		fame = s.Equipment.BagAdventurerFameAtLevel(bag, int32(state.Level))
		if s.Store != nil && role.AccountID > 0 {
			pvpRP = protocol.DefaultPvPRP
			pvpPlayCount = protocol.PvPWarmUpGames
			if active, perr := s.Store.ActivePremiumKinds(role.AccountID, time.Now()); perr == nil {
				switch {
				case active[storage.NeoPremiumPlusKind]:
					neoPremiumKind = storage.NeoPremiumPlusKind
				case active[120]:
					neoPremiumKind = 120
				case active[117]:
					neoPremiumKind = 117
				}
			}
			partyFrame, partyReqFrame, weaponSkin = s.equippedTownSkins(role.AccountID, role.ID)
			if expertJob == 0 && state.ExpertJobGiveupCount == 0 && role.ID > 0 {
				expertJob = s.CompletedExpertJob(role.AccountID, role.ID)
			}
			if role.ID > 0 {
				var savedPvP struct {
					RP     uint32 `json:"rp"`
					Wins   uint32 `json:"wins"`
					Losses uint32 `json:"losses"`
					PvPExp uint32 `json:"pvp_exp"`
				}
				if ok, perr := s.Store.Database().Get("pvp_records", fmt.Sprintf("%d/%d", role.AccountID, role.ID), &savedPvP); perr == nil && ok {
					if savedPvP.RP > 0 {
						pvpRP = savedPvP.RP
					}
					pvpGrade = protocol.PvPGradeFromExp(savedPvP.PvPExp)
					pvpPlayCount = protocol.PvPRankedPlayCount(savedPvP.Wins, savedPvP.Losses)
				}
			}
		}
		if s.Store != nil && role.ID > 0 {
			if g, gm, gok, gerr := s.Store.GetGuildByChar(context.Background(), role.ID); gerr == nil && gok {
				guildID = g.ID
				guildName = g.Name
				guildMark = g.Mark
				guildRight = uint16(gm.Grade)
			}
		}
	} else {
		fame = (*inventory.EquipmentCatalog)(nil).BagAdventurerFameAtLevel(bag, int32(state.Level))
	}
	return protocol.UserInfoBasicProbe(protocol.EntryBasicProbe{
		ActorServerID:        role.WireID,
		Context:              channelContext,
		Fame:                 fame,
		PartyFrame:           partyFrame,
		PartyRequestFrame:    partyReqFrame,
		WeaponSkin:           weaponSkin,
		CreatureTemplate:     creatureTemplate,
		CreatureActive:       creatureTemplate != 0,
		CreatureSkinTemplate: creatureSkinTemplate,
		NeoPremiumKind:       neoPremiumKind,
		ExpertJob:            expertJob,
		ExpertJobExp:         expertJobExp,
		DisguiseType:         disguiseType,
		DisguiseIndex:        disguiseIndex,
		SkillStyleExpanded:   state.SkillStyleExpanded,
		ActiveSkillTree:      state.ActiveSkillTree,
		GuildID:              guildID,
		GuildName:            guildName,
		GuildMark:            guildMark,
		GuildRight:           guildRight,
		PvPGrade:             pvpGrade,
		PvPRP:                pvpRP,
		PvPPlayCount:         pvpPlayCount,
		Character: protocol.CharacterRow{
			Name:        role.Name,
			Profession:  role.Profession,
			Advancement: state.Advancement,
			Awakening:   state.Awakening,
			Level:       state.Level,
			Equipment:   appearance,
		},
	})
}

// CompletedExpertJob derives the active Expert Job (1=Enchanter, 2=Alchemist,
// 3=Disassembler, 4=Animator) from completed promotion quests for legacy saves
// written before State.ExpertJob was persisted on quest finish.
func (s *Service) CompletedExpertJob(accountID, charID int64) byte {
	if s == nil || s.Store == nil || charID <= 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	quests, err := s.Store.Quests(ctx, accountID, charID)
	if err != nil {
		return 0
	}
	var bestJob byte
	var bestAt string
	var bestQID uint16
	for _, q := range quests {
		if q.Status != "completed" {
			continue
		}
		var job byte
		switch q.ID {
		case 2702:
			job = 1
		case 2708:
			job = 2
		case 2710:
			job = 3
		case 2712:
			job = 4
		default:
			continue
		}
		if bestJob == 0 || q.CompletedAt > bestAt || (q.CompletedAt == bestAt && q.ID > bestQID) {
			bestJob = job
			bestAt = q.CompletedAt
			bestQID = q.ID
		}
	}
	return bestJob
}

// CompletedSlotExpansionMask derives unlocked special equipment slot bits
// ([userInfo+0x1d8]) from completed slot expansion quests (Q649=SubEquip,
// Q650=MagicStone, Q2636=Earring) for saves written before SlotExpansionMask
// was persisted on quest finish.
func (s *Service) CompletedSlotExpansionMask(accountID, charID int64) byte {
	if s == nil || s.Store == nil || charID <= 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	quests, err := s.Store.Quests(ctx, accountID, charID)
	if err != nil {
		return 0
	}
	var mask byte
	for _, q := range quests {
		if q.Status != "completed" {
			continue
		}
		switch q.ID {
		case 649:
			mask |= SlotExpansionSubEquip
		case 650:
			mask |= SlotExpansionMagicStone
		case 2636:
			mask |= SlotExpansionEarring
		}
	}
	return mask
}

func (s *Service) equippedTownSkins(accountID, charID int64) (partyFrame, partyReqFrame, weaponSkin uint32) {
	if s == nil || s.Store == nil || s.Store.Database() == nil || charID == 0 {
		return 0, 0, 0
	}
	var skin struct {
		Equipped map[byte][]uint32 `json:"equipped,omitempty"`
	}
	ok, err := s.Store.Database().Get("skin_storage_v224", fmt.Sprintf("%d/%d", accountID, charID), &skin)
	if err != nil || !ok || len(skin.Equipped) == 0 {
		return 0, 0, 0
	}
	if slots := skin.Equipped[protocol.SkinCatPartyFrame]; len(slots) > 0 {
		partyFrame = slots[0]
	}
	if slots := skin.Equipped[protocol.SkinCatPartyRequestFrame]; len(slots) > 0 {
		partyReqFrame = slots[0]
	}
	if slots := skin.Equipped[protocol.SkinCatWeapon]; len(slots) > 0 {
		weaponSkin = slots[0]
	}
	return partyFrame, partyReqFrame, weaponSkin
}

// isAuraExplicitlyHidden reports whether the player explicitly turned off
// CharacterOption[98] (0x62, "Show Aura Effect" / optiongrapic.xui ID=121)
// after the aura-default migration. Characters without the migration marker
// default to showing their aura so legacy 0xFFFF/0 rows never hide auras.
func (s *Service) isAuraExplicitlyHidden(accountID, charID int64) bool {
	if s == nil || s.Store == nil || s.Store.Database() == nil || charID == 0 {
		return false
	}
	key := fmt.Sprintf("%d/%d", accountID, charID)
	var migrated bool
	ok, err := s.Store.Database().Get("character_options_aura_v1", key, &migrated)
	if err != nil || !ok || !migrated {
		return false
	}
	var saved []byte
	ok, err = s.Store.Database().Get("character_options_v224", key, &saved)
	if err != nil || !ok || len(saved) < (98+1)*2 {
		return false
	}
	return saved[98*2] == 0 && saved[98*2+1] == 0
}

func mode0Appearance(bag inventory.Bag) []protocol.Equipment {
	bySlot := map[byte]protocol.Equipment{}
	for _, item := range bag.WornAvatars {
		if (item.Slot <= 11 || item.Slot == 26 || item.Slot == 32) && item.Template != 0 {
			bySlot[byte(item.Slot)] = protocol.Equipment{
				Slot:      byte(item.Slot),
				Item:      item.Template,
				CloneItem: bag.EffectiveCloneTemplate(item),
			}
		}
	}
	for _, item := range bag.Worn {
		if (item.Slot == 12 || item.Slot == 13 || item.Slot == 26 || item.Slot == 32) && item.Template != 0 {
			bySlot[byte(item.Slot)] = protocol.Equipment{
				Slot: byte(item.Slot),
				Item: item.Template,
			}
		}
	}
	if len(bySlot) == 0 {
		return nil
	}
	slots := make([]int, 0, len(bySlot))
	for slot := range bySlot {
		slots = append(slots, int(slot))
	}
	sort.Ints(slots)
	out := make([]protocol.Equipment, 0, len(slots))
	for _, slot := range slots {
		out = append(out, bySlot[byte(slot)])
	}
	return out
}
