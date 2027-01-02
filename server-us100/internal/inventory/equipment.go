package inventory

import (
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type EquipmentDefinition struct {
	RewardOnly   bool   `json:"reward_only,omitempty"`
	Nameless     bool   `json:"nameless,omitempty"`
	NonDrop      bool   `json:"non_drop,omitempty"`
	Name         string `json:"name,omitempty"`
	ID           uint32
	Path, SHA256 string
	Fields       map[string][]pvf.Token
}
type EquipmentCatalog struct {
	Source       pvf.ArchiveSnapshot   `json:"source"`
	Rows         []EquipmentDefinition `json:"rows"`
	index        map[uint32]EquipmentDefinition
	abyssRewards map[uint32]RewardDrop
	fame         *FameCatalog
	pool         []EquipmentDrop
	rewardPool   []RewardDrop
}

// EquipmentDrop is one piece of gear this build can actually place in a bag,
// with the source fields a drop roll selects on.
type EquipmentDrop struct {
	ID            uint32
	Grade, Rarity int32
	Durability    uint16
}

// RewardDrop is any bag-usable combat equipment (all rarities including Epic
// and Mythic) available to global difficulty drops and abyss drop pools.
type RewardDrop struct {
	ID         uint32
	Grade      int32
	MinLevel   int32
	Rarity     int32
	Durability uint16
	Kind       string
}

// DropPool is the catalog's bag-usable gear, projected once at load. Basic
// decides membership, so anything the pool offers can always be granted.
func (c *EquipmentCatalog) DropPool() []EquipmentDrop {
	if c == nil {
		return nil
	}
	return c.pool
}

// RewardPool returns all bag-usable non-avatar combat equipment across every
// rarity (Common through Mythic), ordered deterministically for drop rolls.
func (c *EquipmentCatalog) RewardPool() []RewardDrop {
	if c == nil {
		return nil
	}
	return c.rewardPool
}

func (c *EquipmentCatalog) Durability(id uint32) (uint16, bool) {
	if c == nil {
		return 0, false
	}
	for _, d := range c.pool {
		if d.ID == id {
			return d.Durability, true
		}
	}
	if rd, ok := c.abyssRewards[id]; ok {
		return rd.Durability, true
	}
	if dur, err := c.Reward(id); err == nil {
		return dur, true
	}
	return 0, false
}

// isNonDropRewardPath reports whether an equipment path belongs to jumping,
// PvP, dummy, temporary, trial, event, PC-bang, rental, or growing sets that
// should not drop as dungeon card/monster loot.
func isNonDropRewardPath(path string) bool {
	lower := strings.ToLower(strings.ReplaceAll(path, "\\", "/"))
	for _, kw := range []string{
		"jumping", "pvp", "dummy", "temp", "trial",
		"event", "pcbang", "pc_bang", "pcroom", "pc_room", "rental",
		"growing", "growth", "grow_", "_grow", "phoenix", "test_", "/dfo/",
		"chn_", "jpn_", "twn_", "apc_", "tower_of_despair",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

var nonDropNameSubstrings = []string{
	// Event / limited / trial / tournament
	"[活动]", "(活动)", "活动]", "活动项链", "活动手镯", "活动戒指", "活动武器",
	"[event]", "(event)", "[大赛用]", "[限量版]", "[限量]",
	"[期限]", "(期限)", "[期限 ", "（限时）", "(限时)", "[限时]",
	"[试]", "[试制品]", "(先行体验)", "[体验]", "(体验)", "[试用]",
	// PC bang / rental
	"[网吧]", "(网吧)", "网吧", "pc房", "pc room", "pcbang", "pc bang", "[pc방]",
	"[租赁]", "(租赁)", "[租借]", "(租借)", "[租借活动]", "[租赁活动]", "[rental]", "(rental)",
	// Growing / Dragon / Phoenix
	"[成长型]", "成长型", "成长的冒险家", "成长冒险者", "成长武器", "成长项链", "成长手镯", "成长戒指",
	"成长布", "成长皮", "成长轻", "成长光", "成长重", "成长板", "[growing]", "growing ",
	"龙跃", "[1星]", "[2星]", "[3星]", "[4星]", "[5星]", "[6星]", "[7星]",
	"凤凰独特", "凤凰拳", "凤凰之", "凤凰护", "凤凰长", "凤凰太", "凤凰巨", "凤凰短", "凤凰钝",
	"凤凰光", "凤凰左", "凤凰步", "凤凰手", "凤凰弩", "凤凰炮", "凤凰矛", "凤凰棍", "凤凰魔",
	"凤凰法", "凤凰扫", "凤凰十", "凤凰念", "凤凰图", "凤凰镰", "凤凰战", "凤凰匕", "凤凰双",
	"凤凰权", "凤凰苦", "凤凰暗", "凤凰源", "phoenix",
	// PvP / quest / test / APC / placeholder
	"[决斗场]", "决斗场", "[任务]", "[测试]", "测试用", "qa测试", "测试传承",
	"[apc专用]", "(apc专用)", "apc专用", "(apc)", "[???]",
}

func isNonDropEquipmentName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	lower := strings.ToLower(name)
	for _, kw := range nonDropNameSubstrings {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isNonDropEquipment(r EquipmentDefinition, fame *FameCatalog) bool {
	if r.Nameless || r.NonDrop || isNonDropRewardPath(r.Path) || isNonDropEquipmentName(r.Name) {
		return true
	}
	if _, ok := neoRental.Rows[r.ID]; ok {
		return true
	}
	if att := r.Fields["[attach type]"]; len(att) > 0 {
		if att[0].Text == "[trade delete]" || att[0].Text == "[account]" {
			return true
		}
	}
	if len(r.Fields["[Rental Service]"]) > 0 ||
		len(r.Fields["[equipment grow]"]) > 0 ||
		len(r.Fields["[usable period]"]) > 0 ||
		len(r.Fields["[expiration date]"]) > 0 ||
		len(r.Fields["[item growtype]"]) > 0 {
		return true
	}
	for _, tok := range r.Fields["[impossible contents]"] {
		switch strings.ToLower(tok.Text) {
		case "disjoint", "upgrade", "amplify upgrade", "separate upgrade", "charac cargo", "event":
			return true
		}
	}
	for _, tok := range r.Fields["[item category]"] {
		cat := strings.ToLower(tok.Text)
		for _, kw := range []string{"event", "pcbang", "rental", "pvp", "dummy", "growing", "growth", "quest"} {
			if strings.Contains(cat, kw) {
				return true
			}
		}
	}
	if fame != nil {
		if meta, ok := fame.Entries[r.ID]; ok && len(meta.LinearRanges) > 0 {
			return true
		}
	}
	if m := r.Fields["[minimum level]"]; len(m) == 1 && m[0].Type == 0 && m[0].Value == 1 {
		if g := r.Fields["[grade]"]; len(g) == 1 && g[0].Type == 0 && g[0].Value >= 15 {
			return true
		}
	}
	return false
}

func LoadEquipmentCatalog(path, source string) (*EquipmentCatalog, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	var c EquipmentCatalog
	if e = json.Unmarshal(b, &c); e != nil {
		return nil, e
	}
	if c.Source.Checksum != source || len(c.Rows) == 0 {
		return nil, fmt.Errorf("equipment source mismatch")
	}
	c.index = map[uint32]EquipmentDefinition{}
	for _, r := range c.Rows {
		if r.ID == 0 || len(r.SHA256) != 64 || r.Path == "" {
			return nil, fmt.Errorf("invalid equipment source")
		}
		c.index[r.ID] = r
	}
	famePath := resolveFameCatalogPath(path)
	if famePath != "" {
		fc, ferr := LoadFameCatalog(famePath, "")
		if ferr != nil {
			return nil, ferr
		}
		c.fame = fc
	}
	// Project the drop pool once. Basic is the same acceptance test the award
	// path uses, so nothing enters the pool that could later fail to be
	// granted; gear it rejects stays undroppable rather than being guessed at.
	combatKinds := map[string]bool{
		"[weapon]": true, "[coat]": true, "[pants]": true, "[shoulder]": true,
		"[waist]": true, "[shoes]": true, "[wrist]": true, "[amulet]": true,
		"[ring]": true, "[support]": true, "[magic stone]": true, "[earring]": true,
	}
	for _, r := range c.Rows {
		nonDrop := isNonDropEquipment(r, c.fame)
		if rd, err := c.Reward(r.ID); err == nil && !nonDrop {
			kindTok := ""
			if k := r.Fields["[equipment type]"]; len(k) > 0 {
				kindTok = k[0].Text
			}
			rarityTok := r.Fields["[rarity]"]
			if combatKinds[kindTok] && len(rarityTok) == 1 && rarityTok[0].Type == 0 && rarityTok[0].Value >= 0 {
				var grd, mlv int32
				if g := r.Fields["[grade]"]; len(g) == 1 && g[0].Type == 0 && g[0].Value > 0 {
					grd = g[0].Value
				}
				if m := r.Fields["[minimum level]"]; len(m) == 1 && m[0].Type == 0 && m[0].Value > 0 {
					mlv = m[0].Value
				}
				if mlv == 0 {
					mlv = grd
				}
				if grd == 0 {
					grd = mlv
				}
				c.rewardPool = append(c.rewardPool, RewardDrop{
					ID: r.ID, Grade: grd, MinLevel: mlv, Rarity: rarityTok[0].Value,
					Durability: rd, Kind: kindTok,
				})
			}
		}
		durability, err := c.Basic(r.ID)
		if err != nil || r.RewardOnly || nonDrop {
			continue
		}
		grade, rarity := r.Fields["[grade]"], r.Fields["[rarity]"]
		if len(grade) != 1 || grade[0].Type != 0 || grade[0].Value <= 0 {
			continue
		}
		if len(rarity) != 1 || rarity[0].Type != 0 || rarity[0].Value < 0 {
			continue
		}
		c.pool = append(c.pool, EquipmentDrop{r.ID, grade[0].Value, rarity[0].Value, durability})
	}
	if abyssPath := resolveAbyssPoolCatalogPath(path); abyssPath != "" {
		requireMatch := filepath.Clean(filepath.Dir(abyssPath)) == filepath.Clean(filepath.Dir(path))
		if aerr := c.loadAbyssPoolFile(abyssPath, requireMatch); aerr != nil {
			return nil, aerr
		}
	}
	sort.Slice(c.pool, func(i, j int) bool {
		if c.pool[i].Grade != c.pool[j].Grade {
			return c.pool[i].Grade < c.pool[j].Grade
		}
		return c.pool[i].ID < c.pool[j].ID
	})
	sort.Slice(c.rewardPool, func(i, j int) bool {
		if c.rewardPool[i].Rarity != c.rewardPool[j].Rarity {
			return c.rewardPool[i].Rarity < c.rewardPool[j].Rarity
		}
		if c.rewardPool[i].MinLevel != c.rewardPool[j].MinLevel {
			return c.rewardPool[i].MinLevel < c.rewardPool[j].MinLevel
		}
		return c.rewardPool[i].ID < c.rewardPool[j].ID
	})
	if err := c.includeNeoRentals(); err != nil {
		return nil, err
	}
	return &c, nil
}

func resolveFameCatalogPath(equipmentPath string) string {
	candidates := []string{
		filepath.Join(filepath.Dir(equipmentPath), "fame.generated.json.gz"),
		filepath.Join("configs", "us100", "fame.generated.json.gz"),
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(exe), "..", "configs", "us100", "fame.generated.json.gz"),
			filepath.Join(filepath.Dir(exe), "configs", "us100", "fame.generated.json.gz"),
		)
	}
	candidates = append(candidates,
		filepath.Join("server-us100", "configs", "us100", "fame.generated.json.gz"),
		filepath.Join("..", "..", "configs", "us100", "fame.generated.json.gz"),
	)
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

type abyssPoolFile struct {
	Source string `json:"source"`
	Rows   []struct {
		ID         uint32 `json:"id"`
		MinLevel   int32  `json:"lv"`
		Grade      int32  `json:"grd"`
		Rarity     int32  `json:"rar"`
		Durability uint16 `json:"dur"`
		Kind       string `json:"et"`
	} `json:"rows"`
}

func resolveAbyssPoolCatalogPath(equipmentPath string) string {
	candidates := []string{
		filepath.Join(filepath.Dir(equipmentPath), "abyss_pool.generated.json"),
		filepath.Join("configs", "us100", "abyss_pool.generated.json"),
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(exe), "..", "configs", "us100", "abyss_pool.generated.json"),
			filepath.Join(filepath.Dir(exe), "configs", "us100", "abyss_pool.generated.json"),
		)
	}
	candidates = append(candidates,
		filepath.Join("server-us100", "configs", "us100", "abyss_pool.generated.json"),
		filepath.Join("..", "..", "configs", "us100", "abyss_pool.generated.json"),
	)
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func (c *EquipmentCatalog) loadAbyssPoolFile(path string, requireSourceMatch bool) error {
	if c == nil || path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var pf abyssPoolFile
	if err := json.Unmarshal(b, &pf); err != nil {
		return err
	}
	if pf.Source != "" && pf.Source != c.Source.Checksum {
		if requireSourceMatch {
			return fmt.Errorf("abyss pool source mismatch")
		}
		return nil
	}
	if c.abyssRewards == nil {
		c.abyssRewards = make(map[uint32]RewardDrop, len(pf.Rows))
	}
	for _, r := range pf.Rows {
		if r.ID == 0 || r.Rarity < 0 || r.Kind == "" {
			continue
		}
		if _, exists := c.index[r.ID]; exists {
			continue
		}
		rd := RewardDrop{
			ID:         r.ID,
			Grade:      r.Grade,
			MinLevel:   r.MinLevel,
			Rarity:     r.Rarity,
			Durability: r.Durability,
			Kind:       r.Kind,
		}
		if rd.MinLevel == 0 {
			rd.MinLevel = rd.Grade
		}
		if rd.Grade == 0 {
			rd.Grade = rd.MinLevel
		}
		if _, dup := c.abyssRewards[r.ID]; !dup {
			c.abyssRewards[r.ID] = rd
			c.rewardPool = append(c.rewardPool, rd)
		}
	}
	return nil
}

// IsAbyssReward reports whether template id is part of the PVF-backed Abyss
// Epic/Mythic reward pool (kept out of c.index/DropPool so normal monsters do
// not drop Epics or Mythics).
func (c *EquipmentCatalog) IsAbyssReward(id uint32) bool {
	if c == nil || id == 0 {
		return false
	}
	_, ok := c.abyssRewards[id]
	return ok
}

// LoadFameFile loads or overrides the FameCatalog backing CNFameSystem lookups.
func (c *EquipmentCatalog) LoadFameFile(famePath string) error {
	if c == nil || famePath == "" {
		return nil
	}
	fc, err := LoadFameCatalog(famePath, "")
	if err != nil {
		return err
	}
	c.fame = fc
	return nil
}

// FameEntryCount returns the number of entries in the loaded FameCatalog.
func (c *EquipmentCatalog) FameEntryCount() int {
	if c == nil || c.fame == nil {
		return 0
	}
	return len(c.fame.Entries)
}

type MagicSealOption struct {
	ID     byte `json:"id"`
	Ratio1 byte `json:"r1"`
	Ratio2 byte `json:"r2"`
}

type MagicSealState struct {
	Options     []MagicSealOption `json:"options,omitempty"`
	RerollCount byte              `json:"reroll_count,omitempty"`
}

func (m *MagicSealState) Clone() *MagicSealState {
	if m == nil {
		return nil
	}
	cp := *m
	if len(m.Options) > 0 {
		cp.Options = append([]MagicSealOption(nil), m.Options...)
	}
	return &cp
}

type BagEquipment struct {
	RentalUntil             int64                               `json:"neo_rental_until,omitempty"`
	Slot                    uint16                              `json:"slot"`
	Template                uint32                              `json:"template"`
	CloneTemplate           uint32                              `json:"clone_template,omitempty"`
	Durability              uint16                              `json:"durability"`
	CreatureID              uint32                              `json:"creature_id,omitempty"`
	CreatureEXP             uint32                              `json:"creature_exp,omitempty"`
	CreatureName            string                              `json:"creature_name,omitempty"`
	Upgrade                 byte                                `json:"upgrade,omitempty"`
	SeparateUpgrade         byte                                `json:"separate_upgrade,omitempty"`
	SafeUpgradeBonus        uint32                              `json:"safe_upgrade_bonus,omitempty"`
	EnchantCard             uint32                              `json:"enchant_card,omitempty"`
	EnchantUpgrade          byte                                `json:"enchant_upgrade,omitempty"`
	RandomTitleEnchantIndex uint16                              `json:"random_title_enchant_index,omitempty"`
	RandomTitleEnchantSub   uint16                              `json:"random_title_enchant_sub,omitempty"`
	AmplifyType             byte                                `json:"amplify_type,omitempty"`
	AmplifyValue            uint16                              `json:"amplify_value,omitempty"`
	RuneSockets             [3]byte                             `json:"rune_sockets,omitempty"`
	FlagGems                [protocol.FlagGemSocketCount]uint32 `json:"flag_gems,omitempty"`
	EmblemSockets           *protocol.AvatarEmblemSockets       `json:"emblem_sockets,omitempty"`
	MagicSeal               *MagicSealState                     `json:"magic_seal,omitempty"`
	Sealed                  bool                                `json:"sealed,omitempty"`
	ResealCount             byte                                `json:"reseal_count,omitempty"`
	SortLocked              bool                                `json:"sort_locked,omitempty"`
	ItemLock                byte                                `json:"item_lock,omitempty"`
	UnlockAt                int64                               `json:"unlock_at,omitempty"`
}

// Has reports whether equipment template id exists in the loaded equipment catalog.
func (c *EquipmentCatalog) Has(id uint32) bool {
	if c == nil || id == 0 {
		return false
	}
	_, ok := c.index[id]
	return ok
}

// IsTalismanTemplate reports whether an equipment template ID belongs to the
// US100 PVF talisman namespace (all 1,513 entries in list/equipment.lst under
// equipment/character/common/talisman/*.equ live exclusively in [100400000..100401470]
// and [400400000..400400071] with zero non-talisman overlap).
func IsTalismanTemplate(id uint32) bool {
	return (id >= 100400000 && id <= 100401470) || (id >= 400400000 && id <= 400400071)
}

// IsTalisman reports whether template id is a talisman according to either the
// loaded equipment catalog ([equipment type] == [talisman]) or the US100 PVF
// talisman template bands.
func (c *EquipmentCatalog) IsTalisman(id uint32) bool {
	if c != nil {
		if def, ok := c.index[id]; ok {
			if k := def.Fields["[equipment type]"]; len(k) > 0 && k[0].Text == "[talisman]" {
				return true
			}
			return false
		}
	}
	return IsTalismanTemplate(id)
}

// IsWeapon reports whether template id is a weapon ([equipment type] == [weapon]).
func (c *EquipmentCatalog) IsWeapon(id uint32) bool {
	if c != nil {
		if def, ok := c.index[id]; ok {
			if k := def.Fields["[equipment type]"]; len(k) > 0 && k[0].Text == "[weapon]" {
				return true
			}
			return false
		}
	}
	return false
}

// AvatarEmblems returns the avatar's 5-slot emblem socket array (or zero when unset).
func (i BagEquipment) AvatarEmblems() protocol.AvatarEmblemSockets {
	if i.EmblemSockets == nil {
		return protocol.AvatarEmblemSockets{}
	}
	return *i.EmblemSockets
}

// EffectiveUpgrade returns the displayed reinforcement/amplification level.
// PC rental equipment defaults to +7 when no explicit upgrade level is saved.
func (i BagEquipment) EffectiveUpgrade() byte {
	if i.Upgrade > 0 {
		return i.Upgrade
	}
	if i.RentalUntil > 0 {
		return 7
	}
	return 0
}

// Meta returns (minLevel, rarity, ok) for an equipment template from the catalog
// (falling back to the full PVF fame catalog when absent from drop tables).
func (c *EquipmentCatalog) Meta(id uint32) (minLevel, rarity int32, ok bool) {
	if c == nil {
		return 0, 0, false
	}
	r, found := c.index[id]
	if !found {
		if c.fame != nil {
			if fm, fok := c.fame.Entries[id]; fok {
				return fm.MinLevel, fm.Rarity, true
			}
		}
		if rd, aok := c.abyssRewards[id]; aok {
			return rd.MinLevel, rd.Rarity, true
		}
		return 0, 0, false
	}
	if m := r.Fields["[minimum level]"]; len(m) == 1 && m[0].Type == 0 && m[0].Value > 0 {
		minLevel = m[0].Value
	}
	if minLevel == 0 {
		if g := r.Fields["[grade]"]; len(g) == 1 && g[0].Type == 0 && g[0].Value > 0 {
			minLevel = g[0].Value
		}
	}
	if rr := r.Fields["[rarity]"]; len(rr) == 1 && rr[0].Type == 0 && rr[0].Value >= 0 {
		rarity = rr[0].Value
	}
	return minLevel, rarity, true
}

// EffectiveMeta returns (effectiveMinLevel, rarity, ok) for an equipment or
// avatar template, scaling [level linear ability] growth gear to charLevel.
func (c *EquipmentCatalog) EffectiveMeta(id uint32, charLevel byte) (minLevel, rarity int32, ok bool) {
	if c == nil || id == 0 {
		return 0, 0, false
	}
	meta, found := c.fameMetaStruct(id)
	if !found {
		return 0, 0, false
	}
	effLv := effectiveMinLevel(meta, int32(charLevel))
	if effLv < meta.MinLevel {
		effLv = meta.MinLevel
	}
	return effLv, meta.Rarity, true
}

// Reward accepts the gear a quest or an operator hands out. It keeps every
// structural check Basic makes - exactly one attach-type cell, a readable
// rarity, a known equipment kind, a usable durability - but not Basic's two
// drop-pool rules: a reward may be account- or character-bound, and it may be
// rarer than rare. Live capture 20260912T011904 shows quest 21650 refused four
// times as "special equipment reward requires additional source state" after
// its template was imported, because 100261068 is bound gear; the reward is
// ordinary, it simply is not pool gear.
func (c *EquipmentCatalog) Reward(id uint32) (uint16, error) {
	r, ok := c.index[id]
	if !ok {
		if rd, aok := c.abyssRewards[id]; aok {
			return rd.Durability, nil
		}
		return 0, fmt.Errorf("equipment absent from source")
	}
	attach, rarity, kind := r.Fields["[attach type]"], r.Fields["[rarity]"], r.Fields["[equipment type]"]
	if len(attach) != 1 || len(rarity) != 1 || rarity[0].Type != 0 || rarity[0].Value < 0 || len(kind) == 0 {
		return 0, fmt.Errorf("special equipment reward requires additional source state")
	}
	d := r.Fields["[durability]"]
	if len(d) == 0 {
		switch kind[0].Text {
		case "[amulet]", "[wrist]", "[ring]", "[support]", "[magic stone]", "[earring]", "[title name]", "[talisman]":
			return 0, nil
		}
		return 0, fmt.Errorf("missing source equipment durability")
	}
	if len(d) != 1 || d[0].Type != 0 || d[0].Value < 0 || d[0].Value > 65535 {
		return 0, fmt.Errorf("invalid equipment durability")
	}
	return uint16(d[0].Value), nil
}

// Basic is Reward plus the two rules that decide what a monster may drop:
// the piece has to be unbound, and no rarer than rare. The drop pool is built
// from this, so anything a drop offers is also grantable.
func (c *EquipmentCatalog) Basic(id uint32) (uint16, error) {
	d, e := c.Reward(id)
	if e != nil {
		return 0, e
	}
	r := c.index[id]
	attach, rarity := r.Fields["[attach type]"], r.Fields["[rarity]"]
	if attach[0].Text != "[free]" || rarity[0].Value > 1 {
		return 0, fmt.Errorf("special equipment reward requires additional source state")
	}
	return d, nil
}
func EquipmentRow(i BagEquipment) [protocol.CurrentItemRecordSize]byte {
	// Current NOTI13 logs (0x1434fc780..0x1434fc966) verify exact US224 row offsets:
	//   +0x00 u16 slot, +0x02 u32 template, +0x06 u32 data (creature instance ID for creatures),
	//   +0x0a u8 upgrade, +0x0b u16 durability, +0x0d u8 isSealed, +0x0e u32 enchantCard,
	//   +0x12 u8 enchantUpgrade, +0x13 u8 amplify_type, +0x14 u16 amplify_value,
	//   +0x55 u8 sortLocked, +0x67..0x69 [3]u8 talisman rune socket colors (1..5).
	r := protocol.OrdinaryItem(i.Slot, i.Template, i.CreatureID)
	r[10] = i.EffectiveUpgrade()
	binary.LittleEndian.PutUint16(r[11:], i.Durability)
	if i.Sealed {
		r[protocol.EquipmentSealedRowOffset] = 1
	}
	if i.EnchantCard != 0 {
		binary.LittleEndian.PutUint32(r[protocol.EnchantCardRowOffset:], i.EnchantCard)
		r[protocol.EnchantUpgradeRowOffset] = i.EnchantUpgrade
	}
	if i.RandomTitleEnchantIndex != 0 && i.RandomTitleEnchantSub != 0 {
		binary.LittleEndian.PutUint16(r[protocol.RandomTitleEnchantRowOffset:], i.RandomTitleEnchantIndex)
		binary.LittleEndian.PutUint16(r[protocol.RandomTitleEnchantRowOffset+2:], i.RandomTitleEnchantSub)
	}
	if i.AmplifyType != 0 {
		r[19] = i.AmplifyType
		binary.LittleEndian.PutUint16(r[20:], i.AmplifyValue)
	}
	if i.SeparateUpgrade != 0 {
		r[protocol.SeparateUpgradeRowOffset] = i.SeparateUpgrade
	}
	if rawGems, hasGems := protocol.EncodeFlagGems(i.FlagGems); hasGems {
		copy(r[protocol.FlagGemsRowOffset:protocol.FlagGemsRowOffset+len(rawGems)], rawGems[:])
	}
	if i.RuneSockets != [3]byte{} {
		r[protocol.TalismanRuneSocketsOffset] = i.RuneSockets[0]
		r[protocol.TalismanRuneSocketsOffset+1] = i.RuneSockets[1]
		r[protocol.TalismanRuneSocketsOffset+2] = i.RuneSockets[2]
	}
	if i.MagicSeal != nil && len(i.MagicSeal.Options) > 0 {
		n := len(i.MagicSeal.Options)
		if n > 3 {
			n = 3
		}
		r[protocol.MagicSealOptionCountOffset] = byte(n)
		for idx := 0; idx < n; idx++ {
			opt := i.MagicSeal.Options[idx]
			r[protocol.MagicSealOptionIDsOffset+idx] = opt.ID
			r[protocol.MagicSealOptionRatio1Offset+idx] = opt.Ratio1
			r[protocol.MagicSealOptionRatio2Offset+idx] = opt.Ratio2
		}
		r[protocol.MagicSealRerollCountOffset] = i.MagicSeal.RerollCount
		r[protocol.MagicSealExtraIndexOffset] = protocol.MagicSealExtraNone
	}
	if i.SortLocked {
		r[protocol.ItemSortLockOffset] = 1
	}
	return r
}

// AuctionEquipmentRow encodes an equipment item record using the Auction Hall's
// stItemInfo layout verified at 0x14391a9e0 in DFO_unpacked.exe (distinct from
// NOTI 13 inventory rows):
//
//	+0x00 u16 0, +0x02 u32 template, +0x06 u8 upgrade (& 0x1f), +0x07 u32 data,
//	+0x0b u16 durability, +0x0d u32 enchantCard, +0x11 u8 amplifyType,
//	+0x12 u16 amplifyValue, +0x41 u8 enchantUpgrade, +0x43 u8 separateUpgrade.
func AuctionEquipmentRow(i BagEquipment) [protocol.CurrentItemRecordSize]byte {
	r := protocol.OrdinaryItem(0, i.Template, 0)
	r[6] = i.EffectiveUpgrade() & 0x1f
	binary.LittleEndian.PutUint32(r[7:11], i.CreatureID)
	binary.LittleEndian.PutUint16(r[0x0b:0x0d], i.Durability)
	if i.EnchantCard != 0 {
		binary.LittleEndian.PutUint32(r[0x0d:0x11], i.EnchantCard)
		r[0x41] = i.EnchantUpgrade
	}
	if i.AmplifyType != 0 {
		r[0x11] = i.AmplifyType
		binary.LittleEndian.PutUint16(r[0x12:0x14], i.AmplifyValue)
	}
	if i.SeparateUpgrade != 0 {
		r[0x43] = i.SeparateUpgrade
	}
	return r
}
func (b Bag) AddEquipment(c *EquipmentCatalog, slots [2]uint16, id, count uint32) (Bag, []uint16, error) {
	if c != nil && c.IsTalisman(id) {
		if count == 0 || count > uint32(TalismanSlotCount) {
			return b, nil, fmt.Errorf("invalid talisman award")
		}
		ids := make([]uint32, count)
		for i := range ids {
			ids[i] = id
		}
		return b.AddTalismans(ids)
	}
	if c == nil || slots[0] == 0 || slots[0] > slots[1] || count == 0 || count > uint32(slots[1]-slots[0]+1) {
		return b, nil, fmt.Errorf("invalid equipment award")
	}
	// Granting uses the reward rule, not the drop-pool rule: a quest reward is
	// routinely bound and may be above rare. Drops are unaffected, because the
	// pool they choose from is built from Basic.
	d, e := c.Reward(id)
	if e != nil {
		return b, nil, e
	}
	occupied := map[uint16]bool{}
	for _, i := range b.Items {
		occupied[i.Slot] = true
	}
	for _, i := range b.Equipment {
		occupied[i.Slot] = true
	}
	var available []uint16
	for n := uint32(slots[0]); n <= uint32(slots[1]) && len(available) < int(count); n++ {
		if !occupied[uint16(n)] {
			available = append(available, uint16(n))
		}
	}
	if len(available) != int(count) {
		return b, nil, fmt.Errorf("equipment bag is full")
	}
	b.Equipment = append([]BagEquipment(nil), b.Equipment...)
	for _, n := range available {
		b.Equipment = append(b.Equipment, BagEquipment{Slot: n, Template: id, Durability: d})
	}
	return b, available, nil
}

// AddRawEquipment places count copies of equipment template id (with source
// PVF durability) into free slots in the equipment tab (slots[0]..slots[1]).
// Talismans are automatically routed to the Talisman tab (space 0x2b, 0..79).
// Used by PVF-backed booster/selection/package boxes whose reward items may
// not be in the monster-drop equipment.generated.json pool (e.g. Lv.100 event
// weapons, epics, titles, talismans).
func (b Bag) AddRawEquipment(slots [2]uint16, id uint32, durability uint16, count uint32) (Bag, []uint16, error) {
	if IsTalismanTemplate(id) {
		if count == 0 || count > uint32(TalismanSlotCount) {
			return b, nil, fmt.Errorf("invalid talisman award")
		}
		ids := make([]uint32, count)
		for i := range ids {
			ids[i] = id
		}
		return b.AddTalismans(ids)
	}
	if id == 0 || slots[0] == 0 || slots[0] > slots[1] || count == 0 || count > uint32(slots[1]-slots[0]+1) {
		return b, nil, fmt.Errorf("invalid equipment award")
	}
	occupied := map[uint16]bool{}
	for _, i := range b.Items {
		occupied[i.Slot] = true
	}
	for _, i := range b.Equipment {
		occupied[i.Slot] = true
	}
	var available []uint16
	for n := uint32(slots[0]); n <= uint32(slots[1]) && len(available) < int(count); n++ {
		if !occupied[uint16(n)] {
			available = append(available, uint16(n))
		}
	}
	if len(available) != int(count) {
		return b, nil, fmt.Errorf("equipment bag is full")
	}
	b.Equipment = append([]BagEquipment(nil), b.Equipment...)
	for _, n := range available {
		b.Equipment = append(b.Equipment, BagEquipment{Slot: n, Template: id, Durability: durability})
	}
	return b, available, nil
}
