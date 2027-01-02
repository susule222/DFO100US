package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestBuffEnhancementProtocolRoundTripsAndLayouts(t *testing.T) {
	// Live captured CMD 1421 frames from events.jsonl L366 & L368:
	//   L366: 2201 24 2e ffff 0000 -> skill 290 (0x0122), switchSlot=0x24, space=0x2e, invSlot=0xffff
	//   L368: 2201 11 03 1100 0000 -> skill 290 (0x0122), switchSlot=0x11, space=3, invSlot=0x11
	rawSkill, _ := hex.DecodeString("2201242effff0000")
	reqSkill, err := DecodeBuffEnhancementRegister(rawSkill)
	if err != nil {
		t.Fatalf("DecodeBuffEnhancementRegister(skill): %v", err)
	}
	if reqSkill.SkillID != 290 || reqSkill.SwitchSlot != BuffSwitchSlotNone || reqSkill.InvSpace != BuffSwitchSpaceNone || reqSkill.InvSlot != BuffSwitchInvSlotNone {
		t.Fatalf("unexpected skill req: %+v", reqSkill)
	}

	rawItem, _ := hex.DecodeString("2201110311000000")
	reqItem, err := DecodeBuffEnhancementRegister(rawItem)
	if err != nil {
		t.Fatalf("DecodeBuffEnhancementRegister(item): %v", err)
	}
	if reqItem.SkillID != 290 || reqItem.SwitchSlot != 0x11 || reqItem.InvSpace != 3 || reqItem.InvSlot != 0x11 {
		t.Fatalf("unexpected item req: %+v", reqItem)
	}

	if _, err := DecodeBuffEnhancementRegister([]byte{1, 2, 3, 4, 5}); err == nil {
		t.Fatal("expected error for truncated CMD 1421")
	}

	if got := BuffEnhancementRegisterSuccess(); !bytes.Equal(got, []byte{1}) {
		t.Fatalf("ACK 1421 success = %x, want 01", got)
	}
	if got := BuffEnhancementRegisterRefused(0x106); !bytes.Equal(got, []byte{0, 0x06, 0x01}) {
		t.Fatalf("ACK 1421 refused = %x, want 000601", got)
	}

	target, err := DecodeBuffEnhancementInspect([]byte{0x34, 0x12, 0x00, 0x00})
	if err != nil || target != 0x1234 {
		t.Fatalf("DecodeBuffEnhancementInspect = %#x err=%v", target, err)
	}
	if _, err := DecodeBuffEnhancementInspect([]byte{0x34}); err == nil {
		t.Fatal("expected error for truncated CMD 1492")
	}

	// NOTI 1360: u8 count + count * (u8 action, u8 switchSlot, u8 invSpace, u16 invSlot)
	deltas := []BuffEnhancementSlotDelta{
		{Action: 1, SwitchSlot: 0x11, InvSpace: 3, InvSlot: 0x11},
		{Action: 0, SwitchSlot: 0x12, InvSpace: BuffSwitchSpaceNone, InvSlot: BuffSwitchInvSlotNone},
	}
	noti1360 := BuffEnhancementUpdateNoti(deltas)
	if len(noti1360) != 1+2*5 || noti1360[0] != 2 {
		t.Fatalf("NOTI 1360 len=%d count=%d, want 11/2", len(noti1360), noti1360[0])
	}
	if !bytes.Equal(noti1360[1:6], []byte{1, 0x11, 3, 0x11, 0x00}) {
		t.Fatalf("NOTI 1360 entry 0 = %x", noti1360[1:6])
	}
	if !bytes.Equal(noti1360[6:11], []byte{0, 0x12, 0x2e, 0xff, 0xff}) {
		t.Fatalf("NOTI 1360 entry 1 = %x", noti1360[6:11])
	}

	// NOTI 1361: u16 skillID + NOTI 1360
	noti1361 := BuffEnhancementRestoreNoti(290, deltas)
	if len(noti1361) != 2+len(noti1360) || binary.LittleEndian.Uint16(noti1361[0:2]) != 290 || !bytes.Equal(noti1361[2:], noti1360) {
		t.Fatalf("NOTI 1361 mismatch: %x", noti1361)
	}
	if empty1361 := BuffEnhancementRestoreNoti(0, nil); !bytes.Equal(empty1361, []byte{0, 0, 0}) {
		t.Fatalf("empty NOTI 1361 = %x, want 000000", empty1361)
	}

	// Switching block: equip item (0xb1 bytes, no trailer) + avatar with emblem (0xb1 + 34 + 4 bytes)
	eqRec := OrdinaryItem(17, 100290001, 1)
	avRec := OrdinaryItem(5, 100500001, 1)
	var em AvatarEmblemSockets
	em[0] = AvatarEmblemSocket{Color: EmblemColorPlatinum, Emblem: 10300001}
	items := []BuffEnhancementWireItem{
		{SwitchSlot: 0x11, InvSpace: 3, InvSlot: 17, Record: eqRec, IsAvatar: false},
		{SwitchSlot: 0x05, InvSpace: 1, InvSlot: 5, Record: avRec, IsAvatar: true, EmblemSockets: em},
	}
	blk := BuffEnhancementSwitchingBlock(290, items)
	wantBlkLen := 3 + (4 + 0xb1) + (4 + 0xb1 + (4 + AvatarEmblemTrailerSize) + 4)
	if len(blk) != wantBlkLen {
		t.Fatalf("switching block len=%d, want %d", len(blk), wantBlkLen)
	}
	if binary.LittleEndian.Uint16(blk[0:2]) != 290 || blk[2] != 2 {
		t.Fatalf("switching block header = %x", blk[:3])
	}

	// ACK 1492: u8 1 + u16 targetActorID + switching block
	ack1492 := BuffEnhancementInspectSuccess(77, 290, items)
	if len(ack1492) != 3+len(blk) || ack1492[0] != 1 || binary.LittleEndian.Uint16(ack1492[1:3]) != 77 || !bytes.Equal(ack1492[3:], blk) {
		t.Fatalf("ACK 1492 mismatch len=%d", len(ack1492))
	}

	// UserInfoAdditionWithSwitchingUS224 embeds the switching block verbatim and grows by len(blk)-3.
	base, err := UserInfoAdditionWithWornAndRunesUS224(77, EntryAdditionBlock{Level: 100}, EntryStatBlobUS100None(), [2][]EntrySkill{}, nil, nil)
	if err != nil {
		t.Fatalf("base UserInfoAddition: %v", err)
	}
	withSw, err := UserInfoAdditionWithSwitchingUS224(77, EntryAdditionBlock{Level: 100}, EntryStatBlobUS100None(), [2][]EntrySkill{}, nil, nil, blk)
	if err != nil {
		t.Fatalf("UserInfoAdditionWithSwitchingUS224: %v", err)
	}
	if len(withSw)-len(base) != len(blk)-3 {
		t.Fatalf("NOTI 2 switching delta=%d, want %d", len(withSw)-len(base), len(blk)-3)
	}
	if !bytes.Contains(withSw, blk) {
		t.Fatal("NOTI 2 payload missing switching block bytes")
	}
}
