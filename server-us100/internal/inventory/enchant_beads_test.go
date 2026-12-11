package inventory

import (
	"encoding/binary"
	"testing"

	"dfolan/internal/game/protocol"
)

func TestEnchantBeadLookupAndResolution(t *testing.T) {
	// Single-card bead: 10327785 -> 10327792
	if !IsEnchantBeadTemplate(10327785) {
		t.Fatal("10327785 should be recognized as an enchant bead")
	}
	if !IsMonsterCardTemplate(10327792) {
		t.Fatal("10327792 should be recognized as a monster card")
	}
	card, ok := ResolveBeadEnchantCard(10327785, 0, 0)
	if !ok || card != 10327792 {
		t.Fatalf("ResolveBeadEnchantCard(10327785) = (%d, %v), want (10327792, true)", card, ok)
	}

	// Single-card bead: 2600295 -> 3601
	card2, ok := ResolveBeadEnchantCard(2600295, 0, 0)
	if !ok || card2 != 3601 {
		t.Fatalf("ResolveBeadEnchantCard(2600295) = (%d, %v), want (3601, true)", card2, ok)
	}

	// Multi-card selectable bead: 10096030 contains 10096033..10096046
	cardSel, ok := ResolveBeadEnchantCard(10096030, 10096040, 0)
	if !ok || cardSel != 10096040 {
		t.Fatalf("ResolveBeadEnchantCard(10096030, selected=10096040) = (%d, %v), want (10096040, true)", cardSel, ok)
	}
	cardAuto, ok := ResolveBeadEnchantCard(10096030, 0, 7)
	if !ok || cardAuto < 10096033 || cardAuto > 10096046 {
		t.Fatalf("ResolveBeadEnchantCard(10096030, auto) = (%d, %v), want in [10096033..10096046]", cardAuto, ok)
	}

	// Drop-prob bead: 10158322 ([monster card id drop prob])
	cardProb, ok := ResolveBeadEnchantCard(10158322, 0, 123)
	if !ok || cardProb == 0 {
		t.Fatalf("ResolveBeadEnchantCard(10158322) = (%d, %v), want valid card", cardProb, ok)
	}

	// Non-bead, non-card item should be rejected
	if _, ok := ResolveBeadEnchantCard(1, 0, 0); ok {
		t.Fatal("Life Token (1) should not resolve as an enchant bead")
	}
}

func TestEquipmentRowEncodesEnchantAndFlagGems(t *testing.T) {
	eq := BagEquipment{
		Slot:           14,
		Template:       100331339,
		Durability:     35,
		EnchantCard:    10327792,
		EnchantUpgrade: 2,
		FlagGems:       [protocol.FlagGemSocketCount]uint32{90000, 90010, 0, 94209},
	}
	row := EquipmentRow(eq)
	if got := binary.LittleEndian.Uint32(row[protocol.EnchantCardRowOffset:]); got != 10327792 {
		t.Fatalf("row[+0x0e] EnchantCard = %d, want 10327792", got)
	}
	if got := row[protocol.EnchantUpgradeRowOffset]; got != 2 {
		t.Fatalf("row[+0x12] EnchantUpgrade = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint16(row[protocol.FlagGemsRowOffset:]); got != 1 {
		t.Fatalf("row[+0x5a] gem0 = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(row[protocol.FlagGemsRowOffset+2:]); got != 11 {
		t.Fatalf("row[+0x5c] gem1 = %d, want 11", got)
	}
	if got := binary.LittleEndian.Uint16(row[protocol.FlagGemsRowOffset+4:]); got != 0 {
		t.Fatalf("row[+0x5e] gem2 = %d, want 0", got)
	}
	if got := binary.LittleEndian.Uint16(row[protocol.FlagGemsRowOffset+6:]); got != 4210 {
		t.Fatalf("row[+0x60] gem3 = %d, want 4210", got)
	}
}

func TestVaultItemPreservesEnchantAndFlagGems(t *testing.T) {
	orig := BagEquipment{
		Slot:           14,
		Template:       100331339,
		Durability:     35,
		Upgrade:          12,
		SeparateUpgrade:  8,
		SafeUpgradeBonus: 5000,
		EnchantCard:      10327792,
		EnchantUpgrade: 2,
		AmplifyType:    1,
		AmplifyValue:   45,
		FlagGems:       [protocol.FlagGemSocketCount]uint32{90000, 90010, 0, 94209},
	}
	stored := vaultItemFromEquipment(3, orig)
	raw, err := MarshalVaultItems([]VaultItem{stored})
	if err != nil {
		t.Fatalf("MarshalVaultItems failed: %v", err)
	}
	parsed, err := ParseVaultItems(raw)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("ParseVaultItems failed: len=%d err=%v", len(parsed), err)
	}

	vaultRow := VaultItemRow(parsed[0])
	if got := binary.LittleEndian.Uint32(vaultRow[protocol.EnchantCardRowOffset:]); got != orig.EnchantCard {
		t.Fatalf("vault row EnchantCard = %d, want %d", got, orig.EnchantCard)
	}
	if got := vaultRow[protocol.EnchantUpgradeRowOffset]; got != orig.EnchantUpgrade {
		t.Fatalf("vault row EnchantUpgrade = %d, want %d", got, orig.EnchantUpgrade)
	}
	if got := binary.LittleEndian.Uint16(vaultRow[protocol.FlagGemsRowOffset:]); got != 1 {
		t.Fatalf("vault row gem0 = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(vaultRow[protocol.FlagGemsRowOffset+6:]); got != 4210 {
		t.Fatalf("vault row gem3 = %d, want 4210", got)
	}

	restored := parsed[0].toBagEquipment(19)
	if restored.EnchantCard != orig.EnchantCard || restored.EnchantUpgrade != orig.EnchantUpgrade {
		t.Fatalf("restored enchant = (%d, %d), want (%d, %d)",
			restored.EnchantCard, restored.EnchantUpgrade, orig.EnchantCard, orig.EnchantUpgrade)
	}
	if restored.FlagGems != orig.FlagGems {
		t.Fatalf("restored FlagGems = %v, want %v", restored.FlagGems, orig.FlagGems)
	}
	if got := vaultRow[protocol.SeparateUpgradeRowOffset]; got != 8 {
		t.Fatalf("vault row SeparateUpgrade = %d, want 8", got)
	}
	if restored.SeparateUpgrade != 8 || restored.SafeUpgradeBonus != 5000 {
		t.Fatalf("restored SeparateUpgrade/SafeUpgradeBonus = (%d, %d), want (8, 5000)", restored.SeparateUpgrade, restored.SafeUpgradeBonus)
	}
}

func TestSeparateUpgradeRowAndFame(t *testing.T) {
	eq := BagEquipment{
		Slot:            12,
		Template:        100050792,
		SeparateUpgrade: 8,
	}
	row := EquipmentRow(eq)
	if row[protocol.SeparateUpgradeRowOffset] != 8 {
		t.Fatalf("EquipmentRow[0x%x] = %d, want 8", protocol.SeparateUpgradeRowOffset, row[protocol.SeparateUpgradeRowOffset])
	}
	fame0 := OrdinaryEquipmentFameEx(12, 100, 4, 0, false, 0)
	fame8 := OrdinaryEquipmentFameEx(12, 100, 4, 0, false, 8)
	if fame8 <= fame0 {
		t.Fatalf("expected separate upgrade +8 to raise weapon fame: base=%d refine8=%d", fame0, fame8)
	}
}
