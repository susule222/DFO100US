package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestDecodeNPCFavorBookmarkLiveAndVariants(t *testing.T) {
	live, err := hex.DecodeString("0103000000000000")
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeNPCFavorBookmark(live)
	if err != nil {
		t.Fatalf("DecodeNPCFavorBookmark(live): %v", err)
	}
	if !req.Add || req.NPCID != 3 {
		t.Fatalf("got %+v, want Add=true NPCID=3", req)
	}

	unpadded := []byte{0, 0x05, 0, 0, 0}
	req, err = DecodeNPCFavorBookmark(unpadded)
	if err != nil || req.Add || req.NPCID != 5 {
		t.Fatalf("unpadded decode failed: req=%+v err=%v", req, err)
	}

	badPad := []byte{1, 3, 0, 0, 0, 0, 1, 0}
	if _, err := DecodeNPCFavorBookmark(badPad); err == nil {
		t.Fatalf("expected error for non-zero padding")
	}
}

func TestDecodeNPCFavorActionModes(t *testing.T) {
	gift := make([]byte, 8)
	gift[0] = NPCFavorActionBag
	binary.LittleEndian.PutUint32(gift[1:5], 3)
	gift[5] = NPCFavorInvSpaceBag
	binary.LittleEndian.PutUint16(gift[6:8], 18)

	req, err := DecodeNPCFavorAction(gift)
	if err != nil {
		t.Fatalf("DecodeNPCFavorAction(bag): %v", err)
	}
	if req.Mode != NPCFavorActionBag || req.NPCID != 3 || req.InvSpace != 0 || req.Slot != 18 {
		t.Fatalf("unexpected bag request: %+v", req)
	}

	color16 := make([]byte, 16)
	color16[0] = NPCFavorActionColor
	binary.LittleEndian.PutUint32(color16[1:5], 3)
	color16[5] = 2
	color16[6], color16[7] = 0, 4
	color16[8], color16[9] = 3, 7
	req, err = DecodeNPCFavorAction(color16)
	if err != nil {
		t.Fatalf("DecodeNPCFavorAction(color): %v", err)
	}
	if req.Mode != NPCFavorActionColor || req.NPCID != 3 || len(req.Colors) != 2 || req.Colors[1] != (NPCFavorColorPart{Part: 3, Color: 7}) {
		t.Fatalf("unexpected color request: %+v", req)
	}

	badColor := append([]byte(nil), color16...)
	badColor[8] = 4 // part >= 4 invalid
	if _, err := DecodeNPCFavorAction(badColor); err == nil {
		t.Fatalf("expected error for invalid color part >= 4")
	}
}

func TestEncodeNPCFavorPackets(t *testing.T) {
	listBody, err := NPCFavorListNoti([]NPCFavorEntry{
		{
			NPCID:          3,
			FavorPoints:    1000,
			DailyGiftCount: 2,
			Colors:         []NPCFavorColorPart{{Part: 1, Color: 3}},
		},
	})
	if err != nil {
		t.Fatalf("NPCFavorListNoti: %v", err)
	}
	wantList := []byte{
		1,
		3, 0, 0, 0,
		0xe8, 0x03, 0, 0,
		2,
		1,
		1, 3,
	}
	if !bytes.Equal(listBody, wantList) {
		t.Fatalf("NPCFavorListNoti mismatch: got %x want %x", listBody, wantList)
	}

	bmBody := NPCFavorBookmarksNoti([]uint32{3, 126})
	wantBM := []byte{2, 0, 0, 0, 3, 0, 0, 0, 126, 0, 0, 0}
	if !bytes.Equal(bmBody, wantBM) {
		t.Fatalf("NPCFavorBookmarksNoti mismatch: got %x want %x", bmBody, wantBM)
	}

	giftAck := NPCFavorGiftAck(NPCFavorActionBag, 3, 1000, 2000, 2)
	wantGiftAck := []byte{
		1, NPCFavorActionBag,
		3, 0, 0, 0,
		0xe8, 0x03,
		0xd0, 0x07, 0, 0,
		2,
	}
	if !bytes.Equal(giftAck, wantGiftAck) {
		t.Fatalf("NPCFavorGiftAck mismatch: got %x want %x", giftAck, wantGiftAck)
	}

	colorAck, err := NPCFavorColorAck(3, []NPCFavorColorPart{{Part: 0, Color: 2}, {Part: 2, Color: 5}})
	if err != nil {
		t.Fatalf("NPCFavorColorAck: %v", err)
	}
	wantColorAck := []byte{1, 1, 3, 0, 0, 0, 2, 0, 2, 2, 5}
	if !bytes.Equal(colorAck, wantColorAck) {
		t.Fatalf("NPCFavorColorAck mismatch: got %x want %x", colorAck, wantColorAck)
	}
}
