package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestBlitzNativeSelectionAndStatusWordStaySeparateFromArad(t *testing.T) {
	body := binary.LittleEndian.AppendUint32(nil, EventIDNewCharacterPass)
	body = binary.LittleEndian.AppendUint32(body, 1)
	body = binary.LittleEndian.AppendUint32(body, 0)
	for _, p := range [][]byte{body, append(bytes.Clone(body), 0, 0, 0, 0)} {
		if selector, err := DecodeBlitzCharacterSelection(681, p); err != nil || selector != 0 {
			t.Fatalf("zero is a valid roster selector: %d %v", selector, err)
		}
		if _, err := DecodeAradRoyalSelection(681, p); err == nil {
			t.Fatal("802 selection crossed to the 516 route")
		}
	}
	bad := bytes.Clone(body)
	binary.LittleEndian.PutUint32(bad[8:], BlitzNoSelector)
	if _, err := DecodeBlitzCharacterSelection(681, bad); err == nil {
		t.Fatal("accepted unselected sentinel as a character")
	}
	if _, err := DecodeBlitzCharacterSelection(681, append(bytes.Clone(body), 0, 0, 0, 1)); err == nil {
		t.Fatal("accepted nonzero padding")
	}
	if _, err := DecodeBlitzCharacterSelection(1832, body); err == nil {
		t.Fatal("accepted the shared adventure/Blitz event envelope")
	}
	raw := bytes.Repeat([]byte{0xa7}, NewCharacterPassStatusBytes)
	s, err := DecodeNewCharacterPassStatus(raw)
	if err != nil {
		t.Fatal(err)
	}
	s.SetSelectedRoleNode(BlitzNoSelector)
	want := bytes.Clone(raw)
	binary.LittleEndian.PutUint32(want[23:27], 0xffffffff)
	got := s.Encode()
	if s.SelectedRoleNode() != BlitzNoSelector || !bytes.Equal(want, got[:]) {
		t.Fatal("selector changed something other than NOTI2104 +0x17..0x1a")
	}
}

