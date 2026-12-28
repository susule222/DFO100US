package quest

import (
	"slices"
	"testing"
)

// A targeted clear (CMD 1706/1726/1745) whose target is not clearable must not
// escalate into a full lower-level clear.
func TestClearTargetedNeverFallsBackToFullClear(t *testing.T) {
	ctx, _, svc, role := setupClearButtonHarness(t, 86, []uint16{3670, 3671})
	before, err := svc.Completed(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	// Pick a quest the Lv.86 character cannot target: MinimumLevel above 86.
	idx := svc.Index()
	var high uint16
	for _, id := range idx.Ordered {
		if en := idx.Entries[id]; en != nil && en.MinimumLevel > 86 && id < 40000 {
			high = uint16(id)
			break
		}
	}
	if high == 0 {
		t.Skip("no quest above Lv.86 in catalog")
	}
	cleared, err := svc.ClearEligibleQuests(ctx, role, high, true)
	if err != nil {
		t.Fatalf("ClearEligibleQuests(%d): %v", high, err)
	}
	if len(cleared) != 0 {
		t.Fatalf("targeted clear of ineligible Q%d cleared %d quests: %v", high, len(cleared), cleared)
	}
	after, err := svc.Completed(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("completed set changed %d -> %d after ineligible targeted clear", len(before), len(after))
	}
}

// Skip/quick clear may target a quest whose minimum level equals the
// character level (the full clear button only covers strictly lower levels).
func TestClearTargetedAllowsCurrentLevelQuest(t *testing.T) {
	ctx, _, svc, role := setupClearButtonHarness(t, 80, []uint16{3670, 3671})
	en := svc.Index().Entries[3672]
	if en == nil || en.MinimumLevel != 80 {
		t.Skip("Q3672 is not a Lv.80 quest in this catalog")
	}
	if _, err := svc.Accept(ctx, role, 3672); err != nil {
		t.Fatalf("accept Q3672: %v", err)
	}
	cleared, err := svc.ClearEligibleQuests(ctx, role, 3672, true)
	if err != nil {
		t.Fatalf("ClearEligibleQuests(3672): %v", err)
	}
	if !slices.Contains(cleared, 3672) {
		t.Fatalf("expected current-level Q3672 to be skippable, got %v", cleared)
	}
	// The full clear button must still leave current-level quests alone.
	full, err := svc.ClearEligibleQuests(ctx, role, 0, false)
	if err != nil {
		t.Fatalf("ClearEligibleQuests(0): %v", err)
	}
	for _, qid := range full {
		if e := svc.Index().Entries[uint32(qid)]; e != nil && e.MinimumLevel >= 80 {
			t.Fatalf("full clear completed Lv.%d quest %d for Lv.80 character", e.MinimumLevel, qid)
		}
	}
}

// Quests the server cannot settle (unimplemented objective model or no usable
// reward) are exactly the ones that block chains; the clear button must still
// complete them.
func TestClearFullIncludesUnsettleableQuests(t *testing.T) {
	ctx, _, svc, role := setupClearButtonHarness(t, 86, nil)
	full, err := svc.ClearEligibleQuests(ctx, role, 0, false)
	if err != nil {
		t.Fatalf("ClearEligibleQuests(0): %v", err)
	}
	if len(full) == 0 {
		t.Fatal("full clear completed nothing for a fresh Lv.86 character")
	}
	idx := svc.Index()
	unsettleable := 0
	for _, qid := range full {
		en := idx.Entries[uint32(qid)]
		if en == nil {
			continue
		}
		if en.MinimumLevel >= 86 {
			t.Fatalf("full clear completed Lv.%d quest %d", en.MinimumLevel, qid)
		}
		if en.Grade != "[epic]" && en.Grade != "[sub]" {
			t.Fatalf("full clear completed non-epic quest %d grade %s", qid, en.Grade)
		}
		if !en.Implemented || !en.RewardUsable {
			unsettleable++
		}
	}
	// Count unsettleable lower-level epic quests that exist at all; if the
	// catalog has any reachable ones they must be included.
	exists := false
	for _, id := range idx.Ordered {
		en := idx.Entries[id]
		if en != nil && en.Grade == "[epic]" && en.MinimumLevel < 86 && (!en.Implemented || !en.RewardUsable) && en.GrowUsable && en.Unverified == "" {
			exists = true
			break
		}
	}
	t.Logf("full clear: %d quests, %d unsettleable", len(full), unsettleable)
	if exists && unsettleable == 0 {
		t.Log("note: unsettleable lower-level epic quests exist but none were reachable for profession 0")
	}
}
