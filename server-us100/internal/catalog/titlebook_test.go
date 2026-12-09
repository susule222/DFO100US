package catalog

import (
	"path/filepath"
	"testing"
)

func TestLoadTitleBookCatalogUS100(t *testing.T) {
	path := filepath.Join("..", "..", "configs", "us100", "titlebook.generated.json")
	cat, err := LoadTitleBookCatalog(path)
	if err != nil {
		t.Fatalf("LoadTitleBookCatalog(%q): %v", path, err)
	}
	if len(cat.Tabs) != 5 {
		t.Fatalf("tabs len = %d, want 5", len(cat.Tabs))
	}
	if len(cat.QuestOrder) != 264 {
		t.Fatalf("QuestOrder len = %d, want 264", len(cat.QuestOrder))
	}
	e := cat.ByQuest[6532]
	if e == nil {
		t.Fatalf("missing quest 6532 in ByQuest")
	}
	if e.Tab != 1 || e.Slot != 0 || e.PrimaryItemID() != 26648 || e.TargetCount() != 10000 || e.Kind != "[use item]" {
		t.Fatalf("unexpected quest 6532 entry: %+v", *e)
	}
	if byItem := cat.ByItem[26648]; byItem != e {
		t.Fatalf("ByItem[26648] = %v, want quest 6532 entry", byItem)
	}
	if single := cat.ByQuest[6501]; single == nil || single.TargetCount() != 1 || single.Kind != "[clear quest]" {
		t.Fatalf("unexpected quest 6501 entry: %+v", single)
	}
}
