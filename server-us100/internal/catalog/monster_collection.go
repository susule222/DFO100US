package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MonsterCollectionCatalog holds PVF-backed data from
// contents/2022/110levelextensionsystem/monstercollection/*.cos.
type MonsterCollectionCatalog struct {
	Source      string                   `json:"source"`
	Groups      []MonsterCollectionGroup `json:"groups"`
	Collections []MonsterCollectionEntry `json:"collections"`
	Pieces      []MonsterCollectionPiece `json:"pieces"`

	groupByNo        map[uint32]*MonsterCollectionGroup
	collByNo         map[uint32]*MonsterCollectionEntry
	pieceByNo        map[uint32]*MonsterCollectionPiece
	pieceByCollGrade map[uint64]*MonsterCollectionPiece
	pieceByStackable map[uint32]*MonsterCollectionPiece
	collByMonster    map[uint32]*MonsterCollectionEntry
	collsByTag       map[string][]*MonsterCollectionEntry
	orderedGroupNos  []uint32
	orderedCollNos   []uint32
}

// MonsterCollectionGroup corresponds to a [group] block in group.cos plus its
// 3 milestone rewards from rewards.cos.
type MonsterCollectionGroup struct {
	No            uint32                        `json:"no"`
	CategoryIndex uint32                        `json:"category_index"`
	TitleKey      string                        `json:"title_key,omitempty"`
	AreaKey       string                        `json:"area_key,omitempty"`
	CollectionNos []uint32                      `json:"collection_nos"`
	RewardNo      uint32                        `json:"reward_no"`
	Rewards       []MonsterCollectionRewardTier `json:"rewards"`
}

// MonsterCollectionRewardTier is one star-milestone reward in rewards.cos.
// Reward indices in DFO.exe wire packets (CMD 2023, NOTI 2209/2210) are 1-based.
type MonsterCollectionRewardTier struct {
	Index         uint16 `json:"index"` // 1-based: 1, 2, 3
	RequiredStars uint32 `json:"required_stars"`
	ItemID        uint32 `json:"item_id"`
	Count         uint32 `json:"count"`
}

// MonsterCollectionEntry corresponds to a [collection] block in monster.cos.
type MonsterCollectionEntry struct {
	No         uint32                      `json:"no"`
	GroupNo    uint32                      `json:"group_no"`
	Tag        string                      `json:"tag"` // normal, named, pseudoBoss, boss
	Grades     []MonsterCollectionGradeReq `json:"grades"`
	Monsters   []uint32                    `json:"monsters"`
	Dungeons   []uint32                    `json:"dungeons"`
	DropItemNo uint32                      `json:"drop_item_no,omitempty"`
}

// MonsterCollectionGradeReq represents one row of [grades] in monster.cos:
// (CurGrade, PieceNo, RequiredCount).
type MonsterCollectionGradeReq struct {
	CurGrade      uint32 `json:"cur_grade"`
	PieceNo       uint32 `json:"piece_no"`
	RequiredCount uint32 `json:"required_count"`
}

// MonsterCollectionPiece corresponds to a [piece] block in pieces.cos.
type MonsterCollectionPiece struct {
	No                   uint32   `json:"no"`
	Grade                uint32   `json:"grade"` // 1..5
	CollectionNo         uint32   `json:"collection_no"`
	LinkedStackables     []uint32 `json:"linked_stackables,omitempty"`
	RefineRewardItems    []uint32 `json:"refine_reward_items,omitempty"`
	RefineReturnCostRate uint32   `json:"refine_return_cost_rate,omitempty"`
	RefineCost           uint32   `json:"refine_cost,omitempty"`
	DecomposeReturnRate  uint32   `json:"decompose_return_rate,omitempty"`
	DecomposeCost        uint32   `json:"decompose_cost,omitempty"`
	InvenSlotIndex       uint32   `json:"inven_slot_index,omitempty"`
}

