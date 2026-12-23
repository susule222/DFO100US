package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestLinasBraceletMeeting(t *testing.T) {
	ctx := context.Background()
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "meeting.db")
	input := os.Getenv("US100_TEST_BRACELET_DB")
	if input != "" {
		b, err := os.ReadFile(input)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if input == "" {
		err = store.Database().Mutate(func(tx *db100.Tx) error {
			bag := inventory.Bag{Version: "ordinary-bag-v1", Items: []inventory.BagItem{{Slot: 177, Template: 10165055, Amount: 1}}}
			if err := tx.Put("characters", "48", map[string]any{"id": 48, "account_id": 41, "wire_id": 1, "config_version": qc.Source.Checksum, "state": map[string]any{"inventory": bag}}); err != nil {
				return err
			}
			return tx.Put("character_quests", "48/4873", map[string]any{"character_id": 48, "quest_id": 4873, "status": "accepted", "progress": 1, "config_version": qc.Source.Checksum, "progress_model": quest.SingleMeetNPC})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	role, err := store.LiveCharacter(41, 48)
	if err != nil {
		t.Fatal(err)
	}
	w := worldSession{role: role, service: &world.Service{Store: store, Catalog: wc}, quests: &quest.Service{Store: store, Catalog: qc}}
	check := func(left uint32) {
		t.Helper()
		active, err := w.quests.Active(ctx, role)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, q := range active {
			if q.ID == 4873 && q.Progress == left {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected active quest 4873 remaining %d, got %+v", left, active)
		}
		r, err := store.LiveCharacter(41, 48)
		if err != nil {
			t.Fatal(err)
		}
		bag, err := inventory.ReadBag(r.State)
		if err != nil {
			t.Fatal(err)
		}
		var count uint32
		for _, item := range bag.Items {
			if item.Template == 10165055 {
				if item.Slot != 177 {
					t.Fatalf("unexpected quest slot %d", item.Slot)
				}
				count += item.Amount
			}
		}
		if count != 1 {
			t.Fatalf("bracelet quantity %d", count)
		}
	}
	short := []byte{0x21, 0, 9, 0x13, 0, 0, 0, 0}
	check(1)
	w.state.Position = storage.WorldPosition{Town: 65535}
	if _, err = w.questInteraction(short); err == nil {
		t.Fatal("accepted absent NPC")
	}
	w.state.Position = storage.WorldPosition{Town: 38, Area: 0, X: 1027, Y: 237}
	for _, invalid := range [][]byte{short[:7], append(append([]byte{}, short...), 0), {33, 0, 9, 0x13, 1, 0, 0, 0}, {34, 0, 9, 0x13, 0, 0, 0, 0}} {
		if _, err = w.questInteraction(invalid); err == nil {
			t.Fatal("accepted malformed check")
		}
	}
	check(1)
	for _, p := range [][]byte{short, short, append(append([]byte{}, short...), make([]byte, 8)...)} {
		packets, err := w.questInteraction(p)
		if err != nil || len(packets) != 1 || packets[0].ID != 291 {
			t.Fatalf("NPC check response: %+v, %v", packets, err)
		}
		b := packets[0].Payload
		found := false
		for i := 0; i < int(binary.LittleEndian.Uint16(b)); i++ {
			row := b[2+6*i:]
			if binary.LittleEndian.Uint16(row) == 4873 && binary.LittleEndian.Uint32(row[2:]) == 0 {
				found = true
			}
		}
		if !found {
			t.Fatal("missing ready-to-submit trigger")
		}
		check(0)
	}
}

func TestQuestInteractionHandlesReachRangeSeekAndPhaseNPCs(t *testing.T) {
	ctx := context.Background()
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "trigger_all.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 177, Template: 10164787, Amount: 1},
			{Slot: 178, Template: 10164789, Amount: 1},
		},
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 10, "config_version": qc.Source.Checksum,
			"state": map[string]any{"level": 100, "inventory": bag},
		}); err != nil {
			return err
		}
		for _, q := range []struct {
			id    uint16
			model string
		}{
			{3160, quest.SingleReachRange}, // 40/3 [1034,180,100,100] (barricade stops at X=1033)
			{3162, quest.SingleReachRange}, // sub=0 NPC 13
			{3173, quest.SeekAndMeetNPC},   // items 10164787+10164789 + NPC 29
			{12152, quest.SingleMeetNPC},   // Lv.99 phase-only NPC 100000369
		} {
			if err := tx.Put("character_quests", "48/"+itoa(int(q.id)), map[string]any{
				"character_id": 48, "quest_id": int(q.id), "status": "accepted",
				"progress": 1, "config_version": qc.Source.Checksum, "progress_model": q.model,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	w := worldSession{
		role:    role,
		service: &world.Service{Store: store, Catalog: wc},
		quests:  &quest.Service{Store: store, Catalog: qc},
	}
	cmd33 := func(qid uint16) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint16(b[0:2], 33)
		binary.LittleEndian.PutUint16(b[2:4], qid)
		return b
	}
	assertSettled := func(qid uint16) {
		t.Helper()
		active, err := w.quests.Active(ctx, role)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range active {
			if q.ID == qid {
				if q.Progress != 0 {
					t.Fatalf("quest %d still pending (progress=%d), want 0", qid, q.Progress)
				}
				return
			}
		}
		t.Fatalf("quest %d missing from active list", qid)
	}

	// 1a. Q3160 via CMD 33 in wrong area must be refused.
	w.state.Position = storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}
	if _, err := w.questInteraction(cmd33(3160)); err == nil {
		t.Fatal("accepted Q3160 CMD 33 from wrong area 38/0")
	}
	// 1b. Q3160 via ProximityProgress right at the barricade X=1033 (1px before 1034) must settle via RangeProximityMargin.
	if en := w.quests.Index().Entries[3160]; !en.Range.Contains(storage.WorldPosition{Town: 40, Area: 3, X: 1033, Y: 213}) {
		t.Fatal("Q3160 Range.Contains rejected barricade position (1033,213)")
	}
	// 1c. Q3160 via CMD 33 in target area 40/3 (even if last CMD 35 lagged at X=592) must settle and return NOTI 291.
	w.state.Position = storage.WorldPosition{Town: 40, Area: 3, X: 592, Y: 213}
	pkts, err := w.questInteraction(cmd33(3160))
	if err != nil || len(pkts) != 1 || pkts[0].ID != 291 {
		t.Fatalf("Q3160 CMD 33 failed: pkts=%+v err=%v", pkts, err)
	}
	assertSettled(3160)

	// 2. Q3162 ([reach the range] sub=0, NPC 13) via CMD 33 in 40/0 (where NPC 13 stands) must settle.
	w.state.Position = storage.WorldPosition{Town: 40, Area: 0, X: 500, Y: 250}
	if !w.service.HasNPC(w.state.Position, 13) {
		// Locate actual area containing NPC 13 in US100 catalog.
		for _, a := range wc.Areas {
			if w.service.HasNPC(storage.WorldPosition{Town: a.Town, Area: a.Area}, 13) {
				w.state.Position = storage.WorldPosition{Town: a.Town, Area: a.Area, X: 500, Y: 250}
				break
			}
		}
	}
	pkts, err = w.questInteraction(cmd33(3162))
	if err != nil || len(pkts) != 1 || pkts[0].ID != 291 {
		t.Fatalf("Q3162 CMD 33 failed: pkts=%+v err=%v", pkts, err)
	}
	assertSettled(3162)

	// 3. Q3173 ([seek n meet npc], items + NPC 29) via CMD 33 in NPC 29's area must settle.
	for _, a := range wc.Areas {
		if w.service.HasNPC(storage.WorldPosition{Town: a.Town, Area: a.Area}, 29) {
			w.state.Position = storage.WorldPosition{Town: a.Town, Area: a.Area, X: 500, Y: 250}
			break
		}
	}
	pkts, err = w.questInteraction(cmd33(3173))
	if err != nil || len(pkts) != 1 || pkts[0].ID != 291 {
		t.Fatalf("Q3173 CMD 33 failed: pkts=%+v err=%v", pkts, err)
	}
	assertSettled(3173)

	// 4. Q12152 (Lv.99 phase-only NPC 100000369 absent from base-phase catalog) via CMD 33 in a valid town area must settle.
	w.state.Position = storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}
	pkts, err = w.questInteraction(cmd33(12152))
	if err != nil || len(pkts) != 1 || pkts[0].ID != 291 {
		t.Fatalf("Q12152 phase-NPC CMD 33 failed: pkts=%+v err=%v", pkts, err)
	}
	assertSettled(12152)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func hasQuestTrigger(payload []byte, qid uint16, want uint32) bool {
	if len(payload) < 2 {
		return false
	}
	n := int(binary.LittleEndian.Uint16(payload[:2]))
	for i := 0; i < n; i++ {
		off := 2 + 6*i
		if off+6 <= len(payload) && binary.LittleEndian.Uint16(payload[off:off+2]) == qid &&
			binary.LittleEndian.Uint32(payload[off+2:off+6]) == want {
			return true
		}
	}
	return false
}

func newMayaQuestSession(t *testing.T, q3610Progress int) (*worldSession, *storage.Store, storage.Character) {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")
	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(dir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(dir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(dir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3610_3249.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := store.DevelopmentAccount(ctx, "q3610-tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	initState := character.State{
		Level:         100,
		Experience:    progCat.Thresholds[99],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, err := json.Marshal(initState)
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 179, Template: 10164786, Amount: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "MayaQuestTester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		for _, cid := range []int{3248, 3609} {
			if err := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, cid), map[string]any{
				"character_id":   role.ID,
				"quest_id":       cid,
				"config_version": qc.Source.Checksum,
				"status":         "completed",
				"completed_at":   "2026-12-09T04:34:36Z",
			}); err != nil {
				return err
			}
		}
		for _, aq := range []struct {
			id       int
			model    string
			progress int
		}{
			{3249, quest.ClearNamedQuest, 1},
			{3610, quest.SeekAndMeetNPC, q3610Progress},
		} {
			if err := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, aq.id), map[string]any{
				"character_id":   role.ID,
				"quest_id":       aq.id,
				"config_version": qc.Source.Checksum,
				"status":         "accepted",
				"progress":       aq.progress,
				"progress_model": aq.model,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Rules: bagRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}
	w := &worldSession{
		account:    accID,
		role:       role,
		level:      100,
		service:    &world.Service{Store: store, Catalog: wc},
		characters: &character.Service{Store: store, Catalog: prof},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
		quests:     questSvc,
	}
	return w, store, role
}

func TestSeekAndMeetNPCQuest3610AndParent3249(t *testing.T) {
	w, _, _ := newMayaQuestSession(t, 1)

	// NPC 303 (Queen Maya) is in Town 42 Area 2 (royal_palace.map), not Area 1.
	w.state.Position = storage.WorldPosition{Town: 42, Area: 1, X: 395, Y: 231}
	if _, err := w.questInteraction([]byte{0x21, 0x00, 0x1a, 0x0e, 0x00, 0x00, 0x00, 0x00}); err == nil {
		t.Fatal("accepted Q3610 CMD 33 from wrong area 42/1")
	}
	w.state.Position = storage.WorldPosition{Town: 42, Area: 2, X: 704, Y: 222}

	// Verify rejected CMD 33 flag variants (invalid flag 0x30 / 0x01, invalid p[5]=2, trailing byte p[6]=1).
	for _, bad := range [][]byte{
		{0x21, 0x00, 0x1a, 0x0e, 0x30, 0x00, 0x00, 0x00},
		{0x21, 0x00, 0x1a, 0x0e, 0x01, 0x00, 0x00, 0x00},
		{0x21, 0x00, 0x1a, 0x0e, 0x10, 0x02, 0x00, 0x00},
		{0x21, 0x00, 0x1a, 0x0e, 0x20, 0x01, 0x01, 0x00},
	} {
		if _, err := w.questInteraction(bad); err == nil {
			t.Fatalf("expected invalid CMD 33 check payload %x to fail", bad)
		}
	}
	// Verify valid 0x20 and 0x40 check variants (with p[5]=1) are also accepted.
	for _, okFlag := range [][]byte{
		{0x21, 0x00, 0x1a, 0x0e, 0x20, 0x01, 0x00, 0x00},
		{0x21, 0x00, 0x1a, 0x0e, 0x40, 0x01, 0x00, 0x00},
	} {
		if pkts, err := w.questInteraction(okFlag); err != nil || len(pkts) != 1 || pkts[0].ID != 291 {
			t.Fatalf("expected valid CMD 33 flag payload %x to settle, got pkts=%+v err=%v", okFlag, pkts, err)
		}
	}

	// Exact live-captured CMD 33 payload for Q3610: 21001a0e10000000.
	// Settling final sub-quest Q3610 must immediately settle sequential parent Q3249 to progress=0
	// in the same NOTI 291 so the native client can complete Q3249 first.
	live33 := []byte{0x21, 0x00, 0x1a, 0x0e, 0x10, 0x00, 0x00, 0x00}
	pkts33, err := w.questInteraction(live33)
	if err != nil || len(pkts33) != 1 || pkts33[0].ID != 291 {
		t.Fatalf("Q3610 live CMD 33 failed: pkts=%+v err=%v", pkts33, err)
	}
	if !hasQuestTrigger(pkts33[0].Payload, 3610, 0) || !hasQuestTrigger(pkts33[0].Payload, 3249, 0) {
		t.Fatalf("expected NOTI 291 with both (3610, 0) and (3249, 0), got %x", pkts33[0].Payload)
	}

	// Native client completion order: DFO_unpacked.exe (0x1431b3867..0x1431b38ab) submits parent
	// Q3249 FIRST, then (0x14318bfba..0x14318bfe6) automatically submits final sub-quest Q3610.
	fin3249, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3249, Option: 1, RewardSelection: 65535})
	if err != nil {
		t.Fatalf("finishQuest(3249) failed: %v", err)
	}
	hasDone := func(pkts []outboundPacket, qid uint16) bool {
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == 342 {
				for i := 0; i+1 < len(p.Payload); i += 2 {
					if binary.LittleEndian.Uint16(p.Payload[i:i+2]) == qid {
						return true
					}
				}
			}
		}
		return false
	}
	var saw3249Ack, kept3610Ready bool
	for _, p := range fin3249 {
		if p.Kind == 1 && p.ID == 34 {
			saw3249Ack = true
		}
		if p.Kind == 0 && p.ID == 291 && hasQuestTrigger(p.Payload, 3610, 0) {
			kept3610Ready = true
		}
	}
	if !saw3249Ack || !hasDone(fin3249, 3249) || !kept3610Ready {
		t.Fatalf("expected Q3249 ACK 34 + NOTI 342 + active Q3610=0 in NOTI 291, got ack=%v done=%v kept3610=%v", saw3249Ack, hasDone(fin3249, 3249), kept3610Ready)
	}

	// Now finish child Q3610 while parent Q3249 is already completed: must succeed and consume 10164786.
	fin3610, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3610, Option: 1, RewardSelection: 65535})
	if err != nil {
		t.Fatalf("finishQuest(3610) after parent Q3249 completion failed: %v", err)
	}
	bagAfter, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range bagAfter.Items {
		if it.Template == 10164786 {
			t.Fatalf("expected quest item 10164786 consumed by Q3610 finish, remaining=%+v", it)
		}
	}
	var saw3610Ack, removed3610From291 bool
	for _, p := range fin3610 {
		if p.Kind == 1 && p.ID == 34 {
			saw3610Ack = true
		}
		if p.Kind == 0 && p.ID == 291 && !hasQuestTrigger(p.Payload, 3610, 0) {
			removed3610From291 = true
		}
	}
	if !saw3610Ack || !hasDone(fin3610, 3610) || !removed3610From291 {
		t.Fatalf("expected Q3610 ACK 34 + NOTI 342 + removed from NOTI 291, got ack=%v done=%v removed=%v", saw3610Ack, hasDone(fin3610, 3610), removed3610From291)
	}
}

