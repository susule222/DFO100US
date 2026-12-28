package inventory

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
)

//go:embed monster_cards.json.gz
var monsterCardsGZ []byte

// CardBindSphereKind identifies the compounding mode of a bind sphere item.
type CardBindSphereKind uint8

const (
	CardBindSphereStandard CardBindSphereKind = 1
	CardBindSphereSpecial  CardBindSphereKind = 2
)

// WeightedCard is one weighted outcome entry in [bind result info].
type WeightedCard struct {
	CardID uint32 `json:"c"`
	Weight uint32 `json:"w"`
}

// SpecialCardEntry is one outcome entry in [special card bind infos].
type SpecialCardEntry struct {
	CardID    uint32 `json:"c"`
	Weight    uint32 `json:"w"`
	GradeFlag uint8  `json:"g,omitempty"`
}

// MonsterCardBindPool represents a rarity pool from [bind result infos] or
// [bind shpere result infos] in etc/monstercardcontents.etc.
type MonsterCardBindPool struct {
	Rarity           byte           `json:"r"`
	UpgradeChancePct float64        `json:"u"`
	MaxCards         uint8          `json:"m"`
	Entries          []WeightedCard `json:"e"`
}

// MonsterCardSpecialPool represents a group from [special card bind infos].
type MonsterCardSpecialPool struct {
	GroupID       uint16             `json:"g"`
	RequiredCount uint8              `json:"n"`
	Entries       []SpecialCardEntry `json:"e"`
}

// MonsterCardMeta holds PVF metadata for one [item category] monster card stackable.
type MonsterCardMeta struct {
	ID                  uint32  `json:"id"`
	Rarity              byte    `json:"r,omitempty"`
	MaxUpgrade          byte    `json:"m,omitempty"`
	StackLimit          uint32  `json:"s,omitempty"`
	Uncompoundable      bool    `json:"nc,omitempty"`
	UpgradeConstPercent byte    `json:"ucp,omitempty"`
	FameKind            uint8   `json:"fk,omitempty"` // inventory.FameTableKind
	FameKeys            []int32 `json:"fv,omitempty"` // indexed by upgrade level 0..MaxUpgrade
	AddFame             []int32 `json:"af,omitempty"` // optional [add fame value] per upgrade level
}

// CardBindSphereMeta identifies a Card Bind Sphere or Special Card Compounder stackable.
type CardBindSphereMeta struct {
	ID      uint32             `json:"id"`
	Kind    CardBindSphereKind `json:"k"`
	GroupID uint16             `json:"g,omitempty"`
}

// MonsterCardCatalog is the complete embedded US100 PVF Monster Card dataset.
type MonsterCardCatalog struct {
	Source               string                            `json:"source"`
	UpgradeRates         map[byte][5]uint8                 `json:"upgrade_rates"`
	StandardBindPools    map[byte]MonsterCardBindPool      `json:"standard_bind_pools"`
	BindSpherePools      map[byte]MonsterCardBindPool      `json:"bind_sphere_pools"`
	BindSphereUpgradePct map[uint8]uint32                  `json:"bind_sphere_upgrade_pct"`
	SpecialBindPools     map[uint16]MonsterCardSpecialPool `json:"special_bind_pools"`
	Cards                map[uint32]MonsterCardMeta        `json:"cards"`
	BindSpheres          map[uint32]CardBindSphereMeta     `json:"bind_spheres,omitempty"`
}

// SaveMonsterCardCatalog writes a gzip-compressed MonsterCardCatalog JSON file.
func SaveMonsterCardCatalog(path string, c *MonsterCardCatalog) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(gz).Encode(c); err != nil {
		gz.Close()
		return err
	}
	return gz.Close()
}

var (
	monsterCardsOnce sync.Once
	monsterCardsData *MonsterCardCatalog
)

