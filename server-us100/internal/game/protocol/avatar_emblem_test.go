package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestAvatarEmblemSocketsTrailerAndSpaces(t *testing.T) {
	if EmblemColorRed != 0x0001 || EmblemColorYellow != 0x0002 || EmblemColorGreen != 0x0004 ||
		EmblemColorBlue != 0x0008 || EmblemColorPlatinum != 0x0010 || EmblemColorMulti != 0xffef {
		t.Fatalf("unexpected emblem color bitmasks: R=0x%x Y=0x%x G=0x%x B=0x%x P=0x%x M=0x%x",
			EmblemColorRed, EmblemColorYellow, EmblemColorGreen, EmblemColorBlue, EmblemColorPlatinum, EmblemColorMulti)
	}

	var empty AvatarEmblemSockets
	if empty.HasAny() {
		t.Fatal("empty sockets should not report HasAny")
	}
	if got := empty.EncodeTrailer(); !bytes.Equal(got, []byte{0, 0, 0, 0}) {
		t.Fatalf("empty trailer = %x, want 00000000", got)
	}

	sockets := AvatarEmblemSockets{
		{Color: EmblemColorMulti, Emblem: 2500001},
		{Color: EmblemColorMulti, Emblem: 2500002},
	}
	if !sockets.HasAny() {
		t.Fatal("non-empty sockets should report HasAny")
	}
	tr := sockets.EncodeTrailer()
	if len(tr) != 4+AvatarEmblemTrailerSize {
		t.Fatalf("trailer len = %d, want %d", len(tr), 4+AvatarEmblemTrailerSize)
	}
	if got := binary.LittleEndian.Uint32(tr[0:4]); got != AvatarEmblemTrailerSize {
		t.Fatalf("trailer len prefix = %d, want %d", got, AvatarEmblemTrailerSize)
	}
	if got := binary.LittleEndian.Uint16(tr[4:6]); got != EmblemColorMulti {
		t.Fatalf("slot 0 color = 0x%x, want 0x%x", got, EmblemColorMulti)
	}
	if got := binary.LittleEndian.Uint32(tr[6:10]); got != 2500001 {
		t.Fatalf("slot 0 emblem = %d, want 2500001", got)
	}
	if got := binary.LittleEndian.Uint16(tr[10:12]); got != EmblemColorMulti {
		t.Fatalf("slot 1 color = 0x%x, want 0x%x", got, EmblemColorMulti)
	}
	if got := binary.LittleEndian.Uint32(tr[12:16]); got != 2500002 {
		t.Fatalf("slot 1 emblem = %d, want 2500002", got)
	}

	// Space 1 restore: 1B space + 2B cap + 2B count + (0xb1 + 34 + 4) = 5 + 215 = 220 bytes
	row := OrdinaryItem(0, 42215, 0)
	avPayload, err := US224AvatarRestoreWithEmblems(280, [][CurrentItemRecordSize]byte{row}, map[uint16]AvatarEmblemSockets{0: sockets})
	if err != nil {
		t.Fatalf("US224AvatarRestoreWithEmblems: %v", err)
	}
	if len(avPayload) != 5+0xb1+4+AvatarEmblemTrailerSize+4 {
		t.Fatalf("space 1 restore len = %d, want %d", len(avPayload), 5+0xb1+4+AvatarEmblemTrailerSize+4)
	}
	if !bytes.Equal(avPayload[5+0xb1:5+0xb1+4+AvatarEmblemTrailerSize], tr) {
		t.Fatal("space 1 emblem trailer bytes mismatch")
	}

	// Space 3 worn update: 1B space + 2B count + (0xb1 + 34 + 4) for slot 8 (skin avatar)
	wornRow := OrdinaryItem(8, 42215, 0)
	wornPayload, err := US224WornUpdateWithEmblems([][CurrentItemRecordSize]byte{wornRow}, map[uint16]AvatarEmblemSockets{8: sockets})
	if err != nil {
		t.Fatalf("US224WornUpdateWithEmblems: %v", err)
	}
	if len(wornPayload) != 3+0xb1+4+AvatarEmblemTrailerSize+4 {
		t.Fatalf("space 3 worn len = %d, want %d", len(wornPayload), 3+0xb1+4+AvatarEmblemTrailerSize+4)
	}
	if !bytes.Equal(wornPayload[3+0xb1:3+0xb1+4+AvatarEmblemTrailerSize], tr) {
		t.Fatal("space 3 emblem trailer bytes mismatch")
	}

	// ActorWornUS224 includes the exact 30-byte emblem trailer for worn avatar slots 0..11
	baseActor, err := appendActorWornUS224(nil, []ActorWornUS224{{Slot: 8, Template: 42215, Avatar: true}})
	if err != nil {
		t.Fatalf("appendActorWornUS224 empty: %v", err)
	}
	emblemActor, err := appendActorWornUS224(nil, []ActorWornUS224{{Slot: 8, Template: 42215, Avatar: true, EmblemSockets: sockets}})
	if err != nil {
		t.Fatalf("appendActorWornUS224 sockets: %v", err)
	}
	if len(emblemActor)-len(baseActor) != AvatarEmblemTrailerSize {
		t.Fatalf("ActorWornUS224 delta = %d, want %d", len(emblemActor)-len(baseActor), AvatarEmblemTrailerSize)
	}
	if !bytes.Contains(emblemActor, tr) {
		t.Fatal("ActorWornUS224 missing emblem trailer")
	}
}

