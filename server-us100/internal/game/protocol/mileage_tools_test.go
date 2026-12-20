package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestMileageToolsWireCodecs(t *testing.T) {
	// CMD 1647 Aura Avatar Emblem Move
	req1647 := make([]byte, 24)
	binary.LittleEndian.PutUint32(req1647[0:], 70)
	binary.LittleEndian.PutUint32(req1647[4:], 590704704)
	binary.LittleEndian.PutUint32(req1647[8:], 2)
	binary.LittleEndian.PutUint32(req1647[12:], 501550001)
	binary.LittleEndian.PutUint32(req1647[16:], 5)
	binary.LittleEndian.PutUint32(req1647[20:], 501550002)
	got1647, err := DecodeAuraAvatarEmblemMove(req1647)
	if err != nil {
		t.Fatalf("DecodeAuraAvatarEmblemMove failed: %v", err)
	}
	if got1647.TicketSlot != 70 || got1647.TicketTemplate != 590704704 || got1647.SrcAvatarSlot != 2 || got1647.DstAvatarSlot != 5 {
		t.Fatalf("unexpected 1647 decode: %+v", got1647)
	}
	if _, err := DecodeAuraAvatarEmblemMove(req1647[:16]); err == nil {
		t.Fatal("expected error for short 1647 payload")
	}
	if ack := AuraAvatarEmblemMoveSuccess(); !bytes.Equal(ack, []byte{1}) {
		t.Fatalf("AuraAvatarEmblemMoveSuccess = %x, want 01", ack)
	}

	// CMD 1538 Equipment Texture Change
	req1538 := make([]byte, 24)
	binary.LittleEndian.PutUint16(req1538[0:], 12)
	req1538[2] = 0
	req1538[3] = 4
	binary.LittleEndian.PutUint32(req1538[4:], 71)
	got1538, err := DecodeEquipmentTextureChange(req1538)
	if err != nil {
		t.Fatalf("DecodeEquipmentTextureChange failed: %v", err)
	}
	if got1538.TargetSlot != 12 || got1538.TargetSpace != 0 || got1538.TargetTexture != 4 || got1538.TicketSlot != 71 {
		t.Fatalf("unexpected 1538 decode: %+v", got1538)
	}
	req1538Bad := append([]byte(nil), req1538...)
	req1538Bad[3] = 5
	if _, err := DecodeEquipmentTextureChange(req1538Bad); err == nil {
		t.Fatal("expected error for texture >= 5")
	}
	if ack := EquipmentTextureChangeSuccess(); !bytes.Equal(ack, []byte{1}) {
		t.Fatalf("EquipmentTextureChangeSuccess = %x, want 01", ack)
	}

	// CMD 451 Avatar Option Change ([0..1] ticketSlot, [2..5] ticketTpl, [6..7] avatarSlot, [8..11] avatarTpl, [12] option)
	req451 := make([]byte, 16)
	binary.LittleEndian.PutUint16(req451[0:], 72)
	binary.LittleEndian.PutUint32(req451[2:], 10307650)
	binary.LittleEndian.PutUint16(req451[6:], 3)
	binary.LittleEndian.PutUint32(req451[8:], 501550001)
	req451[12] = 7
	got451, err := DecodeAvatarOptionChange(req451)
	if err != nil {
		t.Fatalf("DecodeAvatarOptionChange failed: %v", err)
	}
	if got451.AvatarSlot != 3 || got451.AvatarTemplate != 501550001 || got451.TicketSlot != 72 || got451.TicketTemplate != 10307650 || got451.SelectedOption != 7 {
		t.Fatalf("unexpected 451 decode: %+v", got451)
	}
	// Live US100 capture (50006498280030006ba6000004000000): cube 2660452 at bag slot 80 -> avatar 42603 at avatar slot 48 -> option 4.
	live451 := []byte{0x50, 0x00, 0x64, 0x98, 0x28, 0x00, 0x30, 0x00, 0x6b, 0xa6, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00}
	gotLive, err := DecodeAvatarOptionChange(live451)
	if err != nil {
		t.Fatalf("DecodeAvatarOptionChange(live) failed: %v", err)
	}
	if gotLive.TicketSlot != 80 || gotLive.TicketTemplate != 2660452 || gotLive.AvatarSlot != 48 || gotLive.AvatarTemplate != 42603 || gotLive.SelectedOption != 4 {
		t.Fatalf("unexpected live 451 decode: %+v", gotLive)
	}
	if ack := AvatarOptionChangeSuccess(3, 7); !bytes.Equal(ack, []byte{1, 3, 0, 7}) {
		t.Fatalf("AvatarOptionChangeSuccess = %x, want 01030007", ack)
	}

	// CMD 100 Rename Creature + NOTI 101
	var req100 []byte
	req100 = binary.LittleEndian.AppendUint16(req100, 14)
	req100 = append(req100, 7)
	req100 = binary.LittleEndian.AppendUint32(req100, 6)
	req100 = append(req100, []byte("Fluffy")...)
	got100, err := DecodeRenameCreature(req100)
	if err != nil {
		t.Fatalf("DecodeRenameCreature failed: %v", err)
	}
	if got100.CardSlot != 14 || got100.Space != 7 || got100.Name != "Fluffy" {
		t.Fatalf("unexpected 100 decode: %+v", got100)
	}
	if ack := RenameCreatureSuccess(14, 7); !bytes.Equal(ack, []byte{1, 14, 0, 7}) {
		t.Fatalf("RenameCreatureSuccess = %x, want 010e0007", ack)
	}
	noti101 := RenameCreatureNoti(0x1234, "Fluffy")
	if binary.LittleEndian.Uint16(noti101[0:]) != 0x1234 || binary.LittleEndian.Uint32(noti101[2:]) != 6 || string(noti101[6:]) != "Fluffy" {
		t.Fatalf("unexpected NOTI 101 payload: %x", noti101)
	}

	// CMD 219 + CMD 218 + NOTI 192
	mType, err := DecodeServerMessageCheck([]byte{2})
	if err != nil || mType != 2 {
		t.Fatalf("DecodeServerMessageCheck = (%d, %v)", mType, err)
	}
	if !bytes.Equal(ServerMessageCheckSuccess(2), []byte{1, 2}) {
		t.Fatal("unexpected ServerMessageCheckSuccess")
	}
	if !bytes.Equal(ServerMessageCheckFailure(4, 2), []byte{0, 4, 0, 2}) {
		t.Fatal("unexpected ServerMessageCheckFailure")
	}
	var req218 []byte
	req218 = append(req218, 2)
	req218 = binary.LittleEndian.AppendUint32(req218, 5)
	req218 = append(req218, []byte("hello")...)
	req218 = binary.LittleEndian.AppendUint32(req218, 4)
	req218 = append(req218, []byte("Hero")...)
	got218, err := DecodeServerMessageSend(req218)
	if err != nil || got218.Type != 2 || got218.Message != "hello" || got218.CharName != "Hero" {
		t.Fatalf("DecodeServerMessageSend = (%+v, %v)", got218, err)
	}
	if !bytes.Equal(ServerMessageSendSuccess(), []byte{1, 0}) {
		t.Fatal("unexpected ServerMessageSendSuccess")
	}
	noti192 := ServerMessageInfoNoti(2, "hello", "Hero")
	if len(noti192) != 20 || noti192[0] != 1 || noti192[1] != 1 || noti192[2] != 2 {
		t.Fatalf("unexpected NOTI 192: %x", noti192)
	}
}
