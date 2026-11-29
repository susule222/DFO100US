package main

import (
	"bytes"
	"compress/gzip"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

//go:embed disjoint_us100.json.gz
var disjointCatalogGZ []byte

type disjointCatalog struct {
	Source string               `json:"source"`
	Items  map[uint32][3]uint16 `json:"items"`
}

var (
	disjointCatalogOnce sync.Once
	disjointCatalogData *disjointCatalog
)

func loadDisjointCatalog() *disjointCatalog {
	disjointCatalogOnce.Do(func() {
		r, err := gzip.NewReader(bytes.NewReader(disjointCatalogGZ))
		if err != nil {
			panic(fmt.Errorf("open disjoint_us100.json.gz: %w", err))
		}
		defer r.Close()
		var cat disjointCatalog
		if err := json.NewDecoder(r).Decode(&cat); err != nil {
			panic(fmt.Errorf("decode disjoint_us100.json.gz: %w", err))
		}
		disjointCatalogData = &cat
	})
	return disjointCatalogData
}

func lookupDisjointMeta(template uint32) (inventory.DisjointEquipmentMeta, bool) {
	cat := loadDisjointCatalog()
	if cat == nil || template == 0 {
		return inventory.DisjointEquipmentMeta{}, false
	}
	v, ok := cat.Items[template]
	if !ok {
		return inventory.DisjointEquipmentMeta{}, false
	}
	return inventory.DisjointEquipmentMeta{
		Rarity:      int32(v[0]),
		Level:       uint32(v[1]),
		ExcludeSoul: v[2]&1 != 0,
		Impossible:  v[2]&2 != 0,
	}, true
}

func space0RestorePayload(store *storage.Store, accountID int64, bag inventory.Bag) ([]byte, error) {
	var totals map[uint32]uint32
	if store != nil && accountID != 0 {
		if mats, err := store.AccountMaterials(accountID); err == nil {
			totals = mats
		}
	}
	rows := inventory.MergeAccountCubeSoulRows(bag.Rows(), totals)
	return protocol.US224InventoryRestoreWithExpansion(bag.ExpandedSlots, rows)
}

func filterEpicPieceMaterials(totals map[uint32]uint32) map[uint32]uint32 {
	if len(totals) == 0 {
		return nil
	}
	out := make(map[uint32]uint32)
	for tpl, amt := range totals {
		if tpl != 0 && amt > 0 && !inventory.IsAccountCubeOrSoul(tpl) {
			out[tpl] = amt
		}
	}
	return out
}
