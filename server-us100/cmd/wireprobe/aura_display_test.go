package main

import (
	"bytes"
	"context"
	"dfolan/internal/db100"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
)

func TestLoadCharacterOptionsEnablesAuraByDefaultAndMigratesLegacyZero(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aura_opts.db")
	store, err := storage.Open(context.Background(), storage.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Seed a live character via storage API.
	ctx := context.Background()
	accountID, err := store.DevelopmentAccount(ctx, "aura_tester")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accountID,
		Name:          "AuraTester",
		ConfigVersion: "v1",
		State:         json.RawMessage(`{"level":100}`),
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	charID := ch.ID

	// 1. Brand-new character (no saved row) -> NOTI 376 still sent with opt[98]=1 and others 0xFFFF.
	body, err := loadCharacterOptions(store, accountID, charID)
	if err != nil {
		t.Fatalf("load default options: %v", err)
	}
	if len(body) != 4+characterOptionSize {
		t.Fatalf("default NOTI 376 len = %d, want %d", len(body), 4+characterOptionSize)
	}
	if got := binary.LittleEndian.Uint32(body[:4]); got != characterOptionSize {
		t.Fatalf("header size = %d, want %d", got, characterOptionSize)
	}
	if got := binary.LittleEndian.Uint16(body[4+characterOptionShowAuraIndex*2:]); got != 1 {
		t.Fatalf("new char opt[98] (ShowAura) = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(body[4:]); got != 0xffff {
		t.Fatalf("unrelated opt[0] = %#x, want 0xffff sentinel", got)
	}

	// 2. Legacy pre-fix saved row with opt[98]=0 (saved while checkbox 121 loaded unchecked from 0xFFFF)
	// and no migration marker -> repaired once to opt[98]=1.
	legacyZero := bytes.Repeat([]byte{0xff}, characterOptionSize)
	binary.LittleEndian.PutUint16(legacyZero[characterOptionShowAuraIndex*2:], 0)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(characterOptionsTable, characterOptionKey(accountID, charID), legacyZero)
	}); err != nil {
		t.Fatal(err)
	}
	body, err = loadCharacterOptions(store, accountID, charID)
	if err != nil {
		t.Fatalf("load legacy zero options: %v", err)
	}
	if got := binary.LittleEndian.Uint16(body[4+characterOptionShowAuraIndex*2:]); got != 1 {
		t.Fatalf("migrated legacy char opt[98] = %d, want 1", got)
	}

	// 3. Explicit user save setting opt[98]=0 AFTER migration must be respected and NOT overwritten.
	explicitOff := make([]byte, 520)
	binary.LittleEndian.PutUint32(explicitOff[:4], characterOptionSize)
	copy(explicitOff[4:516], bytes.Repeat([]byte{0xff}, characterOptionSize))
	binary.LittleEndian.PutUint16(explicitOff[4+characterOptionShowAuraIndex*2:], 0)
	if err := saveCharacterOptions(store, accountID, charID, explicitOff); err != nil {
		t.Fatalf("save explicit aura off: %v", err)
	}
	body, err = loadCharacterOptions(store, accountID, charID)
	if err != nil {
		t.Fatalf("reload after explicit off: %v", err)
	}
	if got := binary.LittleEndian.Uint16(body[4+characterOptionShowAuraIndex*2:]); got != 0 {
		t.Fatalf("explicitly disabled opt[98] = %d, want 0", got)
	}

	// 4. Unset sentinel 0xFFFF in opt[98] is always normalized to 1.
	unsetRow := make([]byte, 520)
	binary.LittleEndian.PutUint32(unsetRow[:4], characterOptionSize)
	copy(unsetRow[4:516], bytes.Repeat([]byte{0xff}, characterOptionSize))
	if err := saveCharacterOptions(store, accountID, charID, unsetRow); err != nil {
		t.Fatalf("save unset row: %v", err)
	}
	body, err = loadCharacterOptions(store, accountID, charID)
	if err != nil {
		t.Fatalf("reload unset row: %v", err)
	}
	if got := binary.LittleEndian.Uint16(body[4+characterOptionShowAuraIndex*2:]); got != 1 {
		t.Fatalf("unset sentinel opt[98] = %d, want 1", got)
	}
}

func TestEntryPlanSendsCharacterOptionsBeforeTownSpawn(t *testing.T) {
	p := entryPayloads{
		Basic:            []byte{0, 1},
		Skills:           []byte{1},
		GeneralOptions:   []byte{1},
		CharacterOptions: []byte{1},
		UserArea:         []byte{1},
		Area:             []byte{1},
	}
	pkts := p.packets()
	pos := map[string]int{}
	for i, pkt := range pkts {
		if len(pkt.Payload) > 0 {
			pos[pkt.Name] = i
		}
	}
	if pos["character_options_restored"] <= pos["entry_skills_sent"] {
		t.Fatalf("NOTI 376 (%d) must follow Skills (%d)", pos["character_options_restored"], pos["entry_skills_sent"])
	}
	if pos["character_options_restored"] >= pos["user_area_sent"] {
		t.Fatalf("NOTI 376 (%d) must precede UserArea/town spawn (%d)", pos["character_options_restored"], pos["user_area_sent"])
	}
}

