package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestNativeMutationsAndUnlock(t *testing.T) {
	buy, e := SkillPurchaseSuccess(0, 10, 0, []LearnedSkill{{ID: 46, Level: 2, Slot: 14}})
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range []struct {
		name string
		body []byte
	}{{"skill_mutation_28", SkillMoveSuccess(SkillMove{Tree: 0, From: 1, To: 3})[1:]}, {"skill_mutation_29", buy[1:]}, {"delete_1", DeleteCharacterSuccess(2)[1:]}} {
		p, e := os.ReadFile("testdata/native_" + r.name + ".json")
		if e != nil {
			t.Fatal(e)
		}
		var v struct {
			Payload string `json:"payload_hex"`
		}
		if e = json.Unmarshal(p, &v); e != nil {
			t.Fatal(e)
		}
		if hex.EncodeToString(r.body) != v.Payload {
			t.Fatal(r.name, "native mismatch")
		}
	}
}
func TestCurrentLearningRequestTail(t *testing.T) {
	p := []byte{0, 1, 46, 0, 0, 1, 0, 0, 0, 0}
	p = append(p, requestDigest(p)...)
	p = append(p, make([]byte, 2)...)
	r, e := DecodeSkillPurchase(p)
	if e != nil || r.Entries[0].ID != 46 {
		t.Fatal(r, e)
	}
	for _, i := range []int{4, 5, 6, 7, 8, 9, 15} {
		bad := bytes.Clone(p)
		bad[i] = 2
		if i == 5 {
			bad[i] = 0
		}
		if _, e = DecodeSkillPurchase(bad); e == nil {
			t.Fatal("accepted bad field", i)
		}
	}
	m := []byte{0, 1, 3, 255, 255, 255, 255}
	m = append(m, requestDigest(m)...)
	m = append(m, make([]byte, 5)...)
	if _, e = DecodeSkillMove(m); e != nil {
		t.Fatal(e)
	}
	name := "DeleteMe"
	d := binary.LittleEndian.AppendUint32([]byte{2, 0}, uint32(len(name)))
	d = append(d, []byte(name)...)
	d = append(d, 0, 0)
	x, e := DecodeDeleteCharacter(d)
	if e != nil || x.Name != name || x.Slot != 2 {
		t.Fatal(x, e)
	}
	d[len(d)-1] = 1
	if _, e = DecodeDeleteCharacter(d); e == nil {
		t.Fatal("delete nonzero tail")
	}
}

func TestUS100ManualSkillPurchase(t *testing.T) {
	p, err := hex.DecodeString("00052e0000010500000119000001100000010b00000100c1d56e890000000000")
	if err != nil {
		t.Fatal(err)
	}
	r, err := DecodeSkillPurchase(p)
	ids := []uint16{46, 5, 25, 16, 11}
	if err != nil || len(r.Entries) != len(ids) || r.Tree != 0 {
		t.Fatalf("decode: %+v %v", r, err)
	}
	for i, v := range r.Entries {
		if v.ID != ids[i] || v.Refund != 0 || v.Delta != 1 {
			t.Fatalf("entry %d: %+v", i, v)
		}
	}
	for _, i := range []int{0, 1, 4, 5, 22, 23, 26, 31} {
		bad := bytes.Clone(p)
		bad[i] ^= 1
		if _, err := DecodeSkillPurchase(bad); err == nil {
			t.Errorf("accepted changed byte %d", i)
		}
	}
}

func TestSkillInitDecodeAndAck(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in       []byte
		wantTree byte
		wantMode byte
	}{
		{"1-byte", []byte{1}, 1, 0},
		{"2-byte-auto", []byte{0, 1}, 0, 1},
		{"8-byte-live-pve-auto", []byte{0, 1, 0, 0, 0, 0, 0, 0}, 0, 1},
		{"8-byte-pvp-auto", []byte{1, 3, 0, 0, 0, 0, 0, 0}, 1, 3},
		{"16-byte-padded", []byte{0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, 0, 2},
	} {
		tree, mode, err := DecodeSkillInit(tc.in)
		if err != nil || tree != tc.wantTree || mode != tc.wantMode {
			t.Fatalf("%s: got (%d, %d, %v), want (%d, %d, nil)", tc.name, tree, mode, err, tc.wantTree, tc.wantMode)
		}
	}
	for _, bad := range [][]byte{
		{},
		{0, 1, 0},
		{0, 1, 0, 0, 0, 0, 0, 1},
		{2, 0, 0, 0, 0, 0, 0, 0},
		{0, 4, 0, 0, 0, 0, 0, 0},
	} {
		if _, _, err := DecodeSkillInit(bad); err == nil {
			t.Fatalf("expected error for bad CMD 483 payload %x", bad)
		}
	}
	if got := SkillInitSuccess(0, false); !bytes.Equal(got, []byte{1, 0, 0}) {
		t.Fatalf("SkillInitSuccess(0, false) = %x, want 010000", got)
	}
	if got := SkillInitSuccess(1, true); !bytes.Equal(got, []byte{1, 1, 1}) {
		t.Fatalf("SkillInitSuccess(1, true) = %x, want 010101", got)
	}
}

func TestUS100AutoAllocateSkillPurchase(t *testing.T) {
	makePkt := func(mode byte) []byte {
		base := []byte{0, 2, 46, 0, 0, 1, 5, 0, 0, 1, mode}
		full := append(base, requestDigest(base)...)
		for len(full)%8 != 0 {
			full = append(full, 0)
		}
		return full
	}
	for _, mode := range []byte{1, 3} {
		r, err := DecodeSkillPurchase(makePkt(mode))
		if err != nil || r.Mode != mode || len(r.Entries) != 2 {
			t.Fatalf("mode %d: got %+v err=%v", mode, r, err)
		}
	}
	if _, err := DecodeSkillPurchase(makePkt(2)); err == nil {
		t.Fatal("expected mode 2 to be rejected")
	}
	for _, mode := range []byte{0, 1, 3} {
		ack, err := SkillPurchaseSuccessWithMode(0, 10, 5, []LearnedSkill{{ID: 46, Level: 2, Slot: 14}}, mode)
		if err != nil {
			t.Fatalf("SkillPurchaseSuccessWithMode(%d): %v", mode, err)
		}
		// Header(1+1+2+2+1=7) + 1*entry(5) + tail(3) = 15 bytes; tail[0] echoes mode.
		if len(ack) != 15 || ack[12] != mode || ack[13] != 0 || ack[14] != 0 {
			t.Fatalf("SkillPurchaseSuccessWithMode(%d) = %x, want tail [%02x 00 00]", mode, ack, mode)
		}
	}
}
