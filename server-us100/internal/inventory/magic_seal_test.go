package inventory

import (
	"dfolan/internal/game/protocol"
	"testing"
)

func TestEquipmentRowAndVaultMagicSealRoundTrip(t *testing.T) {
	eq := BagEquipment{
		Slot:       14,
		Template:   100310840,
		Durability: 35,
		MagicSeal: &MagicSealState{
			Options: []MagicSealOption{
				{ID: 100, Ratio1: 85, Ratio2: 92},
				{ID: 118, Ratio1: 70, Ratio2: 64},
			},
			RerollCount: 1,
		},
	}

	row := EquipmentRow(eq)
	if row[protocol.MagicSealOptionCountOffset] != 2 {
		t.Fatalf("option count = %d, want 2", row[protocol.MagicSealOptionCountOffset])
	}
	if row[protocol.MagicSealOptionIDsOffset] != 100 || row[protocol.MagicSealOptionIDsOffset+1] != 118 || row[protocol.MagicSealOptionIDsOffset+2] != 0 {
		t.Fatalf("option IDs = %v, want [100 118 0]", row[protocol.MagicSealOptionIDsOffset:protocol.MagicSealOptionIDsOffset+3])
	}
	if row[protocol.MagicSealOptionRatio1Offset] != 85 || row[protocol.MagicSealOptionRatio1Offset+1] != 70 {
		t.Fatalf("ratio1 = %v", row[protocol.MagicSealOptionRatio1Offset:protocol.MagicSealOptionRatio1Offset+3])
	}
	if row[protocol.MagicSealOptionRatio2Offset] != 92 || row[protocol.MagicSealOptionRatio2Offset+1] != 64 {
		t.Fatalf("ratio2 = %v", row[protocol.MagicSealOptionRatio2Offset:protocol.MagicSealOptionRatio2Offset+3])
	}
	if row[protocol.MagicSealRerollCountOffset] != 1 {
		t.Fatalf("reroll count = %d, want 1", row[protocol.MagicSealRerollCountOffset])
	}
	if row[protocol.MagicSealExtraIndexOffset] != protocol.MagicSealExtraNone {
		t.Fatalf("extra index = 0x%02x, want 0xff", row[protocol.MagicSealExtraIndexOffset])
	}

	// VaultItem store + retrieve round-trip preserves MagicSeal without aliasing.
	vi := vaultItemFromEquipment(3, eq)
	back := vi.toBagEquipment(19)
	if back.MagicSeal == nil || len(back.MagicSeal.Options) != 2 ||
		back.MagicSeal.Options[0] != eq.MagicSeal.Options[0] ||
		back.MagicSeal.Options[1] != eq.MagicSeal.Options[1] ||
		back.MagicSeal.RerollCount != 1 {
		t.Fatalf("vault round-trip mismatch: got=%+v want=%+v", back.MagicSeal, eq.MagicSeal)
	}
	back.MagicSeal.Options[0].ID = 99
	if eq.MagicSeal.Options[0].ID != 100 {
		t.Fatalf("vault round-trip aliased MagicSeal slice")
	}

	// Unsealed=false (nil MagicSeal) keeps row[0x3c..0x4b] completely zeroed.
	sealedRow := EquipmentRow(BagEquipment{Slot: 14, Template: 100310840})
	for off := protocol.MagicSealOptionCountOffset; off <= 0x4b; off++ {
		if sealedRow[off] != 0 {
			t.Fatalf("sealed row offset 0x%02x = 0x%02x, want 0", off, sealedRow[off])
		}
	}
}
