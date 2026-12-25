package protocol

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestCurrentNativeCardPackets(t *testing.T) {
	check := func(name string, p []byte) {
		t.Helper()
		b, e := os.ReadFile("testdata/native_" + name + ".json")
		if e != nil {
			t.Fatal(e)
		}
		var f struct {
			Payload  string `json:"payload_hex"`
			Consumed int
		}
		if e = json.Unmarshal(b, &f); e != nil {
			t.Fatal(e)
		}
		if hex.EncodeToString(p) != f.Payload || len(p) != f.Consumed {
			t.Fatal(name, "native cursor mismatch")
		}
	}
	check("card_scroll", nil)
	check("card_layout", CardLayout()[1:])
	for i := 0; i < 4; i++ {
		p, e := CardSelected(i)
		if e != nil {
			t.Fatal(e)
		}
		check(fmt.Sprintf("card_free_%d", i), p[1:])
	}
	for s := byte(1); s <= 2; s++ {
		for o := byte(0); o <= 2; o++ {
			check(fmt.Sprintf("card_exit_%d_%d", s, o), SettlementExitSuccess(SettlementExit{s, o})[1:])
		}
	}
	r := ClearRewardState{BaseExperience: 500, ScoreExperience: 50, MonsterExperience: 1234}
	r.Cards[0] = []CardReward{{Template: 0, Amount: 5}, {Template: 1012, Amount: 1}}
	p, e := ClearReward(r)
	if e != nil {
		t.Fatal(e)
	}
	check("clear_reward_cards", p)
	for _, p := range [][]byte{nil, {0}, {2, 0}, {0, 4}, {0, 0, 1}, {0, 0, 0, 0, 0, 0, 0, 1}} {
		if _, e := DecodeCardSelection(p); e == nil {
			t.Fatal("malformed card selection", p)
		}
	}
	for _, p := range [][]byte{{0, 0}, {3, 0}, {1, 4, 1}, {2}, {1, 2, 0, 0, 0, 0, 0, 0}, {1, 2, 1, 1, 0, 0, 0, 0}} {
		if _, e := DecodeSettlementExit(p); e == nil {
			t.Fatal("malformed exit", p)
		}
	}
	for _, raw := range []string{"01020100000000000000000000000000", "01030100000000000000000000000000"} {
		p, _ := hex.DecodeString(raw)
		r, e := DecodeSettlementExit(p)
		if e != nil || r.State != 1 || r.Option != p[1] {
			t.Fatal("captured exit refused", r, e)
		}
	}
}

func TestPartyCardLayoutAndSelection(t *testing.T) {
	layout := CardLayoutForParty(3)
	if len(layout) != 17 || layout[0] != 1 {
		t.Fatalf("unexpected layout header/len: %x", layout)
	}
	// Slots 0..2 active (1), slots 3..7 empty (0xFFFF).
	for i := 0; i < 8; i++ {
		v := uint16(layout[1+i*2]) | uint16(layout[2+i*2])<<8
		want := uint16(0xffff)
		if i < 3 {
			want = 1
		}
		if v != want {
			t.Fatalf("layout slot %d = %#x want %#x", i, v, want)
		}
	}
	// Player picks card 1 in a 3-member party -> AI 1 gets card 0, AI 2 gets card 2.
	p, err := CardSelectedParty(1, -1, 3, false, nil)
	if err != nil {
		t.Fatalf("CardSelectedParty: %v", err)
	}
	// Byte offsets: [0]=1, then 4 bytes per card (freeOwner, paidOwner, paidCount, extra).
	wantOwners := [8]byte{1, 0, 2, 255, 255, 255, 255, 255}
	for i := 0; i < 8; i++ {
		got := p[1+i*4]
		if got != wantOwners[i] {
			t.Fatalf("card %d freeOwner=%d want %d", i, got, wantOwners[i])
		}
	}

	// Before human picks (freeIndex == -1), AI slots 1 and 2 must already pick cards 1 and 2, leaving card 0 open (255).
	pre, err := CardSelectedParty(-1, -1, 3, false, nil)
	if err != nil {
		t.Fatalf("CardSelectedParty pre-pick: %v", err)
	}
	wantPre := [8]byte{255, 1, 2, 255, 255, 255, 255, 255}
	for i := 0; i < 8; i++ {
		if pre[1+i*4] != wantPre[i] {
			t.Fatalf("pre-pick card %d freeOwner=%d want %d", i, pre[1+i*4], wantPre[i])
		}
	}

	// CardSelectedPartyFull assigns both free and bottom-row gold cards for AI slots 1 and 2 without clobbering slot 0.
	pRewards := []CardReward{{Template: 0, Amount: 0}, {Template: 1001, Amount: 1}}
	aiRewards := []CardReward{{Template: 0, Amount: 0}, {Template: 2002, Amount: 1}}
	full, err := CardSelectedPartyFull(0, 0, 3, true, pRewards, aiRewards)
	if err != nil {
		t.Fatalf("CardSelectedPartyFull: %v", err)
	}
	off := 1
	wantFree := [8]byte{0, 1, 2, 255, 255, 255, 255, 255}
	wantPaid := [8]byte{0, 1, 2, 255, 255, 255, 255, 255}
	for i := 0; i < 8; i++ {
		fo, po, pc := full[off], full[off+1], full[off+2]
		off += 3 + int(pc)*8 + 1
		if fo != wantFree[i] {
			t.Fatalf("full card %d freeOwner=%d want %d", i, fo, wantFree[i])
		}
		if po != wantPaid[i] {
			t.Fatalf("full card %d paidOwner=%d want %d", i, po, wantPaid[i])
		}
		if i < 3 && pc != 2 {
			t.Fatalf("full card %d paidCount=%d want 2", i, pc)
		}
	}
	if off != len(full) {
		t.Fatalf("full snapshot length mismatch: parsed %d len %d", off, len(full))
	}
}