func loadMonsterCardCatalog() *MonsterCardCatalog {
	monsterCardsOnce.Do(func() {
		if len(monsterCardsGZ) == 0 {
			monsterCardsData = &MonsterCardCatalog{}
			return
		}
		gz, err := gzip.NewReader(bytes.NewReader(monsterCardsGZ))
		if err != nil {
			monsterCardsData = &MonsterCardCatalog{}
			return
		}
		defer gz.Close()
		var cat MonsterCardCatalog
		if err := json.NewDecoder(gz).Decode(&cat); err != nil {
			monsterCardsData = &MonsterCardCatalog{}
			return
		}
		monsterCardsData = &cat
	})
	return monsterCardsData
}

// MonsterCardCatalogStats returns counts for diagnostics and tests.
func MonsterCardCatalogStats() (cards, upgradeRates, stdPools, spherePools, specialPools, spheres int) {
	cat := loadMonsterCardCatalog()
	return len(cat.Cards), len(cat.UpgradeRates), len(cat.StandardBindPools), len(cat.BindSpherePools), len(cat.SpecialBindPools), len(cat.BindSpheres)
}

// LookupMonsterCard returns PVF metadata for a Monster Card template ID.
func LookupMonsterCard(id uint32) (MonsterCardMeta, bool) {
	if id == 0 {
		return MonsterCardMeta{}, false
	}
	cat := loadMonsterCardCatalog()
	m, ok := cat.Cards[id]
	return m, ok
}

// MonsterCardUpgradeRate returns the PVF upgrade success percentage (0..100)
// for a given card rarity and fodder count (1..5). Returns 0 if invalid.
func MonsterCardUpgradeRate(rarity byte, fodderCount int) byte {
	if fodderCount < 1 || fodderCount > 5 {
		return 0
	}
	cat := loadMonsterCardCatalog()
	row, ok := cat.UpgradeRates[rarity]
	if !ok {
		return 0
	}
	return row[fodderCount-1]
}

// MonsterCardBindSpec returns the compound pool for a given rarity.
func MonsterCardBindSpec(rarity byte, isBindSphere bool) (MonsterCardBindPool, bool) {
	cat := loadMonsterCardCatalog()
	if isBindSphere {
		p, ok := cat.BindSpherePools[rarity]
		return p, ok
	}
	p, ok := cat.StandardBindPools[rarity]
	return p, ok
}

// MonsterCardSpecialBindSpec returns a [special card bind infos] pool by group ID.
func MonsterCardSpecialBindSpec(groupID uint16) (MonsterCardSpecialPool, bool) {
	cat := loadMonsterCardCatalog()
	p, ok := cat.SpecialBindPools[groupID]
	return p, ok
}

// LookupCardBindSphere returns bind sphere metadata for a compounder stackable ID.
func LookupCardBindSphere(id uint32) (CardBindSphereMeta, bool) {
	if id == 0 {
		return CardBindSphereMeta{}, false
	}
	cat := loadMonsterCardCatalog()
	m, ok := cat.BindSpheres[id]
	return m, ok
}

// BindSphereUpgradeBonusPct returns the upgrade multiplier percentage from
// [bind shpere upgrade info] (e.g. 200 for 3/4/5 cards -> 2.0x).
func BindSphereUpgradeBonusPct(cardCount int) uint32 {
	if cardCount < 0 || cardCount > 255 {
		return 100
	}
	cat := loadMonsterCardCatalog()
	if v, ok := cat.BindSphereUpgradePct[uint8(cardCount)]; ok && v > 0 {
		return v
	}
	return 100
}

func pickWeightedCard(entries []WeightedCard, randIntn func(int) int) (uint32, bool) {
	var total uint64
	for _, e := range entries {
		w := uint64(e.Weight)
		if w == 0 {
			w = 1
		}
		total += w
	}
	if total == 0 || len(entries) == 0 {
		return 0, false
	}
	var pick uint64
	if total <= uint64(1<<31-1) {
		pick = uint64(randIntn(int(total)))
	} else {
		pick = uint64(randIntn(1<<30)) % total
	}
	var acc uint64
	for _, e := range entries {
		w := uint64(e.Weight)
		if w == 0 {
			w = 1
		}
		acc += w
		if pick < acc {
			return e.CardID, true
		}
	}
	return entries[len(entries)-1].CardID, true
}

