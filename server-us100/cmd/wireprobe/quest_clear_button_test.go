package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func TestQuestClearButtonProtocolAndScope(t *testing.T) {
	// The guild dispatcher runs before the quest-clear handler; it must never
	// claim any quest clear/skip command (1449 was previously swallowed as a
	// bogus "guild all member grade" alias, so 清关任务 did nothing).
	for _, cmd := range []uint16{
		protocol.CmdQuestClearCheck,
		protocol.CmdQuestClearCheckAlt,
		protocol.CmdQuestClearByButton,
		protocol.CmdQuestQuickClear,
		protocol.CmdQuestSkipByButton,
		protocol.CmdEpisodeQuestClearButton,
	} {
		if isGuildCommand(cmd) {
			t.Fatalf("isGuildCommand(%d) = true; quest clear command would be swallowed by guild handler", cmd)
		}
	}
	// All Clear/Skip button commands must always retain bodies in observedGameRequest.
	for _, cmd := range []uint16{
		protocol.CmdQuestClearCheck,
		protocol.CmdQuestClearCheckAlt,
		protocol.CmdQuestClearByButton,
		protocol.CmdQuestQuickClear,
		protocol.CmdQuestSkipByButton,
		protocol.CmdEpisodeQuestClearButton,
	} {
		if !observedGameRequest(cmd) {
			t.Fatalf("observedGameRequest(%d) = false, want true", cmd)
		}
	}

	// CMD 1422 decode & ACK
	if v, err := protocol.DecodeQuestClearCheck(nil); err != nil || v != 0 {
		t.Fatalf("DecodeQuestClearCheck(nil) = %d, %v", v, err)
	}
	buf4 := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf4, 0)
	if v, err := protocol.DecodeQuestClearCheck(buf4); err != nil || v != 0 {
		t.Fatalf("DecodeQuestClearCheck(4 zero bytes) = %d, %v", v, err)
	}
	if ack := protocol.QuestClearCheckAck(true); len(ack) != 1 || ack[0] != 1 {
		t.Fatalf("QuestClearCheckAck(true) = %v, want [1]", ack)
	}

	// CMD 1726 decode: u32 questID ([rec+4]), u32 [rec+0x13c], u32 [rec+0x140].
	buf12 := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf12[0:4], 3672)
	binary.LittleEndian.PutUint32(buf12[4:8], 101)
	binary.LittleEndian.PutUint32(buf12[8:12], 7)
	skipReq, err := protocol.DecodeQuestSkipByButton(buf12)
	if err != nil || skipReq.QuestID != 3672 || skipReq.Arg1 != 101 || skipReq.Arg2 != 7 {
		t.Fatalf("DecodeQuestSkipByButton = %+v, err=%v", skipReq, err)
	}

	// CMD 1706 decode: u32 questID.
	if qid, err := protocol.DecodeQuestQuickClear([]byte{0x58, 0x0e, 0, 0}); err != nil || qid != 3672 {
		t.Fatalf("DecodeQuestQuickClear = %d, %v", qid, err)
	}

	// CMD 1423 decode: u8 count, count x (u32, u32), cipher padding ignored.
	batch := []byte{2, 1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0}
	entries, err := protocol.DecodeQuestClearCheckBatch(batch)
	if err != nil || len(entries) != 2 || entries[0].A != 1 || entries[0].B != 2 || entries[1].A != 3 || entries[1].B != 4 {
		t.Fatalf("DecodeQuestClearCheckBatch = %+v, %v", entries, err)
	}
	if _, err := protocol.DecodeQuestClearCheckBatch([]byte{3, 0, 0, 0, 0}); err == nil {
		t.Fatalf("truncated CMD 1423 batch accepted")
	}

	// CMD 1745 decode & ACK
	buf8 := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf8[0:4], 55)
	binary.LittleEndian.PutUint32(buf8[4:8], 3672)
	epReq, err := protocol.DecodeEpisodeQuestClearButton(buf8)
	if err != nil || epReq.EpisodeID != 55 || epReq.QuestID != 3672 {
		t.Fatalf("DecodeEpisodeQuestClearButton = %+v, err=%v", epReq, err)
	}
	if ack := protocol.EpisodeQuestClearAck(); len(ack) != 1 || ack[0] != 1 {
		t.Fatalf("EpisodeQuestClearAck() = %v, want [1]", ack)
	}
}