func TestLoadCharacterOptionsRepairsSkillEffectOpacityAndCutscenes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "effect_opts.db")
	store, err := storage.Open(context.Background(), storage.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	accountID, err := store.DevelopmentAccount(ctx, "effect_tester")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accountID,
		Name:          "EffectTester",
		ConfigVersion: "v1",
		State:         json.RawMessage(`{"level":100}`),
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	charID := ch.ID
	u16 := func(body []byte, idx int) uint16 {
		return binary.LittleEndian.Uint16(body[4+idx*2:])
	}

	// 1. Brand-new character receives valid defaults for skill opacity & cutscenes.
	body, err := loadCharacterOptions(store, accountID, charID)
	if err != nil {
		t.Fatalf("load default options: %v", err)
	}
	wantDefaults := map[int]uint16{
		characterOptionMySkillOpacityIndex:         100,
		characterOptionMySkillOpacityMigratedIndex: 1,
		characterOptionShowAuraIndex:               1,
		characterOptionCutsceneIndex:               1,
		characterOptionCutsceneMigratedIndex:       1,
		characterOptionPartyCutsceneIndex:          1,
		characterOptionPartyCutsceneMigratedIndex:  1,
		0: 0xffff,
	}
	for idx, want := range wantDefaults {
		if got := u16(body, idx); got != want {
			t.Fatalf("default opt[%d] = %#x, want %#x", idx, got, want)
		}
	}

	// 2. Legacy persisted row with 0xFFFF in opt[96/97/99/100/101/102] (Dark Knight / Creator)
	// is repaired on load and persisted to DB.
	legacy := bytes.Repeat([]byte{0xff}, characterOptionSize)
	binary.LittleEndian.PutUint16(legacy[characterOptionShowAuraIndex*2:], 1)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(characterOptionsTable, characterOptionKey(accountID, charID), legacy)
	}); err != nil {
		t.Fatal(err)
	}
	body, err = loadCharacterOptions(store, accountID, charID)
	if err != nil {
		t.Fatalf("load legacy row: %v", err)
	}
	for idx, want := range wantDefaults {
		if got := u16(body, idx); got != want {
			t.Fatalf("repaired opt[%d] = %#x, want %#x", idx, got, want)
		}
	}
	var stored []byte
	ok, err := store.Database().Get(characterOptionsTable, characterOptionKey(accountID, charID), &stored)
	if err != nil || !ok || len(stored) != characterOptionSize {
		t.Fatalf("expected repaired row persisted in DB, ok=%v len=%d err=%v", ok, len(stored), err)
	}
	if got := binary.LittleEndian.Uint16(stored[characterOptionMySkillOpacityIndex*2:]); got != 100 {
		t.Fatalf("persisted opt[96] = %d, want 100", got)
	}

	// 3. Explicit user-chosen values (including 0) are preserved verbatim.
	save := func(opacity, cutscene, partyCutscene uint16) {
		t.Helper()
		pkt := make([]byte, 520)
		binary.LittleEndian.PutUint32(pkt[:4], characterOptionSize)
		copy(pkt[4:516], bytes.Repeat([]byte{0xff}, characterOptionSize))
		binary.LittleEndian.PutUint16(pkt[4+characterOptionMySkillOpacityIndex*2:], opacity)
		binary.LittleEndian.PutUint16(pkt[4+characterOptionMySkillOpacityMigratedIndex*2:], 1)
		binary.LittleEndian.PutUint16(pkt[4+characterOptionShowAuraIndex*2:], 1)
		binary.LittleEndian.PutUint16(pkt[4+characterOptionCutsceneIndex*2:], cutscene)
		binary.LittleEndian.PutUint16(pkt[4+characterOptionCutsceneMigratedIndex*2:], 1)
		binary.LittleEndian.PutUint16(pkt[4+characterOptionPartyCutsceneIndex*2:], partyCutscene)
		binary.LittleEndian.PutUint16(pkt[4+characterOptionPartyCutsceneMigratedIndex*2:], 1)
		if err := saveCharacterOptions(store, accountID, charID, pkt); err != nil {
			t.Fatalf("saveCharacterOptions: %v", err)
		}
	}
	for _, wantOpacity := range []uint16{35, 0} {
		save(wantOpacity, 0, 0)
		body, err = loadCharacterOptions(store, accountID, charID)
		if err != nil {
			t.Fatalf("reload custom options: %v", err)
		}
		if got := u16(body, characterOptionMySkillOpacityIndex); got != wantOpacity {
			t.Fatalf("custom opt[96] = %d, want %d", got, wantOpacity)
		}
		if got := u16(body, characterOptionCutsceneIndex); got != 0 {
			t.Fatalf("custom opt[99] = %d, want 0", got)
		}
		if got := u16(body, characterOptionPartyCutsceneIndex); got != 0 {
			t.Fatalf("custom opt[101] = %d, want 0", got)
		}
	}
}

