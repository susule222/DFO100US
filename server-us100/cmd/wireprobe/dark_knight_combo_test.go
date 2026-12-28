package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestDarkKnightComboWireprobeFlow(t *testing.T) {
	if !observedGameRequest(protocol.CmdDarkKnightComboSave) {
		t.Fatalf("observedGameRequest(%d) = false", protocol.CmdDarkKnightComboSave)
	}
	if !observedGameRequest(protocol.CmdDarkKnightComboClear) {
		t.Fatalf("observedGameRequest(%d) = false", protocol.CmdDarkKnightComboClear)
	}

	ctx := context.Background()
	c, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := character.LoadLearningCatalog("../../configs/us100/skills.generated.json", c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "dk.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	prof := c.Professions[character.DarkKnightProfession]
	rawState, err := json.Marshal(character.State{
		Level:           100,
		SkillPoints:     [2]uint16{15000, 15000},
		TechniquePoints: [2]uint16{51, 51},
		InitialSkills:   prof.InitialSkills,
		SourcePath:      prof.Path,
		SourceSHA256:    prof.RawSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "50", map[string]any{
			"id":             50,
			"account_id":     42,
			"wire_id":        12,
			"profession":     character.DarkKnightProfession,
			"config_version": c.Source.Checksum,
			"state":          json.RawMessage(rawState),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(42, 50)
	if err != nil {
		t.Fatal(err)
	}
	cs := &character.Service{Store: store, Catalog: c, Learning: l, V224: true}
	w := &worldSession{role: role, characters: cs}
	var session skillSession

	// CMD 500 saves combo and returns NO outbound packet (no ACK 500, never NOTI 500).
	saveBody := []byte{0, 1, 118, 0, 2, 5, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0}
	out, err := session.handle(cs, w, protocol.CmdDarkKnightComboSave, saveBody, append([]byte{1}, saveBody...))
	if err != nil {
		t.Fatalf("CMD 500 handle: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("CMD 500 must emit no outbound packet, got %+v", out)
	}

	// Verify entry payload order: NOTI 19 followed immediately by NOTI 433.
	skillsBody, err := cs.EntrySkills(w.role)
	if err != nil {
		t.Fatal(err)
	}
	comboBody, err := cs.EntryDarkKnightCombos(w.role, true)
	if err != nil {
		t.Fatal(err)
	}
	wantCombo := []byte{1, 2, 0, 1, 118, 0, 2, 5, 0, 8, 0, 1, 0}
	if !bytes.Equal(comboBody, wantCombo) {
		t.Fatalf("EntryDarkKnightCombos = %x, want %x", comboBody, wantCombo)
	}
	entry := entryPayloads{Skills: skillsBody, DarkKnightCombos: comboBody}
	pkts := entry.packets()
	idx19, idx433 := -1, -1
	for i, pkt := range pkts {
		if pkt.Kind == 0 && pkt.ID == 19 {
			idx19 = i
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiDarkKnightComboInfo {
			idx433 = i
		}
	}
	if idx19 < 0 || idx433 != idx19+1 {
		t.Fatalf("expected NOTI 433 immediately after NOTI 19, got idx19=%d idx433=%d", idx19, idx433)
	}

	// CMD 502 clears combo and returns ACK 502 [1].
	clearBody := make([]byte, 16)
	outClear, err := session.handle(cs, w, protocol.CmdDarkKnightComboClear, clearBody, append([]byte{2}, clearBody...))
	if err != nil {
		t.Fatalf("CMD 502 handle: %v", err)
	}
	if len(outClear) != 1 || outClear[0].Kind != 1 || outClear[0].ID != protocol.CmdDarkKnightComboClear || !bytes.Equal(outClear[0].Payload, []byte{1}) {
		t.Fatalf("unexpected CMD 502 response: %+v", outClear)
	}
	afterClear, err := cs.EntryDarkKnightCombos(w.role, true)
	if err != nil || !bytes.Equal(afterClear, []byte{1, 2, 0, 0, 1, 0}) {
		t.Fatalf("after CMD 502 combos = %x, err=%v", afterClear, err)
	}

	// CMD 483 (SkillInit) refresh emits NOTI 433 right after NOTI 19.
	resetBody := []byte{0, 0}
	outReset, err := session.handle(cs, w, protocol.CmdSkillInit, resetBody, append([]byte{3}, resetBody...))
	if err != nil {
		t.Fatalf("CMD SkillInit handle: %v", err)
	}
	r19, r433 := -1, -1
	for i, pkt := range outReset {
		if pkt.Kind == 0 && pkt.ID == 19 {
			r19 = i
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiDarkKnightComboInfo {
			r433 = i
		}
	}
	if r19 < 0 || r433 != r19+1 {
		t.Fatalf("expected NOTI 433 right after NOTI 19 on SkillInit, got r19=%d r433=%d", r19, r433)
	}
}
