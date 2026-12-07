package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// TitleBookCatalog holds all 5 Title Book tabs from etc/titlebook.etc enriched
// with [title] quest metadata from quests.generated.json.
type TitleBookCatalog struct {
	Source    string                              `json:"source"`
	Tabs      []TitleBookTab                      `json:"tabs"`
	ByQuest   map[uint32]*TitleBookEntry          `json:"-"`
	ByTabSlot map[byte]map[uint16]*TitleBookEntry `json:"-"`
	ByItem    map[uint32]*TitleBookEntry          `json:"-"`
	// QuestOrder holds all unique quest IDs > 0 in ascending order.
	QuestOrder []uint32 `json:"-"`
}

type TitleBookTab struct {
	Tab      byte             `json:"tab"`
	Name     string           `json:"name"`
	MaxSlots uint16           `json:"max_slots"`
	Entries  []TitleBookEntry `json:"entries"`
}

type TitleBookEntry struct {
	Tab           byte     `json:"-"`
	Slot          uint16   `json:"slot"`
	Flag          int      `json:"flag"`
	QuestID       uint32   `json:"quest_id"`
	Items         []uint32 `json:"items,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	SubType       int      `json:"sub_type,omitempty"`
	CheckCount    uint16   `json:"check_count,omitempty"`
	MinLevel      uint16   `json:"min_level,omitempty"`
	ObjectiveInts []int32  `json:"objective_ints,omitempty"`
	RewardItem    uint32   `json:"reward_item,omitempty"`
}

// TargetCount returns the initial remaining progress count for NOTI 345 / CMD 409.
// Quests with an explicit PVF [check count] require that count; all others are single-shot (1).
func (e *TitleBookEntry) TargetCount() uint16 {
	if e != nil && e.CheckCount > 0 {
		return e.CheckCount
	}
	return 1
}

// PrimaryItemID returns the primary title equipment template awarded when unlocking this entry.
func (e *TitleBookEntry) PrimaryItemID() uint32 {
	if e == nil {
		return 0
	}
	if e.RewardItem > 0 {
		return e.RewardItem
	}
	for _, id := range e.Items {
		if id > 0 {
			return id
		}
	}
	return 0
}

// AcceptsItem reports whether templateID is valid for this Title Book slot.
func (e *TitleBookEntry) AcceptsItem(templateID uint32) bool {
	if e == nil || templateID == 0 {
		return false
	}
	if e.RewardItem == templateID {
		return true
	}
	for _, id := range e.Items {
		if id == templateID {
			return true
		}
	}
	return false
}

// LoadTitleBookCatalog loads and indexes a generated Title Book JSON catalog.
func LoadTitleBookCatalog(path string) (*TitleBookCatalog, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Source string `json:"source"`
		Tabs   []struct {
			Tab      byte   `json:"tab"`
			Name     string `json:"name"`
			MaxSlots uint16 `json:"max_slots"`
			Entries  []struct {
				Slot          uint16  `json:"slot"`
				Flag          int     `json:"flag"`
				QuestID       int32   `json:"quest_id"`
				Items         []int32 `json:"items,omitempty"`
				Kind          string  `json:"kind,omitempty"`
				SubType       int     `json:"sub_type,omitempty"`
				CheckCount    uint16  `json:"check_count,omitempty"`
				MinLevel      uint16  `json:"min_level,omitempty"`
				ObjectiveInts []int32 `json:"objective_ints,omitempty"`
				RewardItem    int32   `json:"reward_item,omitempty"`
			} `json:"entries"`
		} `json:"tabs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	cat := TitleBookCatalog{
		Source: doc.Source,
		Tabs:   make([]TitleBookTab, 0, len(doc.Tabs)),
	}
	for _, dt := range doc.Tabs {
		tab := TitleBookTab{
			Tab:      dt.Tab,
			Name:     dt.Name,
			MaxSlots: dt.MaxSlots,
			Entries:  make([]TitleBookEntry, 0, len(dt.Entries)),
		}
		for _, de := range dt.Entries {
			var qid uint32
			if de.QuestID > 0 {
				qid = uint32(de.QuestID)
			}
			var items []uint32
			for _, id := range de.Items {
				if id > 0 {
					items = append(items, uint32(id))
				}
			}
			var rewardItem uint32
			if de.RewardItem > 0 {
				rewardItem = uint32(de.RewardItem)
			}
			tab.Entries = append(tab.Entries, TitleBookEntry{
				Slot:          de.Slot,
				Flag:          de.Flag,
				QuestID:       qid,
				Items:         items,
				Kind:          de.Kind,
				SubType:       de.SubType,
				CheckCount:    de.CheckCount,
				MinLevel:      de.MinLevel,
				ObjectiveInts: de.ObjectiveInts,
				RewardItem:    rewardItem,
			})
		}
		cat.Tabs = append(cat.Tabs, tab)
	}
	if len(cat.Tabs) == 0 {
		return nil, fmt.Errorf("titlebook catalog %q has no tabs", path)
	}
	cat.index()
	return &cat, nil
}

// LoadTitleBookCatalogBestEffort resolves titlebook.generated.json next to questsPath
// or under configs/us100/titlebook.generated.json, returning nil if unavailable.
func LoadTitleBookCatalogBestEffort(questsPath string) *TitleBookCatalog {
	candidates := []string{}
	if questsPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(questsPath), "titlebook.generated.json"))
	}
	candidates = append(candidates,
		filepath.Join("configs", "us100", "titlebook.generated.json"),
		filepath.Join("server-us100", "configs", "us100", "titlebook.generated.json"),
	)
	for _, p := range candidates {
		if cat, err := LoadTitleBookCatalog(p); err == nil {
			return cat
		}
	}
	return nil
}

func (c *TitleBookCatalog) index() {
	c.ByQuest = map[uint32]*TitleBookEntry{}
	c.ByTabSlot = map[byte]map[uint16]*TitleBookEntry{}
	c.ByItem = map[uint32]*TitleBookEntry{}
	c.QuestOrder = nil
	seenQuests := map[uint32]struct{}{}
	for ti := range c.Tabs {
		tab := &c.Tabs[ti]
		if c.ByTabSlot[tab.Tab] == nil {
			c.ByTabSlot[tab.Tab] = map[uint16]*TitleBookEntry{}
		}
		for ei := range tab.Entries {
			entry := &tab.Entries[ei]
			entry.Tab = tab.Tab
			c.ByTabSlot[tab.Tab][entry.Slot] = entry
			if entry.QuestID > 0 {
				if _, exists := c.ByQuest[entry.QuestID]; !exists {
					c.ByQuest[entry.QuestID] = entry
				}
				if _, seen := seenQuests[entry.QuestID]; !seen {
					seenQuests[entry.QuestID] = struct{}{}
					c.QuestOrder = append(c.QuestOrder, entry.QuestID)
				}
			}
			for _, itemID := range entry.Items {
				if itemID > 0 {
					if _, exists := c.ByItem[itemID]; !exists {
						c.ByItem[itemID] = entry
					}
				}
			}
			if entry.RewardItem > 0 {
				if _, exists := c.ByItem[entry.RewardItem]; !exists {
					c.ByItem[entry.RewardItem] = entry
				}
			}
		}
	}
	sort.Slice(c.QuestOrder, func(i, j int) bool { return c.QuestOrder[i] < c.QuestOrder[j] })
}