func TestGeneralOptionsOnEntryRepairsCorruptedSkillOpacityAndCutscenes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "general_opts.db")
	store, err := storage.Open(context.Background(), storage.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	accountID, err := store.DevelopmentAccount(ctx, "general_tester")
	if err != nil {
		t.Fatal(err)
	}

	putTable := func(t *testing.T, tbl []byte) {
		t.Helper()
		pkt := make([]byte, 448)
		binary.LittleEndian.PutUint32(pkt[:4], generalOptionBytes)
		copy(pkt[4:442], tbl)
		if err := saveGeneralOptions(store, accountID, pkt); err != nil {
			t.Fatalf("saveGeneralOptions: %v", err)
		}
	}
	u16 := func(body []byte, idx int) uint16 {
		return binary.LittleEndian.Uint16(body[4+idx*2:])
	}

	// 1. Corrupted 0xFFFF values at 0x0d, 0x44, 0x61 are repaired and persisted.
	corrupted := bytes.Repeat([]byte{0xff, 0x7f}, generalOptionBytes/2)
	binary.LittleEndian.PutUint16(corrupted[generalOptionCutsceneIndex*2:], 0xffff)
	binary.LittleEndian.PutUint16(corrupted[generalOptionMySkillOpacityIndex*2:], 0xffff)
	binary.LittleEndian.PutUint16(corrupted[generalOptionPartyCutsceneIndex*2:], 0xffff)
	putTable(t, corrupted)

	body, err := generalOptionsOnEntry(store, accountID)
	if err != nil {
		t.Fatalf("generalOptionsOnEntry(corrupted): %v", err)
	}
	if got := u16(body, generalOptionCutsceneIndex); got != 1 {
		t.Fatalf("repaired acct opt[0x0d] = %#x, want 1", got)
	}
	if got := u16(body, generalOptionMySkillOpacityIndex); got != 100 {
		t.Fatalf("repaired acct opt[0x44] = %#x, want 100", got)
	}
	if got := u16(body, generalOptionPartyCutsceneIndex); got != 1 {
		t.Fatalf("repaired acct opt[0x61] = %#x, want 1", got)
	}
	if got := u16(body, 0); got != 0x7fff {
		t.Fatalf("unrelated acct opt[0] = %#x, want 0x7fff", got)
	}
	var persisted []byte
	ok, err := store.Database().Get(generalOptionsTable, strconv.FormatInt(accountID, 10), &persisted)
	if err != nil || !ok || len(persisted) != generalOptionBytes {
		t.Fatalf("expected repaired general options persisted in DB, ok=%v len=%d err=%v", ok, len(persisted), err)
	}
	if got := binary.LittleEndian.Uint16(persisted[generalOptionCutsceneIndex*2:]); got != 1 {
		t.Fatalf("persisted acct opt[0x0d] = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(persisted[generalOptionMySkillOpacityIndex*2:]); got != 100 {
		t.Fatalf("persisted acct opt[0x44] = %d, want 100", got)
	}
	if got := binary.LittleEndian.Uint16(persisted[generalOptionPartyCutsceneIndex*2:]); got != 1 {
		t.Fatalf("persisted acct opt[0x61] = %d, want 1", got)
	}

	// 2. Native 0x7fff defaults are preserved untouched.
	defaults := bytes.Repeat([]byte{0xff, 0x7f}, generalOptionBytes/2)
	putTable(t, defaults)
	body, err = generalOptionsOnEntry(store, accountID)
	if err != nil {
		t.Fatalf("generalOptionsOnEntry(defaults): %v", err)
	}
	for _, idx := range []int{generalOptionCutsceneIndex, generalOptionMySkillOpacityIndex, generalOptionPartyCutsceneIndex} {
		if got := u16(body, idx); got != 0x7fff {
			t.Fatalf("default sentinel acct opt[%#x] = %#x, want 0x7fff", idx, got)
		}
	}

	// 3. Explicit user values (0x44=40, 0x0d=0, 0x61=0) are preserved untouched.
	custom := bytes.Repeat([]byte{0xff, 0x7f}, generalOptionBytes/2)
	binary.LittleEndian.PutUint16(custom[generalOptionCutsceneIndex*2:], 0)
	binary.LittleEndian.PutUint16(custom[generalOptionMySkillOpacityIndex*2:], 40)
	binary.LittleEndian.PutUint16(custom[generalOptionPartyCutsceneIndex*2:], 0)
	putTable(t, custom)
	body, err = generalOptionsOnEntry(store, accountID)
	if err != nil {
		t.Fatalf("generalOptionsOnEntry(custom): %v", err)
	}
	if got := u16(body, generalOptionCutsceneIndex); got != 0 {
		t.Fatalf("custom acct opt[0x0d] = %d, want 0", got)
	}
	if got := u16(body, generalOptionMySkillOpacityIndex); got != 40 {
		t.Fatalf("custom acct opt[0x44] = %d, want 40", got)
	}
	if got := u16(body, generalOptionPartyCutsceneIndex); got != 0 {
		t.Fatalf("custom acct opt[0x61] = %d, want 0", got)
	}
}