func TestProximityAndLoginRefreshForSequentialSubQuest3610And3249(t *testing.T) {
	ctx := context.Background()

	// Case A: walking up to Queen Maya in Town 42 Area 2 settles BOTH 3610 and 3249 in one NOTI 291.
	w1, _, _ := newMayaQuestSession(t, 1)
	w1.state.Position = storage.WorldPosition{Town: 42, Area: 2, X: 715, Y: 212}
	var sent291 []byte
	var proxQuests []uint16
	err := w1.settleProximityObjectives(ctx, func(kind byte, id uint16, body []byte) error {
		if kind == 0 && id == 291 {
			sent291 = body
		}
		return nil
	}, func(ev map[string]any) {
		if ev["kind"] == "quest_proximity_advanced" {
			if q, ok := ev["quests"].([]uint16); ok {
				proxQuests = q
			}
		}
	})
	if err != nil {
		t.Fatalf("settleProximityObjectives failed: %v", err)
	}
	if !slices.Contains(proxQuests, 3610) || !slices.Contains(proxQuests, 3249) {
		t.Fatalf("expected proximity to advance both 3610 and 3249, got %v", proxQuests)
	}
	if !hasQuestTrigger(sent291, 3610, 0) || !hasQuestTrigger(sent291, 3249, 0) {
		t.Fatalf("expected proximity NOTI 291 with both (3610, 0) and (3249, 0), got %x", sent291)
	}

	// Case B: live saved DB state where Q3610 is already (accepted, progress=0) and parent Q3249
	// is still (accepted, progress=1); RefreshLedger on login must settle Q3249 to progress=0.
	w2, _, role2 := newMayaQuestSession(t, 0)
	advanced, err := w2.quests.RefreshLedger(ctx, role2)
	if err != nil {
		t.Fatalf("RefreshLedger failed: %v", err)
	}
	if !slices.Contains(advanced, 3249) {
		t.Fatalf("expected RefreshLedger to advance parent Q3249 when final child Q3610 has progress=0, got %v", advanced)
	}
	active, err := w2.quests.Active(ctx, role2)
	if err != nil {
		t.Fatalf("Active failed: %v", err)
	}
	ready := map[uint16]uint32{}
	for _, a := range active {
		ready[a.ID] = a.Progress
	}
	if p3249, ok := ready[3249]; !ok || p3249 != 0 {
		t.Fatalf("expected active Q3249 at progress=0, got %+v", active)
	}
	if p3610, ok := ready[3610]; !ok || p3610 != 0 {
		t.Fatalf("expected active Q3610 at progress=0, got %+v", active)
	}
}