func TestQuestClearButtonWorldSessionFlows(t *testing.T) {
	w, ctx := setupScenarioTestWorld(t, 86, []uint16{3670, 3671}, 3672)

	// CMD 1726 clears Q3672 and emits NOTI 291, 342, 21.
	cleared, plan, err := w.clearQuestsByButton(protocol.CmdQuestSkipByButton, 3672, false)
	if err != nil {
		t.Fatalf("clearQuestsByButton(1726, 3672): %v", err)
	}
	if !slices.Contains(cleared, 3672) {
		t.Fatalf("expected Q3672 cleared, got %v", cleared)
	}
	if !hasPacket(plan, 0, 291) || !hasPacket(plan, 0, 342) || !hasPacket(plan, 0, 21) {
		t.Fatalf("expected NOTI 291, 342, 21 in plan, got %+v", plan)
	}

	// CMD 1449 clears remaining eligible lower-level epic quests including Q3673.
	cleared2, plan2, err := w.clearQuestsByButton(protocol.CmdQuestClearByButton, 0, false)
	if err != nil {
		t.Fatalf("clearQuestsByButton(1449, 0): %v", err)
	}
	if !slices.Contains(cleared2, 3673) {
		t.Fatalf("expected Q3673 cleared by CMD 1449, got count=%d", len(cleared2))
	}
	if !hasPacket(plan2, 0, 291) || !hasPacket(plan2, 0, 342) || !hasPacket(plan2, 0, 21) {
		t.Fatalf("expected NOTI 291, 342, 21 in CMD 1449 plan")
	}

	// CMD 1745 emits ACK 1745 + NOTI 291, 342, 21.
	_, plan3, err := w.clearQuestsByButton(protocol.CmdEpisodeQuestClearButton, 3672, true)
	if err != nil {
		t.Fatalf("clearQuestsByButton(1745, 3672): %v", err)
	}
	if !hasPacket(plan3, 1, protocol.CmdEpisodeQuestClearButton) || !hasPacket(plan3, 0, 291) || !hasPacket(plan3, 0, 342) || !hasPacket(plan3, 0, 21) {
		t.Fatalf("expected ACK 1745 + NOTI 291, 342, 21 in CMD 1745 plan")
	}

	done, err := w.quests.Completed(ctx, w.role)
	if err != nil {
		t.Fatalf("Completed: %v", err)
	}
	if !slices.Contains(done, 3672) || !slices.Contains(done, 3673) {
		t.Fatalf("expected 3672 and 3673 in completed quests")
	}
}