func TestBlitzMissionNativeEnvelopeAndRowPhase(t *testing.T) {
	body := binary.LittleEndian.AppendUint32(nil, EventIDNewCharacterPass)
	for _, n := range []uint32{4, 1, 5} {
		body = binary.LittleEndian.AppendUint32(body, n)
	}
	if weekly, id, err := DecodeBlitzMissionEXPClaim(681, body); !weekly || id != 5 || err != nil {
		t.Fatalf("stock weekly claim was not decoded: %t/%d/%v", weekly, id, err)
	}
	for _, tc := range []struct{ idx, val int }{{0, 1}, {4, 5}, {8, 2}, {12, 0}, {13, 1}} {
		p := bytes.Clone(body)
		p[tc.idx] = byte(tc.val)
		if _, _, err := DecodeBlitzMissionEXPClaim(681, p); err == nil {
			t.Fatalf("accepted malformed claim %x", p)
		}
	}
	if _, _, err := DecodeBlitzMissionEXPClaim(1832, body); err == nil {
		t.Fatal("accepted the Adventure-shared command")
	}
	if _, _, err := DecodeBlitzMissionEXPClaim(681, append(bytes.Clone(body), 0)); err == nil {
		t.Fatal("accepted an overlong packed command")
	}
	x := bytes.Repeat([]byte{0xb7}, NewCharacterPassStatusBytes)
	x[29], x[93] = 5, 5
	binary.LittleEndian.PutUint32(x[189:193], 5)
	s, err := DecodeNewCharacterPassStatus(x)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetExistingMissionProgress(BlitzDailyMission, 5, 2, 2, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExistingMissionProgress(BlitzWeeklyMission, 5, 12, 12, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExistingMissionProgress(BlitzSeasonMission, 5, 258, 258, true); err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(x)
	for _, p := range []struct {
		off          int
		count, state uint32
	}{{29, 2, 1}, {93, 12, 2}, {189, 258, 1}} {
		binary.LittleEndian.PutUint32(want[p.off+4:], p.count)
		binary.LittleEndian.PutUint32(want[p.off+8:], p.state)
	}
	got := s.Encode()
	if !bytes.Equal(got[:], want) {
		t.Fatal("wrote the wrong state word or damaged an unrelated byte")
	}
	if s.SetExistingMissionProgress(BlitzDailyMission, 5, 1, 2, true) == nil ||
		s.SetExistingMissionProgress(BlitzSeasonMission, 7, 1, 1, true) == nil ||
		s.SetExistingMissionProgress(BlitzWeeklyMission, 0xb7, 1, 1, true) == nil || s.Encode() != got {
		t.Fatal("invalid status, absent row or ambiguous row changed an already encoded packet")
	}
}

func TestLegacyPassAradStatusCarriesAllNativeBytes(t *testing.T) {
	buf := make([]byte, AradPassStatusBytes)
	for i := range buf {
		buf[i] = byte(i*73 + i/251)
	}
	s, err := DecodeAradPassStatus(buf)
	x := s.Encode()
	if err != nil || !bytes.Equal(buf, x[:]) || s.First[29][6] != buf[236] || s.Second[0][0] != buf[238] ||
		s.Second[29][6] != buf[447] || s.Trailer[0] != buf[448] {
		t.Fatalf("Arad Pass status moved one of the two native 7-byte vectors: %v", err)
	}
	if _, err = DecodeAradPassStatus(append(buf, 0)); err == nil {
		t.Fatal("accepted an extended status")
	}
	a, err := DecodeAradPassAux([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	if err != nil || a.Callbacks != [2]byte{9, 10} || a.Prefix[7] != 8 {
		t.Fatal(a, err)
	}
}

func TestLegacyPassNewCharacterStatusCarriesAllNativeBytes(t *testing.T) {
	buf := make([]byte, NewCharacterPassStatusBytes)
	for i := range buf {
		buf[i] = byte(i*37 + i/251)
	}
	s, err := DecodeNewCharacterPassStatus(buf)
	x := s.Encode()
	if err != nil || !bytes.Equal(buf, x[:]) || s.First[0][0] != buf[29] || s.Second[0][0] != buf[77] ||
		s.Third[0][0] != buf[157] || s.Third[99][15] != buf[1756] || s.FirstFlags[0] != buf[1757] || s.LastFlags[0] != buf[1857] {
		t.Fatalf("New Character Pass status moved one of the native regions: %v", err)
	}
	if _, err = DecodeNewCharacterPassStatus(buf[:len(buf)-1]); err == nil {
		t.Fatal("accepted a truncated status")
	}
}

func TestAradPassNativeProjectionUsesExactClaimSlotsAndMissionWords(t *testing.T) {
	buf := bytes.Repeat([]byte{0xc7}, AradPassStatusBytes)
	buf[27+7*7], buf[238+7*7] = 17, 17
	s, err := DecodeAradPassStatus(buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetLevelProgress(3, 1234); err != nil {
		t.Fatal(err)
	}
	if level, xp := s.LevelProgress(); level != 3 || xp != 1234 {
		t.Fatalf("level and EXP did not round trip: %d/%d", level, xp)
	}
	for _, a := range []LegacyPassRewardSlot{{0, 2}, {1, 1}, {2, 5}, {2, 99}} {
		if err := s.SetRewardClaimed(a, a.Track != 1); err != nil {
			t.Fatal(err)
		}
		if claimed, err := s.RewardClaimed(a); err != nil || claimed != (a.Track != 1) {
			t.Fatalf("invalid claim for %+v: %t %v", a, claimed, err)
		}
	}
	if err := s.SetExistingMissionCount(false, 17, 3); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExistingMissionCount(true, 17, 0x102); err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(buf)
	copy(want[4:9], []byte{3, 0xd2, 4, 0, 0})
	want[451], want[550], want[654], want[748] = 1, 0, 1, 1
	copy(want[77:79], []byte{3, 0})
	copy(want[288:290], []byte{2, 1})
	got := s.Encode()
	if !bytes.Equal(got[:], want) {
		for i := range want {
			if want[i] != got[i] {
				t.Errorf("byte %d: got=%#02x want=%#02x", i, got[i], want[i])
			}
		}
	}
	if s.SetExistingMissionCount(false, 9, 1) == nil || s.SetExistingMissionCount(true, 0xc7, 1) == nil ||
		s.SetRewardClaimed(LegacyPassRewardSlot{3, 1}, true) == nil || s.SetRewardClaimed(LegacyPassRewardSlot{2, 100}, true) == nil ||
		s.SetLevelProgress(0, 0) == nil || s.SetLevelProgress(50, 50001) == nil || s.Encode() != got {
		t.Fatal("accepted a missing/ambiguous row, out-of-range field or changed the prior status on rejection")
	}
}

func TestAradPassWeeklyAndBuyableMileageFieldsAndCommand(t *testing.T) {
	var s AradPassStatus
	s.SetWeeklyEXP(1200, AradPassWeeklyGainableXP)
	s.SetBuyableMileageEXP(48800)
	if gained, capXP := s.WeeklyEXP(); gained != 1200 || capXP != AradPassWeeklyGainableXP {
		t.Fatalf("WeeklyEXP() = (%d, %d), want (1200, %d)", gained, capXP, AradPassWeeklyGainableXP)
	}
	if buy := s.BuyableMileageEXP(); buy != 48800 {
		t.Fatalf("BuyableMileageEXP() = %d, want 48800", buy)
	}
	raw := s.Encode()
	if binary.LittleEndian.Uint32(raw[9:13]) != 1200 ||
		binary.LittleEndian.Uint32(raw[13:17]) != AradPassWeeklyGainableXP ||
		binary.LittleEndian.Uint32(raw[17:21]) != 48800 {
		t.Fatalf("unexpected wire bytes at offsets 9..20: %x", raw[9:21])
	}
	rt, err := DecodeAradPassStatus(raw[:])
	if err != nil {
		t.Fatal(err)
	}
	if g, c := rt.WeeklyEXP(); g != 1200 || c != AradPassWeeklyGainableXP || rt.BuyableMileageEXP() != 48800 {
		t.Fatalf("round-trip mismatch: weekly=(%d,%d) buyable=%d", g, c, rt.BuyableMileageEXP())
	}

	req12 := make([]byte, 12)
	binary.LittleEndian.PutUint32(req12[0:4], EventIDAradPass)
	binary.LittleEndian.PutUint32(req12[4:8], 3)
	binary.LittleEndian.PutUint32(req12[8:12], 14)
	if cnt, err := DecodeAradPassMileageBuy(CmdEventQuery, req12); err != nil || cnt != 14 {
		t.Fatalf("DecodeAradPassMileageBuy(12B) = (%d, %v), want (14, nil)", cnt, err)
	}
	req16 := append(bytes.Clone(req12), 0, 0, 0, 0)
	if cnt, err := DecodeAradPassMileageBuy(CmdEventQuery, req16); err != nil || cnt != 14 {
		t.Fatalf("DecodeAradPassMileageBuy(16B) = (%d, %v), want (14, nil)", cnt, err)
	}

	badZero := bytes.Clone(req12)
	binary.LittleEndian.PutUint32(badZero[8:12], 0)
	badOver := bytes.Clone(req12)
	binary.LittleEndian.PutUint32(badOver[8:12], 501)
	badAct := bytes.Clone(req12)
	binary.LittleEndian.PutUint32(badAct[4:8], 2)
	for _, bad := range [][]byte{badZero, badOver, badAct} {
		if _, err := DecodeAradPassMileageBuy(CmdEventQuery, bad); err == nil {
			t.Fatalf("expected DecodeAradPassMileageBuy error for %x", bad)
		}
	}
	if _, err := DecodeAradPassMileageBuy(CmdEventAction, req12); err == nil {
		t.Fatal("expected DecodeAradPassMileageBuy to reject CMD 680")
	}
}
