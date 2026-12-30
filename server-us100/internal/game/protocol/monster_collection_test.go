package protocol

import (
	"encoding/binary"
	"testing"
)

func TestMonsterCollectionCommandDecoders(t *testing.T) {
	// CMD 2021 (13 bytes)
	raw2021 := make([]byte, 13)
	raw2021[0] = MonsterCollectionModeRefine
	binary.LittleEndian.PutUint32(raw2021[1:5], 42)
	binary.LittleEndian.PutUint32(raw2021[5:9], 103)
	binary.LittleEndian.PutUint32(raw2021[9:13], 5)
	req, err := DecodeMonsterCollectionConversion(raw2021)
	if err != nil {
		t.Fatalf("DecodeMonsterCollectionConversion: %v", err)
	}
	if req.Mode != 1 || req.CollectionNo != 42 || req.PieceNo != 103 || req.Count != 5 {
		t.Fatalf("unexpected conversion req: %+v", req)
	}
	if _, err := DecodeMonsterCollectionConversion(raw2021[:12]); err == nil {
		t.Fatal("expected short CMD 2021 error")
	}

	// CMD 2022 (4 bytes)
	raw2022 := make([]byte, 4)
	binary.LittleEndian.PutUint32(raw2022, 166)
	collNo, err := DecodeMonsterCollectionUpgrade(raw2022)
	if err != nil || collNo != 166 {
		t.Fatalf("DecodeMonsterCollectionUpgrade: collNo=%d err=%v", collNo, err)
	}
	if _, err := DecodeMonsterCollectionUpgrade([]byte{1, 2}); err == nil {
		t.Fatal("expected short CMD 2022 error")
	}

	// CMD 2023 (8 bytes)
	raw2023 := make([]byte, 8)
	binary.LittleEndian.PutUint32(raw2023[0:4], 13)
	binary.LittleEndian.PutUint32(raw2023[4:8], 2)
	gno, ridx, err := DecodeMonsterCollectionGroupReward(raw2023)
	if err != nil || gno != 13 || ridx != 2 {
		t.Fatalf("DecodeMonsterCollectionGroupReward: gno=%d ridx=%d err=%v", gno, ridx, err)
	}
	if _, _, err := DecodeMonsterCollectionGroupReward(raw2023[:4]); err == nil {
		t.Fatal("expected short CMD 2023 error")
	}

	// 16-byte cipher-block zero-padded payloads (US224 live wire format)
	pad2021 := append(append([]byte(nil), raw2021...), 0, 0, 0)
	if req, err := DecodeMonsterCollectionConversion(pad2021); err != nil || req.Count != 5 {
		t.Fatalf("padded CMD 2021 failed: req=%+v err=%v", req, err)
	}
	pad2022 := make([]byte, 16)
	copy(pad2022, raw2022)
	if collNo, err := DecodeMonsterCollectionUpgrade(pad2022); err != nil || collNo != 166 {
		t.Fatalf("padded CMD 2022 failed: collNo=%d err=%v", collNo, err)
	}
	pad2023 := make([]byte, 16)
	copy(pad2023, raw2023)
	if gno, ridx, err := DecodeMonsterCollectionGroupReward(pad2023); err != nil || gno != 13 || ridx != 2 {
		t.Fatalf("padded CMD 2023 failed: gno=%d ridx=%d err=%v", gno, ridx, err)
	}
	badPad := make([]byte, 16)
	copy(badPad, raw2022)
	badPad[15] = 0x7f
	if _, err := DecodeMonsterCollectionUpgrade(badPad); err == nil {
		t.Fatal("expected non-zero tail pad rejection on CMD 2022")
	}

	// CMD 780 (Epic Dictionary Craft: u32 epicID + optional zero pad)
	raw780 := make([]byte, 4)
	binary.LittleEndian.PutUint32(raw780, 450004)
	if er, err := DecodeEpicDictionaryCraft(raw780); err != nil || er.EpicID != 450004 {
		t.Fatalf("DecodeEpicDictionaryCraft exact failed: %+v err=%v", er, err)
	}
	pad780 := make([]byte, 16)
	copy(pad780, raw780)
	if er, err := DecodeEpicDictionaryCraft(pad780); err != nil || er.EpicID != 450004 {
		t.Fatalf("DecodeEpicDictionaryCraft padded failed: %+v err=%v", er, err)
	}
	if _, err := DecodeEpicDictionaryCraft(make([]byte, 16)); err == nil {
		t.Fatal("expected zero epicID rejection on CMD 780")
	}
	badPad780 := append(append([]byte(nil), raw780...), 1)
	if _, err := DecodeEpicDictionaryCraft(badPad780); err == nil {
		t.Fatal("expected non-zero pad rejection on CMD 780")
	}
	if ack := EpicDictionaryCraftAck(true); len(ack) != 1 || ack[0] != 1 {
		t.Fatalf("EpicDictionaryCraftAck(true) = %x", ack)
	}
	if ack := EpicDictionaryCraftAck(false); len(ack) != 1 || ack[0] != 0 {
		t.Fatalf("EpicDictionaryCraftAck(false) = %x", ack)
	}
}

