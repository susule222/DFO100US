package protocol

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestDecodeDarkKnightComboSaveLiveAndMultiSlot(t *testing.T) {
	// Live capture from events.jsonl L5143: tree=0, count=1, comboID=119 (0x0077), stages=0, mode=0, pad=00 00.
	live, err := hex.DecodeString("0001770000000000")
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeDarkKnightComboSave(live)
	if err != nil {
		t.Fatalf("DecodeDarkKnightComboSave(live): %v", err)
	}
	if req.Tree != 0 || req.Selected || req.Mode != 0 || len(req.Slots) != 1 {
		t.Fatalf("unexpected live decode: %+v", req)
	}
	if req.Slots[0].ComboSkillID != 119 || len(req.Slots[0].Stages) != 0 {
		t.Fatalf("unexpected slot 0: %+v", req.Slots[0])
	}

	// Selected tree (0xff), 2 slots with 5 stages and 2 stages, PvP mode 2.
	multi := []byte{
		0xff, 2,
		118, 0, 5, 5, 0, 8, 0, 46, 0, 20, 0, 64, 0,
		123, 0, 2, 108, 0, 77, 0,
		2,
		0, 0, 0,
	}
	req2, err := DecodeDarkKnightComboSave(multi)
	if err != nil {
		t.Fatalf("DecodeDarkKnightComboSave(multi): %v", err)
	}
	if !req2.Selected || req2.Tree != 0 || req2.Mode != 2 || len(req2.Slots) != 2 {
		t.Fatalf("unexpected multi decode: %+v", req2)
	}
	wantS0 := []uint16{5, 8, 46, 20, 64}
	for i, w := range wantS0 {
		if req2.Slots[0].Stages[i] != w {
			t.Fatalf("slot 0 stage %d = %d, want %d", i, req2.Slots[0].Stages[i], w)
		}
	}
	if req2.Slots[1].ComboSkillID != 123 || len(req2.Slots[1].Stages) != 2 || req2.Slots[1].Stages[0] != 108 || req2.Slots[1].Stages[1] != 77 {
		t.Fatalf("unexpected slot 1: %+v", req2.Slots[1])
	}

	// Reject invalid combo ID, stage count > 5, zero stage ID, bad mode.
	badCases := [][]byte{
		{0, 1, 117, 0, 0, 0},
		{0, 1, 118, 0, 6, 1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 6, 0, 0},
		{0, 1, 118, 0, 1, 0, 0, 0},
		{0, 0, 1},
		{2, 0, 0},
	}
	for i, bc := range badCases {
		if _, err := DecodeDarkKnightComboSave(bc); err == nil {
			t.Fatalf("bad case %d (%x) unexpectedly succeeded", i, bc)
		}
	}
}

func TestDecodeDarkKnightComboClearAndAck(t *testing.T) {
	live, err := hex.DecodeString("00000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeDarkKnightComboClear(live)
	if err != nil {
		t.Fatalf("DecodeDarkKnightComboClear(live): %v", err)
	}
	if req.Tree != 0 || req.Selected || req.Mode != 0 {
		t.Fatalf("unexpected clear decode: %+v", req)
	}
	req2, err := DecodeDarkKnightComboClear([]byte{0xff, 2, 0, 0})
	if err != nil || !req2.Selected || req2.Tree != 0 || req2.Mode != 2 {
		t.Fatalf("unexpected selected clear decode: %+v, err=%v", req2, err)
	}
	if ack := DarkKnightComboClearAck(); !bytes.Equal(ack, []byte{1}) {
		t.Fatalf("DarkKnightComboClearAck() = %x, want 01", ack)
	}
}

func TestDarkKnightComboInfoNotiExactBytes(t *testing.T) {
	trees := [2]map[uint16][]uint16{
		{
			120: {64, 20},
			118: {5, 8, 46},
			121: nil, // omitted
		},
		{
			119: {108},
		},
	}
	got, err := DarkKnightComboInfoNoti(true, trees)
	if err != nil {
		t.Fatalf("DarkKnightComboInfoNoti: %v", err)
	}
	want := []byte{
		1, // refresh
		2, // tree count
		// tree 0
		0, 2,
		118, 0, 3, 5, 0, 8, 0, 46, 0,
		120, 0, 2, 64, 0, 20, 0,
		// tree 1
		1, 1,
		119, 0, 1, 108, 0,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("DarkKnightComboInfoNoti =\n  %x\nwant\n  %x", got, want)
	}

	empty, err := DarkKnightComboInfoNoti(false, [2]map[uint16][]uint16{})
	if err != nil {
		t.Fatalf("DarkKnightComboInfoNoti(empty): %v", err)
	}
	wantEmpty := []byte{0, 2, 0, 0, 1, 0}
	if !bytes.Equal(empty, wantEmpty) {
		t.Fatalf("empty noti = %x, want %x", empty, wantEmpty)
	}
}