func TestCardSelectedPartyFullForSlot(t *testing.T) {
	pRewards := []CardReward{{Template: 0, Amount: 0}, {Template: 1001, Amount: 1}}
	aiRewards := []CardReward{{Template: 0, Amount: 0}, {Template: 2002, Amount: 1}}

	// localSlot=0 picking card 2 in a 4-member party: AI slots 1,2,3 get cards 0,1,3.
	s0, err := CardSelectedPartyFullForSlot(0, 2, 1, 4, true, pRewards, aiRewards)
	if err != nil {
		t.Fatalf("localSlot=0: %v", err)
	}
	wantFree0 := [8]byte{1, 2, 0, 3, 255, 255, 255, 255}
	wantPaid0 := [8]byte{1, 0, 2, 3, 255, 255, 255, 255}
	off := 1
	for i := 0; i < 8; i++ {
		fo, po, pc := s0[off], s0[off+1], s0[off+2]
		extra := s0[off+3+int(pc)*8]
		off += 3 + int(pc)*8 + 1
		if fo != wantFree0[i] || po != wantPaid0[i] {
			t.Fatalf("s0 card %d got free=%d paid=%d want free=%d paid=%d", i, fo, po, wantFree0[i], wantPaid0[i])
		}
		if (i == 0 && extra != 1) || (i != 0 && extra != 0) {
			t.Fatalf("s0 card %d neoExtra=%d unexpected", i, extra)
		}
	}

	// localSlot=2 picking card 1 in a 4-member party: AI slots 0,1,3 get cards 0,2,3; neoExtra on slot 2.
	s2, err := CardSelectedPartyFullForSlot(2, 1, 3, 4, true, pRewards, aiRewards)
	if err != nil {
		t.Fatalf("localSlot=2: %v", err)
	}
	wantFree2 := [8]byte{0, 2, 1, 3, 255, 255, 255, 255}
	wantPaid2 := [8]byte{0, 1, 3, 2, 255, 255, 255, 255}
	off = 1
	for i := 0; i < 8; i++ {
		fo, po, pc := s2[off], s2[off+1], s2[off+2]
		extra := s2[off+3+int(pc)*8]
		off += 3 + int(pc)*8 + 1
		if fo != wantFree2[i] || po != wantPaid2[i] {
			t.Fatalf("s2 card %d got free=%d paid=%d want free=%d paid=%d", i, fo, po, wantFree2[i], wantPaid2[i])
		}
		if (i == 2 && extra != 1) || (i != 2 && extra != 0) {
			t.Fatalf("s2 card %d neoExtra=%d unexpected", i, extra)
		}
	}
	if off != len(s2) {
		t.Fatalf("s2 snapshot length mismatch: parsed %d len %d", off, len(s2))
	}
}