func TestCreatorClearQuestButtonEmitsAwakeningAndCollectionEntry(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")
	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	learn, err := character.LoadLearningCatalog(filepath.Join(dir, "skills.generated.json"), qc.Source.Checksum)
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
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "creator_clear_ws.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	accID, err := store.DevelopmentAccount(ctx, "creator_ws_tester")
	if err != nil {
		t.Fatal(err)
	}
	p10 := prof.Professions[10]
	rawState, err := json.Marshal(character.State{
		Level:           100,
		Experience:      progCat.Thresholds[98],
		Advancement:     0,
		Awakening:       0,
		SkillPoints:     [2]uint16{14670, 14670},
		TechniquePoints: [2]uint16{51, 51},
		Attributes:      p10.InitialAttributes,
		InitialSkills:   p10.InitialSkills,
		SourcePath:      p10.Path,
		SourceSHA256:    p10.RawSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "Creator124",
		Profession:    10,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 13

	charSvc := &character.Service{
		Store:    store,
		Catalog:  prof,
		Rules:    character.Rules{MaxCharacters: 16, InitialLevel: 1},
		Learning: learn,
		V224:     true,
	}
	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	qSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Learning: learn}
	w := &worldSession{
		role:        role,
		level:       100,
		account:     accID,
		quests:      qSvc,
		characters:  charSvc,
		progression: progSvc,
		channelCtx:  [2]byte{1, 20},
	}

	cleared, plan, err := w.clearQuestsByButton(protocol.CmdQuestClearByButton, 0, false)
	if err != nil {
		t.Fatalf("clearQuestsByButton(Creator 1449): %v", err)
	}
	if !slices.Contains(cleared, 3424) {
		t.Fatalf("expected Creator 1A quest Q3424 cleared")
	}
	for _, want := range []struct {
		kind byte
		id   uint16
	}{
		{0, 291},
		{0, 342},
		{0, 19},
		{0, 2},
		{0, 33},
		{0, 21},
	} {
		if !hasPacket(plan, want.kind, want.id) {
			t.Fatalf("expected packet kind=%d id=%d in Creator clear plan", want.kind, want.id)
		}
	}

	var after character.State
	if err := json.Unmarshal(w.role.State, &after); err != nil {
		t.Fatal(err)
	}
	if after.Awakening != 1 {
		t.Fatalf("expected w.role Awakening=1 after Q3424 clear, got %d", after.Awakening)
	}

	// Verify Adventure Club collection preserves Awakening 1..3 for Creator (10) & Dark Knight (9).
	for _, job := range []byte{9, 10} {
		for _, awk := range []byte{1, 2, 3} {
			stRaw, _ := json.Marshal(character.State{Level: 100, Advancement: 0, Awakening: awk})
			entry, ok := collectionEntry(storage.Character{ID: 100, Name: "Gaiden", Profession: job, State: stRaw})
			if !ok || entry.Awakening != awk {
				t.Fatalf("job=%d awk=%d collectionEntry=(%+v, %v), want Awakening=%d", job, awk, entry, ok, awk)
			}
		}
	}
}

func TestAppendVirtualCompletedQuestIDsForSPDiscount(t *testing.T) {
	rawAwk3, _ := json.Marshal(character.State{Level: 100, Awakening: 3})
	got := appendVirtualCompletedQuestIDs(storage.Character{State: rawAwk3}, []uint32{3145})
	if !slices.Contains(got, 6413) {
		t.Fatalf("expected virtual Q6413 appended for Awakening=3, got %v", got)
	}
	if slices.Contains(got, 12313) {
		t.Fatalf("must not append conflicting Q12313 alongside Q6413, got %v", got)
	}

	// If Q12313 is already completed, never append conflicting Q6413.
	got12313 := appendVirtualCompletedQuestIDs(storage.Character{State: rawAwk3}, []uint32{3145, 12313})
	if slices.Contains(got12313, 6413) {
		t.Fatalf("must not append Q6413 when Q12313 is already completed, got %v", got12313)
	}

	// SPDiscountUnlocked without Awakening=3 also emits Q6413.
	rawDisc, _ := json.Marshal(character.State{Level: 100, Awakening: 2, SPDiscountUnlocked: true})
	gotDisc := appendVirtualCompletedQuestIDs(storage.Character{State: rawDisc}, nil)
	if !slices.Contains(gotDisc, 6413) {
		t.Fatalf("expected virtual Q6413 for SPDiscountUnlocked=true, got %v", gotDisc)
	}

	// Low-level unawakened character without discount must not receive Q6413.
	rawBase, _ := json.Marshal(character.State{Level: 50, Awakening: 0})
	gotBase := appendVirtualCompletedQuestIDs(storage.Character{State: rawBase}, []uint32{3145})
	if slices.Contains(gotBase, 6413) || slices.Contains(gotBase, 12313) {
		t.Fatalf("unexpected virtual discount quest for unawakened char: %v", gotBase)
	}
}