func collGradeKey(collNo, grade uint32) uint64 {
	return uint64(collNo)<<32 | uint64(grade)
}

// LoadMonsterCollectionCatalog loads and indexes monster_collection.generated.json.
func LoadMonsterCollectionCatalog(path string) (*MonsterCollectionCatalog, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cat MonsterCollectionCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("parse monster collection catalog %s: %w", path, err)
	}
	cat.BuildMonsterCollectionIndex()
	return &cat, nil
}

// LoadMonsterCollectionCatalogBestEffort resolves monster_collection.generated.json
// next to questsPath or under configs/us100/, returning nil if unavailable.
func LoadMonsterCollectionCatalogBestEffort(questsPath string) *MonsterCollectionCatalog {
	candidates := []string{}
	if questsPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(questsPath), "monster_collection.generated.json"))
	}
	candidates = append(candidates,
		filepath.Join("configs", "us100", "monster_collection.generated.json"),
		filepath.Join("server-us100", "configs", "us100", "monster_collection.generated.json"),
	)
	for _, p := range candidates {
		if cat, err := LoadMonsterCollectionCatalog(p); err == nil {
			return cat
		}
	}
	return nil
}

// BuildMonsterCollectionIndex populates all lookup maps on the catalog.
func (c *MonsterCollectionCatalog) BuildMonsterCollectionIndex() {
	if c == nil {
		return
	}
	c.groupByNo = make(map[uint32]*MonsterCollectionGroup, len(c.Groups))
	c.orderedGroupNos = make([]uint32, 0, len(c.Groups))
	for i := range c.Groups {
		g := &c.Groups[i]
		c.groupByNo[g.No] = g
		c.orderedGroupNos = append(c.orderedGroupNos, g.No)
	}
	sort.Slice(c.orderedGroupNos, func(i, j int) bool { return c.orderedGroupNos[i] < c.orderedGroupNos[j] })

	c.collByNo = make(map[uint32]*MonsterCollectionEntry, len(c.Collections))
	c.collByMonster = make(map[uint32]*MonsterCollectionEntry, len(c.Collections)*4)
	c.collsByTag = make(map[string][]*MonsterCollectionEntry, 4)
	c.orderedCollNos = make([]uint32, 0, len(c.Collections))
	for i := range c.Collections {
		e := &c.Collections[i]
		c.collByNo[e.No] = e
		c.orderedCollNos = append(c.orderedCollNos, e.No)
		for _, m := range e.Monsters {
			if m > 0 {
				if _, exists := c.collByMonster[m]; !exists {
					c.collByMonster[m] = e
				}
			}
		}
		tag := strings.ToLower(strings.TrimSpace(e.Tag))
		c.collsByTag[tag] = append(c.collsByTag[tag], e)
	}
	sort.Slice(c.orderedCollNos, func(i, j int) bool { return c.orderedCollNos[i] < c.orderedCollNos[j] })

	c.pieceByNo = make(map[uint32]*MonsterCollectionPiece, len(c.Pieces))
	c.pieceByCollGrade = make(map[uint64]*MonsterCollectionPiece, len(c.Pieces))
	c.pieceByStackable = make(map[uint32]*MonsterCollectionPiece, len(c.Pieces)*2)
	for i := range c.Pieces {
		p := &c.Pieces[i]
		c.pieceByNo[p.No] = p
		c.pieceByCollGrade[collGradeKey(p.CollectionNo, p.Grade)] = p
		for _, itemID := range p.LinkedStackables {
			if itemID > 0 {
				if _, exists := c.pieceByStackable[itemID]; !exists {
					c.pieceByStackable[itemID] = p
				}
			}
		}
	}
}

func (c *MonsterCollectionCatalog) ensureIndex() {
	if c != nil && c.collByNo == nil {
		c.BuildMonsterCollectionIndex()
	}
}

func (c *MonsterCollectionCatalog) GroupByNo(groupNo uint32) (*MonsterCollectionGroup, bool) {
	if c == nil {
		return nil, false
	}
	c.ensureIndex()
	g, ok := c.groupByNo[groupNo]
	return g, ok
}

