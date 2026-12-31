package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/storage"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestUS100ClassAdvancementAndResetWireFlow(t *testing.T) {
	const dir = "../../configs/us100/"
	cat, err := catalog.LoadCharacters(dir + "characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := character.LoadLearningCatalog(dir+"skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := catalog.LoadProgression(dir + "progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "adv_wire.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof := cat.Professions[0]
	fullSP := character.CumulativeSP(prog.SkillPoints, 32)
	initState := character.State{
		Level:         32,
		SkillPoints:   [2]uint16{125, fullSP},
		Advancement:   0,
		Attributes:    prof.InitialAttributes,
		InitialSkills: prof.InitialSkills,
		LearnedSkills: [2]map[uint16]byte{{1: 5}, nil},
		SourcePath:    prof.Path,
		SourceSHA256:  prof.RawSHA256,
	}
	raw, _ := json.Marshal(initState)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "2", map[string]any{
			"id":             2,
			"wire_id":        2,
			"account_id":     1,
			"name":           "WireAdvancement",
			"profession":     0,
			"config_version": cat.Source.Checksum,
			"state":          json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	cs := &character.Service{Store: store, Catalog: cat, Learning: tree, V224: true}
	ps := &character.ProgressionService{Catalog: prog, Professions: cat}
	w := &worldSession{role: role, level: 32, progression: ps}
	var sess skillSession

	// 1. CMD 1880: live v224 Weapon Master request shape (0 -> 1), through
	// the same framing, decryption and checksum path used by the gateway.
	const chargeCrash = 68 // Lv30 Weapon Master skill, absent in the base palette.
	before, err := cs.EntrySkills(role)
	if err != nil {
		t.Fatal(err)
	}
	requireAdvancementSkillRank(t, before, chargeCrash, -1)
	requireAdvancementSkillRank(t, before, 281, -1)
	requireAdvancementSkillRank(t, before, 305, -1)
	// Prefix is opaque to the decoder; don't publish native stack contents.
	req1880, err := hex.DecodeString("0102030405060708090a0b0c0d010000")
	if err != nil {
		t.Fatal(err)
	}
	keys := bytes.Repeat([]byte{0x25}, wire.SessionKeyBytes)
	raw1880, err := wire.BuildClientFrame(keys, 1, protocol.CmdChangeGrowType, 1, req1880[:14])
	if err != nil {
		t.Fatal(err)
	}
	frame, err := wire.ReadClient(bytes.NewReader(raw1880))
	if err != nil {
		t.Fatal(err)
	}
	plain, verified, err := wire.DecryptClientFrame(keys, frame)
	if err != nil || !verified || !bytes.Equal(plain, req1880) {
		t.Fatalf("CMD 1880 decrypt: verified=%t body=%x err=%v", verified, plain, err)
	}
	plan, err := sess.handle(cs, w, frame.ID, plain, frame.Raw)
	if err != nil {
		t.Fatalf("CMD 1880 failed: %v", err)
	}
	if len(plan) < 4 {
		t.Fatalf("expected >=4 outbound packets for CMD 1880, got %d", len(plan))
	}
	// CRITICAL binary invariant: NOTI 2 and NOTI 19 MUST precede ACK 1880.
	if plan[0].Kind != 0 || plan[0].ID != 2 || plan[1].Kind != 0 || plan[1].ID != 19 || plan[2].Kind != 1 || plan[2].ID != 1880 || !bytes.Equal(plan[2].Payload, []byte{1}) {
		t.Fatalf("unexpected CMD 1880 sequence: (%d,%d) -> (%d,%d) -> (%d,%d, %x)", plan[0].Kind, plan[0].ID, plan[1].Kind, plan[1].ID, plan[2].Kind, plan[2].ID, plan[2].Payload)
	}
	requireAdvancementSkillRank(t, plan[1].Payload, chargeCrash, 0)
	var st character.State
	if err := json.Unmarshal(w.role.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.Advancement != 1 || st.SkillPoints[0] != fullSP || len(st.LearnedSkills[0]) != 0 {
		t.Fatalf("unexpected state after CMD 1880: adv=%d sp=%d learned=%v", st.Advancement, st.SkillPoints[0], st.LearnedSkills[0])
	}
	saved, applied, err := cs.Learn(context.Background(), w.role, "test-charge-crash", protocol.SkillPurchase{
		Entries: []protocol.SkillPurchaseEntry{{ID: chargeCrash, Delta: 1}},
	})
	if err != nil || !applied {
		t.Fatalf("learn Lv30 skill after CMD 1880: applied=%t err=%v", applied, err)
	}
	var learned character.State
	if err := json.Unmarshal(saved.State, &learned); err != nil || learned.LearnedSkills[0][chargeCrash] != 1 || learned.SkillPoints[0] != fullSP-30 {
		t.Fatalf("Lv30 skill purchase: rank=%d sp=%d err=%v", learned.LearnedSkills[0][chargeCrash], learned.SkillPoints[0], err)
	}
	w.role = saved

	// 2. CMD 777 (free class change 1 -> 5 Ghostblade) with 15-byte payload.
	req777 := make([]byte, 15)
	req777[13] = 5
	plan, err = sess.handle(cs, w, protocol.CmdReGrowupChange, req777, req777)
	if err != nil {
		t.Fatalf("CMD 777 failed: %v", err)
	}
	if plan[2].ID != 777 || len(plan[2].Payload) != 5 || plan[2].Payload[4] != 5 {
		t.Fatalf("unexpected ACK 777: id=%d payload=%x", plan[2].ID, plan[2].Payload)
	}
	requireAdvancementSkillRank(t, plan[1].Payload, 281, 1)
	requireAdvancementSkillRank(t, plan[1].Payload, 305, 1)
	requireAdvancementSkillRank(t, plan[1].Payload, 283, 0) // Manual SP purchase, not a free passive.
	requireAdvancementSkillRank(t, plan[1].Payload, 295, 0) // Above this character's level.
	if err := json.Unmarshal(w.role.State, &st); err != nil || st.SkillPoints != [2]uint16{fullSP, fullSP} ||
		len(st.LearnedSkills[0]) != 0 || len(st.LearnedSkills[1]) != 0 {
		t.Fatalf("free ranks wrote learned skills or spent SP: %+v, %v", st, err)
	}
	for _, id := range []uint16{281, 305} {
		for tree := byte(0); tree < 2; tree++ {
			for refund := byte(0); refund < 2; refund++ {
				if _, _, err := cs.Learn(context.Background(), w.role, "cannot-purchase-or-refund-free-rank", protocol.SkillPurchase{
					Tree: tree, Entries: []protocol.SkillPurchaseEntry{{ID: id, Delta: 1, Refund: refund}},
				}); err == nil {
					t.Fatalf("free rank accepted manual transaction: ID=%d style=%d refund=%d", id, tree, refund)
				}
			}
		}
	}
	req483 := []byte{0x00, 0x01}
	reset, err := sess.handle(cs, w, protocol.CmdSkillInit, req483, req483)
	if err != nil || len(reset) < 2 || reset[1].ID != 19 {
		t.Fatalf("missing NOTI 19 on Ghostblade reset: %v", err)
	}
	requireAdvancementSkillRank(t, reset[1].Payload, 281, 1)
	requireAdvancementSkillRank(t, reset[1].Payload, 305, 1)

	// 3. CMD 494 (class change ticket 5 -> 1 Weapon Master) with 4-byte payload.
	req494 := []byte{0x0c, 0x00, 0x01, 0x00}
	plan, err = sess.handle(cs, w, protocol.CmdUseRightChangeGrowType, req494, req494)
	if err != nil {
		t.Fatalf("CMD 494 failed: %v", err)
	}
	if plan[0].ID != 2 || plan[1].ID != 19 || plan[2].ID != 494 || len(plan[2].Payload) != 0 {
		t.Fatalf("unexpected CMD 494 response: %d -> %d -> %d", plan[0].ID, plan[1].ID, plan[2].ID)
	}

	requireAdvancementSkillRank(t, plan[1].Payload, 281, -1)
	requireAdvancementSkillRank(t, plan[1].Payload, 305, -1)

	// 4. CMD 483 (Skill Reset) with 2-byte payload (tree=0, mode=1 -> auto-allocate).
	plan, err = sess.handle(cs, w, protocol.CmdSkillInit, req483, []byte("second reset frame"))
	if err != nil {
		t.Fatalf("CMD 483 failed: %v", err)
	}
	if len(plan) != 3 || plan[0].ID != 483 || len(plan[0].Payload) != 3 ||
		plan[0].Payload[0] != 1 || plan[0].Payload[1] != 0 || plan[0].Payload[2] != 1 ||
		plan[1].ID != 19 || plan[2].ID != 33 {
		t.Fatalf("unexpected CMD 483 auto-allocate plan: %+v", plan)
	}

	// 5. Live 8-byte cipher-padded CMD 483: PvE auto (mode=1) -> [1,0,1].
	req483Auto := []byte{0x00, 0x01, 0, 0, 0, 0, 0, 0}
	plan, err = sess.handle(cs, w, protocol.CmdSkillInit, req483Auto, []byte("padded auto reset frame"))
	if err != nil {
		t.Fatalf("padded CMD 483 auto failed: %v", err)
	}
	if len(plan) != 3 || plan[0].ID != 483 || string(plan[0].Payload) != string([]byte{1, 0, 1}) {
		t.Fatalf("unexpected padded CMD 483 auto ACK: %+v", plan)
	}

	// 6. Live 8-byte cipher-padded CMD 483: PvE manual reset (mode=0) -> [1,0,0].
	req483Manual := []byte{0x00, 0x00, 0, 0, 0, 0, 0, 0}
	plan, err = sess.handle(cs, w, protocol.CmdSkillInit, req483Manual, []byte("padded manual reset frame"))
	if err != nil {
		t.Fatalf("padded CMD 483 manual failed: %v", err)
	}
	if len(plan) != 3 || plan[0].ID != 483 || string(plan[0].Payload) != string([]byte{1, 0, 0}) {
		t.Fatalf("unexpected padded CMD 483 manual ACK: %+v", plan)
	}

	// 7. PvP auto-allocate reset (mode=3) -> [1,0,1] without wiping PvE learned skills.
	learnedRole, _, err := cs.Learn(context.Background(), w.role, "learn-before-pvp-reset", protocol.SkillPurchase{
		Tree: 0, Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("Learn before PvP reset failed: %v", err)
	}
	w.role = learnedRole
	req483PvP := []byte{0x00, 0x03, 0, 0, 0, 0, 0, 0}
	plan, err = sess.handle(cs, w, protocol.CmdSkillInit, req483PvP, []byte("padded pvp reset frame"))
	if err != nil {
		t.Fatalf("padded CMD 483 PvP failed: %v", err)
	}
	if len(plan) != 4 || plan[0].ID != 483 || string(plan[0].Payload) != string([]byte{1, 0, 1}) ||
		plan[1].Kind != 0 || plan[1].ID != protocol.NotiPvPSkillBinary || len(plan[1].Payload) == 0 ||
		plan[2].Kind != 0 || plan[2].ID != protocol.NotiPvPSkillProto ||
		plan[3].Kind != 0 || plan[3].ID != 33 {
		t.Fatalf("unexpected PvP CMD 483 plan: %+v", plan)
	}
	pvpPB, err := dnfpb.UnwrapLengthPrefixed(plan[2].Payload, 1)
	if err != nil {
		t.Fatalf("PvP CMD 483 NOTI 1223 UnwrapLengthPrefixed failed: %v", err)
	}
	pvpTrees := 0
	if err := dnfpb.DecodeFields(pvpPB, func(f dnfpb.Field) error {
		if f.Number == 2 && f.WireType == dnfpb.WireBytes {
			pvpTrees++
		}
		return nil
	}); err != nil {
		t.Fatalf("PvP CMD 483 NOTI 1223 DecodeFields failed: %v", err)
	}
	if pvpTrees != 2 {
		t.Fatalf("PvP CMD 483 NOTI 1223 got %d field 2 trees, want 2", pvpTrees)
	}
	var afterPvP character.State
	if err := json.Unmarshal(w.role.State, &afterPvP); err != nil {
		t.Fatal(err)
	}
	if afterPvP.LearnedSkills[0][20] != 1 {
		t.Fatalf("PvP CMD 483 wiped PvE skill 20: %+v", afterPvP.LearnedSkills[0])
	}
}

// rank < 0 means this class must not receive the row at all.
func requireAdvancementSkillRank(t *testing.T, payload []byte, id uint64, rank int) {
	t.Helper()
	msg, err := dnfpb.UnwrapLengthPrefixed(payload, 1)
	if err != nil {
		t.Fatal(err)
	}
	styles := 0
	err = dnfpb.DecodeFields(msg, func(tree dnfpb.Field) error {
		if tree.Number != 2 || tree.WireType != dnfpb.WireBytes {
			return nil
		}
		styles++
		found := false
		err := dnfpb.DecodeFields(tree.Bytes, func(row dnfpb.Field) error {
			if row.Number != 3 || row.WireType != dnfpb.WireBytes {
				return nil
			}
			var cell [4]uint64
			if err := dnfpb.DecodeFields(row.Bytes, func(f dnfpb.Field) error {
				if f.Number > 0 && f.Number < 4 && f.WireType == dnfpb.WireVarint {
					cell[f.Number] = f.Varint
				}
				return nil
			}); err != nil {
				return err
			}
			if cell[2] == id {
				found = true
				if cell[1] < 14 || rank >= 0 && cell[3] != uint64(rank) {
					t.Errorf("style %d skill %d slot/rank = %d/%d, want book rank %d", styles, id, cell[1], cell[3], rank)
				}
			}
			return nil
		})
		if found != (rank >= 0) {
			t.Errorf("style %d: skill %d present=%t, want %t", styles, id, found, rank >= 0)
		}
		return err
	})
	if err != nil || styles != 2 {
		t.Fatalf("invalid NOTI 19: styles=%d err=%v", styles, err)
	}
}
