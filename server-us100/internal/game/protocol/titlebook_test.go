package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestTitleBookSpaceRestoreAndUpdate(t *testing.T) {
	row := OrdinaryItem(5, 26648, 1)
	restore, err := US224TitleBookSpaceRestore(1, [][CurrentItemRecordSize]byte{row})
	if err != nil {
		t.Fatalf("US224TitleBookSpaceRestore: %v", err)
	}
	if len(restore) != 3+0xb1 || restore[0] != 19 || binary.LittleEndian.Uint16(restore[1:3]) != 1 {
		t.Fatalf("unexpected restore frame: len=%d header=%x", len(restore), restore[:3])
	}
	if _, err := US224TitleBookSpaceUpdate(5, nil); err == nil {
		t.Fatalf("expected out-of-range tab error")
	}
}

func TestTitleBookQuestsAndUnlockNoti(t *testing.T) {
	p := TitleBookQuestsNoti([]TitleBookQuestEntry{
		{QuestID: 6532, Rem: [3]uint16{9999, 0, 0}},
		{QuestID: 6501, Rem: [3]uint16{0, 0, 0}},
	}, [4]uint32{6501, 6502, 0, 0})
	if len(p) != 4+2*10+16 {
		t.Fatalf("NOTI 345 len = %d, want 40", len(p))
	}
	if got := binary.LittleEndian.Uint32(p[0:4]); got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint32(p[4:8]); got != 6532 {
		t.Fatalf("entry 0 qid = %d, want 6532", got)
	}
	if got := binary.LittleEndian.Uint16(p[8:10]); got != 9999 {
		t.Fatalf("entry 0 rem0 = %d, want 9999", got)
	}
	if got := binary.LittleEndian.Uint32(p[24:28]); got != 6501 {
		t.Fatalf("recent[0] = %d, want 6501", got)
	}

	unlock := TitleBookUnlockNoti(6532, 1, 0, 26648, 0)
	if len(unlock) != 18 {
		t.Fatalf("NOTI 346 len = %d, want 18", len(unlock))
	}
	if binary.LittleEndian.Uint32(unlock[12:16]) != 26648 {
		t.Fatalf("unlock itemID = %d, want 26648", binary.LittleEndian.Uint32(unlock[12:16]))
	}
}

func TestTitleBookCommandsRoundTrip(t *testing.T) {
	moveReqRaw := make([]byte, 24)
	binary.LittleEndian.PutUint32(moveReqRaw[0:4], 3)
	binary.LittleEndian.PutUint32(moveReqRaw[4:8], 13)
	binary.LittleEndian.PutUint32(moveReqRaw[8:12], 26648)
	binary.LittleEndian.PutUint32(moveReqRaw[12:16], 1)
	binary.LittleEndian.PutUint32(moveReqRaw[16:20], 0)
	mv, err := DecodeTitleBookMove(moveReqRaw)
	if err != nil {
		t.Fatalf("DecodeTitleBookMove: %v", err)
	}
	if mv.InvSpace != 3 || mv.InvSlot != 13 || mv.ItemID != 26648 || mv.TabIdx != 1 || mv.SlotIdx != 0 {
		t.Fatalf("unexpected move: %+v", mv)
	}
	if ack := TitleBookMoveSuccess(3, 13, 1, 0); len(ack) != 17 || ack[0] != 1 {
		t.Fatalf("unexpected move success len=%d", len(ack))
	}
	if ref := TitleBookMoveRefused(2, 3, 1); len(ref) != 11 || ref[0] != 0 {
		t.Fatalf("unexpected move refused len=%d", len(ref))
	}

	progRaw := make([]byte, 16)
	binary.LittleEndian.PutUint32(progRaw[0:4], 6532)
	binary.LittleEndian.PutUint16(progRaw[4:6], 1)
	pr, err := DecodeTitleBookQuestProgress(progRaw)
	if err != nil {
		t.Fatalf("DecodeTitleBookQuestProgress: %v", err)
	}
	if pr.QuestID != 6532 || pr.Delta != [3]uint16{1, 0, 0} {
		t.Fatalf("unexpected progress req: %+v", pr)
	}
	if ack := TitleBookQuestProgressSuccess(6532, [3]uint16{9999, 0, 0}); len(ack) != 11 || ack[0] != 1 {
		t.Fatalf("unexpected progress ack len=%d", len(ack))
	}
	if ref := TitleBookQuestProgressRefused(1, 6532); len(ref) != 7 || ref[0] != 0 {
		t.Fatalf("unexpected progress refused len=%d", len(ref))
	}

	skinRaw := make([]byte, 8)
	binary.LittleEndian.PutUint32(skinRaw[0:4], 26648)
	skinID, err := DecodeTitleBookSkin(skinRaw)
	if err != nil || skinID != 26648 {
		t.Fatalf("DecodeTitleBookSkin: id=%d err=%v", skinID, err)
	}
	if !bytes.Equal(TitleBookSkinSuccess(26648), []byte{1, 0x18, 0x68, 0, 0}) {
		t.Fatalf("unexpected skin success bytes: %x", TitleBookSkinSuccess(26648))
	}
	if !bytes.Equal(TitleBookSkinRefused(3), []byte{0, 3, 0}) {
		t.Fatalf("unexpected skin refused bytes: %x", TitleBookSkinRefused(3))
	}
}
