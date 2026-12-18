package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestUS100StealSkillCatalogAndRules(t *testing.T) {
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}

	steelCount := 0
	for _, r := range tree.Rows {
		if _, _, ok := r.stealParams(); ok {
			steelCount++
		}
	}
	if steelCount < 20 {
		t.Fatalf("expected at least 20 [steel learning skill] rows in catalog, got %d", steelCount)
	}

	cases := []struct {
		id         uint16
		nativeAdv  int
		nativeCost int
		nativeReq  int
		stealCost  int
		stealReq   int
	}{
		{id: 7, nativeAdv: 1, nativeCost: 20, nativeReq: 30, stealCost: 40, stealReq: 34},
		{id: 35, nativeAdv: 2, nativeCost: 10, nativeReq: 15, stealCost: 30, stealReq: 19},
		{id: 31, nativeAdv: 3, nativeCost: 25, nativeReq: 25, stealCost: 50, stealReq: 29},
		{id: 50, nativeAdv: 4, nativeCost: 25, nativeReq: 20, stealCost: 50, stealReq: 24},
	}

	for _, tc := range cases {
		d, ok := tree.index[0][tc.id]
		if !ok {
			t.Fatalf("missing job 0 steal skill %d", tc.id)
		}
		for adv := 1; adv <= 5; adv++ {
			for _, awk := range []int{0, 1} {
				isNative := adv == tc.nativeAdv
				gotSteal := d.IsStealSkill(adv, awk)
				if gotSteal == isNative {
					t.Fatalf("skill %d adv=%d awk=%d IsStealSkill=%v, want %v", tc.id, adv, awk, gotSteal, !isNative)
				}
				wantCost := tc.stealCost
				wantReq := tc.stealReq
				if isNative {
					wantCost = tc.nativeCost
					wantReq = tc.nativeReq
				}
				if gotNeed := d.rankNeedFor(adv, awk, 1); gotNeed != wantReq {
					t.Fatalf("skill %d adv=%d awk=%d rankNeedFor=%d, want %d", tc.id, adv, awk, gotNeed, wantReq)
				}
				cost, isTP, cerr := d.CostWithAwakening(wantReq, adv, awk, 1, nil)
				if cerr != nil || isTP || cost != wantCost {
					t.Fatalf("skill %d adv=%d awk=%d CostWithAwakening(%d)=(%d,%v,%v), want (%d,false,nil)", tc.id, adv, awk, wantReq, cost, isTP, cerr, wantCost)
				}
				if _, _, lowErr := d.CostWithAwakening(wantReq-1, adv, awk, 1, nil); lowErr == nil {
					t.Fatalf("skill %d adv=%d awk=%d expected level rejection at lv=%d", tc.id, adv, awk, wantReq-1)
				}
			}
		}
	}
}