func TestAddAvatarSocketCodec(t *testing.T) {
	raw := make([]byte, 8)
	binary.LittleEndian.PutUint16(raw[0:2], 5)
	binary.LittleEndian.PutUint32(raw[2:6], 42215)
	binary.LittleEndian.PutUint16(raw[6:8], 72)

	req, err := DecodeAddAvatarSocket(raw)
	if err != nil {
		t.Fatalf("DecodeAddAvatarSocket(8B): %v", err)
	}
	if req.AvatarSlot != 5 || req.AvatarTemplate != 42215 || req.GeneratorSlot != 72 {
		t.Fatalf("unexpected decoded request: %+v", req)
	}

	padded := append(append([]byte(nil), raw...), make([]byte, 8)...)
	req2, err := DecodeAddAvatarSocket(padded)
	if err != nil || req2 != req {
		t.Fatalf("DecodeAddAvatarSocket(16B): req=%+v err=%v", req2, err)
	}

	ack := AddAvatarSocketSuccess(5, 72)
	if !bytes.Equal(ack, []byte{1, 5, 0, 72, 0}) {
		t.Fatalf("AddAvatarSocketSuccess = %x, want 0105004800", ack)
	}
	ref := AddAvatarSocketRefused(0x16)
	if !bytes.Equal(ref, []byte{0, 0x16, 0}) {
		t.Fatalf("AddAvatarSocketRefused = %x, want 001600", ref)
	}
}

func TestUseEmblemCodec(t *testing.T) {
	// 1B space + 2B slot + 4B tpl + 1B count(2) + 2*(2B embSlot + 4B embTpl + 1B sockIdx) = 22B, padded to 24B
	raw := make([]byte, 24)
	raw[0] = 1
	binary.LittleEndian.PutUint16(raw[1:3], 0)
	binary.LittleEndian.PutUint32(raw[3:7], 42215)
	raw[7] = 2
	binary.LittleEndian.PutUint16(raw[8:10], 289)
	binary.LittleEndian.PutUint32(raw[10:14], 2500001)
	raw[14] = 0
	binary.LittleEndian.PutUint16(raw[15:17], 290)
	binary.LittleEndian.PutUint32(raw[17:21], 2500002)
	raw[21] = 1

	req, err := DecodeUseEmblem(raw)
	if err != nil {
		t.Fatalf("DecodeUseEmblem: %v", err)
	}
	if req.AvatarSpace != 1 || req.AvatarSlot != 0 || req.AvatarTemplate != 42215 || len(req.Entries) != 2 {
		t.Fatalf("unexpected UseEmblemRequest: %+v", req)
	}
	if req.Entries[0] != (UseEmblemEntry{EmblemSlot: 289, EmblemTemplate: 2500001, SocketIndex: 0}) ||
		req.Entries[1] != (UseEmblemEntry{EmblemSlot: 290, EmblemTemplate: 2500002, SocketIndex: 1}) {
		t.Fatalf("unexpected entries: %+v", req.Entries)
	}

	ack := UseEmblemSuccess([]UseEmblemAckEntry{
		{EmblemSlot: 289, RemainingAmount: 4},
		{EmblemSlot: 290, RemainingAmount: 0},
	})
	if len(ack) != 2+12 || ack[0] != 1 || ack[1] != 2 ||
		binary.LittleEndian.Uint16(ack[2:4]) != 289 || binary.LittleEndian.Uint32(ack[4:8]) != 4 ||
		binary.LittleEndian.Uint16(ack[8:10]) != 290 || binary.LittleEndian.Uint32(ack[10:14]) != 0 {
		t.Fatalf("unexpected UseEmblemSuccess: %x", ack)
	}
}