func pickWeightedSpecialCard(entries []SpecialCardEntry, randIntn func(int) int) (SpecialCardEntry, bool) {
	var total uint64
	for _, e := range entries {
		w := uint64(e.Weight)
		if w == 0 {
			w = 1
		}
		total += w
	}
	if total == 0 || len(entries) == 0 {
		return SpecialCardEntry{}, false
	}
	var pick uint64
	if total <= uint64(1<<31-1) {
		pick = uint64(randIntn(int(total)))
	} else {
		pick = uint64(randIntn(1<<30)) % total
	}
	var acc uint64
	for _, e := range entries {
		w := uint64(e.Weight)
		if w == 0 {
			w = 1
		}
		acc += w
		if pick < acc {
			return e, true
		}
	}
	return entries[len(entries)-1], true
}

// RollMonsterCardCompound rolls the result card for standard Abello compound
// (bindSphere == nil), Card Bind Sphere compound, or Special Card Bind.
func RollMonsterCardCompound(
	rarity byte,
	cardCount int,
	bindSphere *CardBindSphereMeta,
	randFloat func() float64,
	randIntn func(int) int,
) (resultID uint32, upgradedRarity bool, err error) {
	if randFloat == nil || randIntn == nil {
		return 0, false, fmt.Errorf("missing random generators")
	}
	if bindSphere != nil && bindSphere.Kind == CardBindSphereSpecial {
		grp := bindSphere.GroupID
		if grp == 0 {
			grp = 1
		}
		pool, ok := MonsterCardSpecialBindSpec(grp)
		if !ok || len(pool.Entries) == 0 {
			return 0, false, fmt.Errorf("special card bind pool %d unavailable", grp)
		}
		if pool.RequiredCount > 0 && cardCount != int(pool.RequiredCount) {
			return 0, false, fmt.Errorf("special card bind requires %d cards, got %d", pool.RequiredCount, cardCount)
		}
		entry, ok := pickWeightedSpecialCard(pool.Entries, randIntn)
		if !ok || entry.CardID == 0 {
			return 0, false, fmt.Errorf("failed to draw special bind card")
		}
		meta, _ := LookupMonsterCard(entry.CardID)
		return entry.CardID, entry.GradeFlag > 0 || meta.Rarity >= 6, nil
	}

	isSphere := bindSphere != nil
	pool, ok := MonsterCardBindSpec(rarity, isSphere)
	if !ok || len(pool.Entries) == 0 {
		return 0, false, fmt.Errorf("no card bind pool for rarity %d (sphere=%v)", rarity, isSphere)
	}
	if cardCount < 2 || cardCount > int(pool.MaxCards) {
		return 0, false, fmt.Errorf("invalid card count %d for rarity %d (max %d)", cardCount, rarity, pool.MaxCards)
	}

	chance := pool.UpgradeChancePct * float64(cardCount-1)
	if isSphere {
		bonus := float64(BindSphereUpgradeBonusPct(cardCount)) / 100.0
		chance *= bonus
	}
	if chance > 100.0 {
		chance = 100.0
	}
	if rarity < 3 && chance > 0 && randFloat()*100.0 < chance {
		if nextPool, nok := MonsterCardBindSpec(rarity+1, isSphere); nok && len(nextPool.Entries) > 0 {
			if cid, pok := pickWeightedCard(nextPool.Entries, randIntn); pok && cid != 0 {
				return cid, true, nil
			}
		}
	}
	cid, ok := pickWeightedCard(pool.Entries, randIntn)
	if !ok || cid == 0 {
		return 0, false, fmt.Errorf("failed to draw compound card for rarity %d", rarity)
	}
	if rarity == 3 {
		if meta, mok := LookupMonsterCard(cid); mok && meta.Rarity >= 6 {
			return cid, true, nil
		}
	}
	return cid, false, nil
}

// SortedCardIDs returns all cataloged Monster Card IDs in ascending order (for tests/diagnostics).
func SortedCardIDs() []uint32 {
	cat := loadMonsterCardCatalog()
	ids := make([]uint32, 0, len(cat.Cards))
	for id := range cat.Cards {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