func (c *MonsterCollectionCatalog) CollectionByNo(collNo uint32) (*MonsterCollectionEntry, bool) {
	if c == nil {
		return nil, false
	}
	c.ensureIndex()
	e, ok := c.collByNo[collNo]
	return e, ok
}

func (c *MonsterCollectionCatalog) PieceByNo(pieceNo uint32) (*MonsterCollectionPiece, bool) {
	if c == nil {
		return nil, false
	}
	c.ensureIndex()
	p, ok := c.pieceByNo[pieceNo]
	return p, ok
}

func (c *MonsterCollectionCatalog) PieceByCollectionGrade(collNo, grade uint32) (*MonsterCollectionPiece, bool) {
	if c == nil {
		return nil, false
	}
	c.ensureIndex()
	p, ok := c.pieceByCollGrade[collGradeKey(collNo, grade)]
	return p, ok
}

func (c *MonsterCollectionCatalog) PieceByStackable(itemID uint32) (*MonsterCollectionPiece, bool) {
	if c == nil || itemID == 0 {
		return nil, false
	}
	c.ensureIndex()
	p, ok := c.pieceByStackable[itemID]
	return p, ok
}

func (c *MonsterCollectionCatalog) CollectionByMonster(monsterTemplate uint32) (*MonsterCollectionEntry, bool) {
	if c == nil || monsterTemplate == 0 {
		return nil, false
	}
	c.ensureIndex()
	e, ok := c.collByMonster[monsterTemplate]
	return e, ok
}

func (c *MonsterCollectionCatalog) CollectionsByTag(tag string) []*MonsterCollectionEntry {
	if c == nil {
		return nil
	}
	c.ensureIndex()
	return c.collsByTag[strings.ToLower(strings.TrimSpace(tag))]
}

func (c *MonsterCollectionCatalog) OrderedGroupNos() []uint32 {
	if c == nil {
		return nil
	}
	c.ensureIndex()
	return c.orderedGroupNos
}

func (c *MonsterCollectionCatalog) OrderedCollectionNos() []uint32 {
	if c == nil {
		return nil
	}
	c.ensureIndex()
	return c.orderedCollNos
}

// GradeReq returns the piece requirement to upgrade from curGrade to curGrade+1.
func (e *MonsterCollectionEntry) GradeReq(curGrade uint32) (MonsterCollectionGradeReq, bool) {
	if e == nil {
		return MonsterCollectionGradeReq{}, false
	}
	for _, gr := range e.Grades {
		if gr.CurGrade == curGrade {
			if gr.PieceNo == 0 || gr.RequiredCount == 0 {
				return gr, false
			}
			return gr, true
		}
	}
	return MonsterCollectionGradeReq{}, false
}

// MaxGrade returns the highest upgradeable star grade (typically 5).
func (e *MonsterCollectionEntry) MaxGrade() uint32 {
	if e == nil {
		return 0
	}
	var maxG uint32
	for _, gr := range e.Grades {
		if gr.CurGrade > maxG {
			maxG = gr.CurGrade
		}
	}
	return maxG
}

// RewardByIndex returns the 1-based milestone reward tier (1, 2, or 3).
func (g *MonsterCollectionGroup) RewardByIndex(rewardIndex uint32) (MonsterCollectionRewardTier, bool) {
	if g == nil || rewardIndex == 0 {
		return MonsterCollectionRewardTier{}, false
	}
	for _, r := range g.Rewards {
		if uint32(r.Index) == rewardIndex {
			return r, true
		}
	}
	return MonsterCollectionRewardTier{}, false
}

// MonsterCollectionStackableCount returns how many unique linked stackables are indexed.
func (c *MonsterCollectionCatalog) MonsterCollectionStackableCount() int {
	if c == nil {
		return 0
	}
	c.ensureIndex()
	return len(c.pieceByStackable)
}