func TestRecordQuestInteractionRefusalThrottle(t *testing.T) {
	counts := map[questRefusalKey]int{}
	keyA1 := questRefusalKey{Quest: 3610, Town: 42, Area: 1, Reason: "quest NPC is absent from current source area"}
	var emitted []int
	for i := 1; i <= 105; i++ {
		total, emit := recordQuestInteractionRefusal(counts, keyA1)
		if total != i {
			t.Fatalf("iteration %d: got total=%d", i, total)
		}
		if emit {
			emitted = append(emitted, total)
		}
	}
	if !slices.Equal(emitted, []int{1, 50, 100}) {
		t.Fatalf("emitted counts = %v, want [1 50 100]", emitted)
	}
	// Changing area, quest, or reason emits immediately.
	for _, nextKey := range []questRefusalKey{
		{Quest: 3610, Town: 42, Area: 2, Reason: keyA1.Reason},
		{Quest: 3611, Town: 42, Area: 1, Reason: keyA1.Reason},
		{Quest: 3610, Town: 42, Area: 1, Reason: "other error"},
	} {
		total, emit := recordQuestInteractionRefusal(counts, nextKey)
		if total != 1 || !emit {
			t.Fatalf("expected immediate emit for distinct key %+v, got total=%d emit=%v", nextKey, total, emit)
		}
	}
}