func TestMonsterCollectionNotiEncoders(t *testing.T) {
	// NOTI 2207
	info := MonsterCollectionInfo([]MonsterCollectionStateEntry{
		{CollectionNo: 1, Grade: 2, Pieces: []MonsterCollectionPieceCount{{PieceNo: 1, Count: 5}, {PieceNo: 2, Count: 10}}},
		{CollectionNo: 13, Grade: 0, Pieces: nil},
	})
	if len(info) != 4+(12+16)+12 {
		t.Fatalf("NOTI 2207 len=%d want 44", len(info))
	}
	if binary.LittleEndian.Uint32(info[0:4]) != 2 ||
		binary.LittleEndian.Uint32(info[4:8]) != 1 ||
		binary.LittleEndian.Uint32(info[8:12]) != 2 ||
		binary.LittleEndian.Uint32(info[12:16]) != 2 ||
		binary.LittleEndian.Uint32(info[16:20]) != 1 ||
		binary.LittleEndian.Uint32(info[20:24]) != 5 ||
		binary.LittleEndian.Uint32(info[24:28]) != 2 ||
		binary.LittleEndian.Uint32(info[28:32]) != 10 {
		t.Fatalf("unexpected NOTI 2207 bytes: %x", info)
	}

	// NOTI 2208
	upd := MonsterCollectionUpdate(MonsterCollectionStateEntry{
		CollectionNo: 7, Grade: 3, Pieces: []MonsterCollectionPieceCount{{PieceNo: 34, Count: 8}},
	})
	if len(upd) != 20 {
		t.Fatalf("NOTI 2208 len=%d want 20", len(upd))
	}
	if binary.LittleEndian.Uint32(upd[0:4]) != 7 || binary.LittleEndian.Uint32(upd[4:8]) != 3 ||
		binary.LittleEndian.Uint32(upd[8:12]) != 1 || binary.LittleEndian.Uint32(upd[12:16]) != 34 ||
		binary.LittleEndian.Uint32(upd[16:20]) != 8 {
		t.Fatalf("unexpected NOTI 2208 bytes: %x", upd)
	}

	// NOTI 2209
	grInfo := MonsterCollectionGroupRewardInfo([]MonsterCollectionGroupRewardEntry{
		{GroupNo: 1, Claimed: []uint16{1, 3}},
		{GroupNo: 13, Claimed: []uint16{1}},
	})
	if len(grInfo) != 4+(6+4)+(6+2) {
		t.Fatalf("NOTI 2209 len=%d want 22", len(grInfo))
	}
	if binary.LittleEndian.Uint32(grInfo[0:4]) != 2 ||
		binary.LittleEndian.Uint32(grInfo[4:8]) != 1 ||
		binary.LittleEndian.Uint16(grInfo[8:10]) != 2 ||
		binary.LittleEndian.Uint16(grInfo[10:12]) != 1 ||
		binary.LittleEndian.Uint16(grInfo[12:14]) != 3 ||
		binary.LittleEndian.Uint32(grInfo[14:18]) != 13 ||
		binary.LittleEndian.Uint16(grInfo[18:20]) != 1 ||
		binary.LittleEndian.Uint16(grInfo[20:22]) != 1 {
		t.Fatalf("unexpected NOTI 2209 bytes: %x", grInfo)
	}

	// NOTI 2210
	grUpd := MonsterCollectionGroupRewardUpdate(13, []uint16{1, 2})
	if len(grUpd) != 10 {
		t.Fatalf("NOTI 2210 len=%d want 10", len(grUpd))
	}

	// NOTI 2211: 4 + 2*15 + 4 = 38 bytes
	pUpd := MonsterCollectionPieceUpdate([]MonsterCollectionPieceDelta{
		{CollectionNo: 1, PieceNo: 2, Delta: 3, Reason: MonsterPieceReasonRefine},
		{CollectionNo: 4, PieceNo: 16, Delta: 1, Reason: MonsterPieceReasonAcquire},
	}, 9)
	if len(pUpd) != 38 {
		t.Fatalf("NOTI 2211 len=%d want 38", len(pUpd))
	}
	if binary.LittleEndian.Uint32(pUpd[0:4]) != 2 ||
		binary.LittleEndian.Uint32(pUpd[4:8]) != 1 ||
		binary.LittleEndian.Uint32(pUpd[8:12]) != 2 ||
		binary.LittleEndian.Uint32(pUpd[12:16]) != 3 ||
		pUpd[16] != MonsterPieceReasonRefine ||
		binary.LittleEndian.Uint16(pUpd[17:19]) != 0 ||
		binary.LittleEndian.Uint32(pUpd[19:23]) != 4 ||
		binary.LittleEndian.Uint32(pUpd[23:27]) != 16 ||
		binary.LittleEndian.Uint32(pUpd[27:31]) != 1 {
		t.Fatalf("unexpected NOTI 2211 body: %x", pUpd)
	}
	if pUpd[31] != MonsterPieceReasonAcquire || binary.LittleEndian.Uint32(pUpd[34:38]) != 9 {
		t.Fatalf("unexpected NOTI 2211 tail: reason=%d bonus=%d bytes=%x", pUpd[31], binary.LittleEndian.Uint32(pUpd[34:38]), pUpd)
	}

	// NOTI 2212
	pFail := MonsterCollectionPieceFailed(55, 1)
	if len(pFail) != 8 || binary.LittleEndian.Uint32(pFail[0:4]) != 55 || binary.LittleEndian.Uint32(pFail[4:8]) != 1 {
		t.Fatalf("unexpected NOTI 2212 bytes: %x", pFail)
	}

	// ACKs
	if got := MonsterCollectionConversionAck(false, 1); len(got) != 1 || got[0] != 0 {
		t.Fatalf("fail ack = %x", got)
	}
	if got := MonsterCollectionConversionAck(true, MonsterConvResultMulti); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("ok conv ack = %x", got)
	}
	if got := MonsterCollectionSimpleAck(true); len(got) != 1 || got[0] != 1 {
		t.Fatalf("simple ok ack = %x", got)
	}
	if got := MonsterCollectionSimpleAck(false); len(got) != 1 || got[0] != 0 {
		t.Fatalf("simple fail ack = %x", got)
	}
}