func TestUS100GhostbladeStealSkillLearnMoveEntryAndRefund(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "steal.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := Service{Store: store, Catalog: cat, Learning: tree}
	prof := cat.Professions[0]

	putChar := func(id int64, lv byte, sp uint16) storage.Character {
		t.Helper()
		raw, err := json.Marshal(State{
			Level:         lv,
			Advancement:   5,
			Awakening:     1,
			SourceSHA256:  prof.RawSHA256,
			InitialSkills: prof.InitialSkills,
			SkillPoints:   [2]uint16{sp, 5000},
		})
		if err != nil {
			t.Fatal(err)
		}
		key := "48"
		if id == 49 {
			key = "49"
		}
		if err := store.Database().Mutate(func(tx *db100.Tx) error {
			return tx.Put("characters", key, map[string]any{
				"id": id, "account_id": 1, "wire_id": 1, "profession": 0, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw),
			})
		}); err != nil {
			t.Fatal(err)
		}
		return storage.Character{ID: id, AccountID: 1, WireID: 1, Profession: 0, ConfigVersion: cat.Source.Checksum, State: raw}
	}
	// Lv 23 Ghostblade cannot learn skill 50 (reqLv 20 + 4 = 24); Lv 24 learns rank 1 for 50 SP.
	role23 := putChar(49, 23, 100)
	if _, _, err := svc.Learn(ctx, role23, "steal-23-fail", protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 50, Delta: 1}}}); err == nil || err.Error() != "character level does not allow skill rank" {
		t.Fatalf("expected level gate at lv23, got %v", err)
	}
	role24 := putChar(49, 24, 50)
	learned24, applied, err := svc.Learn(ctx, role24, "steal-24-ok", protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 50, Delta: 1}}})
	if err != nil || !applied {
		t.Fatalf("expected lv24 steal learn to succeed: applied=%v err=%v", applied, err)
	}
	var st24 State
	if err := json.Unmarshal(learned24.State, &st24); err != nil || st24.SkillPoints[0] != 0 || st24.LearnedSkills[0][50] != 1 {
		t.Fatalf("unexpected lv24 state: %+v err=%v", st24, err)
	}

	// Lv 65 Ghostblade with 385 SP learns skill 50 Lv 0 -> Lv 4 for 4*50 = 200 SP (leaving 185 SP).
	role65 := putChar(48, 65, 385)
	learned65, applied, err := svc.Learn(ctx, role65, "steal-65-buy4", protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 50, Delta: 4}}})
	if err != nil || !applied {
		t.Fatalf("expected lv65 steal learn 4 ranks to succeed: applied=%v err=%v", applied, err)
	}
	var st65 State
	if err := json.Unmarshal(learned65.State, &st65); err != nil {
		t.Fatal(err)
	}
	if st65.SkillPoints[0] != 185 || st65.LearnedSkills[0][50] != 4 {
		t.Fatalf("expected SP=185 and skill 50 Lv4, got SP=%d lv=%d", st65.SkillPoints[0], st65.LearnedSkills[0][50])
	}
	origSlot := st65.SkillSlots[0][50]
	if origSlot >= 14 {
		t.Fatalf("expected active steal skill 50 to auto-bind a hotbar slot <14, got %d", origSlot)
	}

	// MoveSkill to book slot 51 and back to hotbar slot 6.
	movedBook, applied, err := svc.MoveSkill(ctx, learned65, "steal-move-book", protocol.SkillMove{From: byte(origSlot), To: 51})
	if err != nil || !applied {
		t.Fatalf("MoveSkill to book failed: applied=%v err=%v", applied, err)
	}
	movedHotbar, applied, err := svc.MoveSkill(ctx, movedBook, "steal-move-hotbar", protocol.SkillMove{From: 51, To: 6})
	if err != nil || !applied {
		t.Fatalf("MoveSkill to hotbar failed: applied=%v err=%v", applied, err)
	}
	var stMoved State
	if err := json.Unmarshal(movedHotbar.State, &stMoved); err != nil || stMoved.SkillSlots[0][50] != 6 {
		t.Fatalf("expected skill 50 on slot 6, got %+v err=%v", stMoved.SkillSlots[0], err)
	}

	// Verify EntrySkills (NOTI 19 payload) builds cleanly with steal skill 50 at slot 6.
	if restore, err := svc.EntrySkills(movedHotbar); err != nil || len(restore) == 0 {
		t.Fatalf("EntrySkills failed: len=%d err=%v", len(restore), err)
	}

	// Refund Lv 4 -> Lv 0 must restore exact 200 SP (185 -> 385).
	refunded, applied, err := svc.Learn(ctx, movedHotbar, "steal-refund4", protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 50, Delta: 4, Refund: 1}}})
	if err != nil || !applied {
		t.Fatalf("refund skill 50 failed: applied=%v err=%v", applied, err)
	}
	var stRefund State
	if err := json.Unmarshal(refunded.State, &stRefund); err != nil {
		t.Fatal(err)
	}
	if stRefund.SkillPoints[0] != 385 || stRefund.LearnedSkills[0][50] != 0 {
		t.Fatalf("expected SP=385 and skill 50 removed after refund, got SP=%d lv=%d", stRefund.SkillPoints[0], stRefund.LearnedSkills[0][50])
	}
}

func TestUS100StealSkillTacticianContract(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "steal-tact.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := Service{Store: store, Catalog: cat, Learning: tree}
	prof := cat.Professions[0]

	// Lv 19 Ghostblade: skill 50 requires Lv 24 (20 + 4), which is reachable via Tactician (+5 => 24).
	raw, err := json.Marshal(State{
		Level:         19,
		Advancement:   5,
		Awakening:     1,
		SourceSHA256:  prof.RawSHA256,
		InitialSkills: prof.InitialSkills,
		SkillPoints:   [2]uint16{50, 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("us224_account_premium", "77", map[byte]int64{27: time.Now().Unix() + 600}); err != nil {
			return err
		}
		return tx.Put("characters", "77", map[string]any{
			"id": 77, "account_id": 77, "wire_id": 1, "profession": 0, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role := storage.Character{ID: 77, AccountID: 77, WireID: 1, Profession: 0, ConfigVersion: cat.Source.Checksum, State: raw}

	got, applied, err := svc.Learn(ctx, role, "tact-steal-buy", protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 50, Delta: 1}}})
	if err != nil || !applied {
		t.Fatalf("expected Tactician steal learn to succeed: applied=%v err=%v", applied, err)
	}
	var st State
	if err := json.Unmarshal(got.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.SkillPoints[0] != 0 || st.LearnedSkills[0][50] != 1 || st.TacticianRanks[50][1] != 50 {
		t.Fatalf("unexpected Tactician steal state: %+v", st)
	}

	// Expire Tactician contract -> settleTactician must refund 50 SP and remove rank 1.
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("us224_account_premium", "77", map[byte]int64{27: time.Now().Unix() - 10})
	}); err != nil {
		t.Fatal(err)
	}
	settled, err := svc.settleTactician(ctx, got)
	if err != nil {
		t.Fatalf("settleTactician failed: %v", err)
	}
	var after State
	if err := json.Unmarshal(settled.State, &after); err != nil {
		t.Fatal(err)
	}
	if after.SkillPoints[0] != 50 || after.LearnedSkills[0][50] != 0 || len(after.TacticianRanks) != 0 {
		t.Fatalf("unexpected state after Tactician expiry: %+v", after)
	}
}