func TestSeekAndMeetNPCQuest3269ItemFlagFromAnyArea(t *testing.T) {
	ctx := context.Background()
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}

	setup := func(t *testing.T, withItem bool) worldSession {
		t.Helper()
		store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3269.db")})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		accID, err := store.DevelopmentAccount(ctx, "q3269-tester")
		if err != nil {
			t.Fatal(err)
		}
		var items []inventory.BagItem
		if withItem {
			items = []inventory.BagItem{{Slot: 177, Template: 10164765, Amount: 1}}
		}
		bag := inventory.Bag{Version: "ordinary-bag-v1", Items: items}
		err = store.Database().Mutate(func(tx *db100.Tx) error {
			if err := tx.Put("characters", "48", map[string]any{
				"id":             48,
				"account_id":     accID,
				"wire_id":        1,
				"config_version": qc.Source.Checksum,
				"state":          map[string]any{"inventory": bag},
			}); err != nil {
				return err
			}
			return tx.Put("character_quests", "48/3269", map[string]any{
				"character_id":   48,
				"quest_id":       3269,
				"status":         "accepted",
				"progress":       1,
				"config_version": qc.Source.Checksum,
				"progress_model": quest.SeekAndMeetNPC,
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		role, err := store.LiveCharacter(accID, 48)
		if err != nil {
			t.Fatal(err)
		}
		w := worldSession{
			role:    role,
			service: &world.Service{Store: store, Catalog: wc},
			quests:  &quest.Service{Store: store, Catalog: qc},
		}
		w.state.Position = storage.WorldPosition{Town: 41, Area: 1, X: 842, Y: 175}
		return w
	}

	t.Run("with required item in another town area", func(t *testing.T) {
		w := setup(t, true)
		// Flagless CMD 33 (p[4] == 0) still requires standing in NPC 13's town area.
		if _, err := w.questInteraction([]byte{0x21, 0x00, 0xc5, 0x0c, 0x00, 0x00, 0x00, 0x00}); err == nil {
			t.Fatal("accepted flagless Q3269 CMD 33 from Town 41/1 without NPC 13")
		}
		// Live captured flagged CMD 33 (2100c50c10000000) settles remaining=0 when item is held.
		pkts, err := w.questInteraction([]byte{0x21, 0x00, 0xc5, 0x0c, 0x10, 0x00, 0x00, 0x00})
		if err != nil {
			t.Fatalf("flagged Q3269 CMD 33 failed: %v", err)
		}
		if len(pkts) != 1 || pkts[0].Kind != 0 || pkts[0].ID != 291 || !hasQuestTrigger(pkts[0].Payload, 3269, 0) {
			t.Fatalf("unexpected packets for Q3269 CMD 33: %+v", pkts)
		}
		active, err := w.quests.Active(ctx, w.role)
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, q := range active {
			if q.ID == 3269 {
				found = true
				if q.Progress != 0 {
					t.Fatalf("Q3269 progress = %d, want 0", q.Progress)
				}
			}
		}
		if !found {
			t.Fatalf("Q3269 missing from active ledger: %+v", active)
		}
	})

	t.Run("without required item", func(t *testing.T) {
		w := setup(t, false)
		if _, err := w.questInteraction([]byte{0x21, 0x00, 0xc5, 0x0c, 0x10, 0x00, 0x00, 0x00}); err == nil {
			t.Fatal("settled Q3269 CMD 33 without required item 10164765")
		}
	})
}

func TestInDungeonSeekAndMeetNPCQuest3688AndParent3640(t *testing.T) {
	ctx := context.Background()
	cfgDir := "../../configs/us100"
	qc, err := catalog.LoadQuests(filepath.Join(cfgDir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld(filepath.Join(cfgDir, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(cfgDir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(cfgDir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(cfgDir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(cfgDir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gearCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfgDir, "equipment.generated.json"), qc.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfgDir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3688.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := store.DevelopmentAccount(ctx, "q3688-tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	initState := character.State{
		Level:         87,
		Experience:    progCat.Thresholds[85],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, err := json.Marshal(initState)
	if err != nil {
		t.Fatal(err)
	}
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 177, Template: 10164766, Amount: 1}},
	}
	rawState, err = inventory.SaveBag(rawState, bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "GiselleTester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// Pick a town-only [meet npc] quest without [dungeon info] to verify it remains blocked in-dungeon.
	var townOnlyQID uint16
	for qid, qd := range qc.Quests {
		if qd.Kind != "[meet npc]" || questDefHasDungeon(qd, 517) || questDefHasDungeon(qd, 72) {
			continue
		}
		hasAnyDgn := false
		for _, tok := range qd.Script.Cells {
			if tok.Type == 3 && tok.Text == "[dungeon info]" {
				hasAnyDgn = true
				break
			}
		}
		if hasAnyDgn {
			continue
		}
		if _, model, e := quest.InitialProgress(qd); e == nil && model == quest.SingleMeetNPC {
			townOnlyQID = uint16(qid)
			break
		}
	}
	if townOnlyQID == 0 {
		t.Fatal("failed to find a town-only [meet npc] quest in catalog")
	}

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		for _, row := range []map[string]any{
			{
				"character_id":   role.ID,
				"quest_id":       3640,
				"status":         "accepted",
				"progress":       1,
				"config_version": qc.Source.Checksum,
				"progress_model": quest.ClearNamedQuest,
			},
			{
				"character_id":   role.ID,
				"quest_id":       3686,
				"status":         "completed",
				"progress":       0,
				"config_version": qc.Source.Checksum,
				"progress_model": quest.SingleClearMap,
			},
			{
				"character_id":   role.ID,
				"quest_id":       3687,
				"status":         "completed",
				"progress":       0,
				"config_version": qc.Source.Checksum,
				"progress_model": quest.HuntMonster,
			},
			{
				"character_id":   role.ID,
				"quest_id":       3688,
				"status":         "accepted",
				"progress":       1,
				"config_version": qc.Source.Checksum,
				"progress_model": quest.SeekAndMeetNPC,
			},
			{
				"character_id":   role.ID,
				"quest_id":       townOnlyQID,
				"status":         "accepted",
				"progress":       1,
				"config_version": qc.Source.Checksum,
				"progress_model": quest.SingleMeetNPC,
			},
		} {
			key := fmt.Sprintf("%d/%d", role.ID, row["quest_id"])
			if err := tx.Put("character_quests", key, row); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Equipment: gearCat, Rules: bagRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}
	w := &worldSession{
		account:     accID,
		role:        role,
		level:       87,
		service:     &world.Service{Store: store, Catalog: wc},
		quests:      questSvc,
		characters:  &character.Service{Store: store, Catalog: prof},
		progression: progSvc,
		loot:        &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules, Equipment: gearCat},
		activeDungeon: &dungeon.Session{
			Definition: catalog.DungeonDefinition{ID: 72},
		},
	}
	w.state.Position = storage.WorldPosition{Town: 12, Area: 0, X: 200, Y: 200}

	// 1. Flagged CMD 33 (2100680e10000000) for Q3688 succeeds inside Dungeon 72 (and would also inside 517).
	pkts, err := w.questInteraction([]byte{0x21, 0x00, 0x68, 0x0e, 0x10, 0x00, 0x00, 0x00})
	if err != nil {
		t.Fatalf("in-dungeon flagged Q3688 CMD 33 in dungeon 72 failed: %v", err)
	}
	if len(pkts) != 1 || pkts[0].ID != 291 || !hasQuestTrigger(pkts[0].Payload, 3688, 0) {
		t.Fatalf("expected NOTI 291 Q3688=0, got %+v", pkts)
	}

	// 2. Flagless CMD 33 for Q3688 inside Scenario Dungeon 517 (named by [dungeon info]) also succeeds.
	w.activeDungeon = &dungeon.Session{Definition: catalog.DungeonDefinition{ID: 517}}
	if _, err := w.questInteraction([]byte{0x21, 0x00, 0x68, 0x0e, 0x00, 0x00, 0x00, 0x00}); err != nil {
		t.Fatalf("in-dungeon flagless Q3688 CMD 33 in dungeon 517 failed: %v", err)
	}

	// 3. A town-only [meet npc] quest without [dungeon info] must remain refused in-dungeon.
	townReq := []byte{0x21, 0x00, 0, 0, 0x00, 0x00, 0x00, 0x00}
	binary.LittleEndian.PutUint16(townReq[2:4], townOnlyQID)
	if _, err := w.questInteraction(townReq); err == nil {
		t.Fatalf("expected town-only [meet npc] quest %d to be refused while activeDungeon != nil", townOnlyQID)
	}

	// 4. Finish Q3688 and then parent Q3640 via finishQuest (CMD 34).
	if _, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3688, RewardSelection: 65535, Option: 1}); err != nil {
		t.Fatalf("finishQuest(3688) failed: %v", err)
	}
	if _, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3640, RewardSelection: 65535, Option: 1}); err != nil {
		t.Fatalf("finishQuest(3640) failed: %v", err)
	}
	done, err := questSvc.Completed(ctx, w.role)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(done, 3688) || !slices.Contains(done, 3640) {
		t.Fatalf("expected Q3688 and Q3640 completed, got %v", done)
	}
}
