package catalog

import "testing"

func TestLoadEpicPieceCatalog(t *testing.T) {
	cat, err := LoadEpicPieceCatalog("../../configs/us100/epicpiece.generated.json")
	if err != nil {
		t.Fatalf("LoadEpicPieceCatalog: %v", err)
	}
	if len(cat.Pieces) != 1334 {
		t.Fatalf("pieces=%d want 1334", len(cat.Pieces))
	}
	if len(cat.Recipes) != 1334 {
		t.Fatalf("recipes=%d want 1334", len(cat.Recipes))
	}
	if len(cat.AllPieces) != 1334 {
		t.Fatalf("AllPieces=%d want 1334", len(cat.AllPieces))
	}

	pid, ok := cat.PieceForEpic(450004)
	if !ok || pid != 10300000 {
		t.Fatalf("PieceForEpic(450004) = (%d, %v), want (10300000, true)", pid, ok)
	}
	eid, ok := cat.EpicForPiece(10300000)
	if !ok || eid != 450004 {
		t.Fatalf("EpicForPiece(10300000) = (%d, %v), want (450004, true)", eid, ok)
	}
	if !cat.IsEpicPiece(10300000) {
		t.Fatal("expected IsEpicPiece(10300000) == true")
	}
	if cat.IsEpicPiece(10099775) {
		t.Fatal("Legendary Soul must not be classified as Epic Piece")
	}

	recipe, ok := cat.RecipeForEpic(450004)
	if !ok || len(recipe.Materials) != 3 {
		t.Fatalf("RecipeForEpic(450004) = (%+v, %v)", recipe, ok)
	}
	want := map[uint32]uint32{10300000: 1000, 10099775: 12, 10158124: 12}
	for _, m := range recipe.Materials {
		if want[m.ID] != m.Amount {
			t.Fatalf("material %d amount=%d want %d", m.ID, m.Amount, want[m.ID])
		}
	}

	var nilCat *EpicPieceCatalog
	if nilCat.IsEpicPiece(10300000) {
		t.Fatal("nil catalog IsEpicPiece should be false")
	}
}
