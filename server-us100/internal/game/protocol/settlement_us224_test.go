package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestUS224FatigueLengthAndFields(t *testing.T) {
	p, err := Fatigue(13, 273, 13)
	if err != nil {
		t.Fatal(err)
	}
	// US100 NOTI 36 (0x1434f7020..0x1434f721f): 5*u16 + 1*u8 = 11 bytes.
	if len(p) != 11 {
		t.Fatalf("expected 11-byte NOTI 36 payload, got %d", len(p))
	}
	if binary.LittleEndian.Uint16(p[0:]) != 13 ||
		binary.LittleEndian.Uint16(p[2:]) != 273 ||
		binary.LittleEndian.Uint16(p[4:]) != 13 ||
		binary.LittleEndian.Uint16(p[6:]) != 0 ||
		binary.LittleEndian.Uint16(p[8:]) != 0 ||
		p[10] != 0 {
		t.Fatalf("unexpected NOTI 36 fields: %x", p)
	}
}

func TestUS224ClearRewardEmptyAndNeoExtraCard(t *testing.T) {
	empty, err := ClearRewardUS224(ClearRewardUS224State{
		BaseExperience:    1000,
		ScoreExperience:   200,
		NeoExperience:     120,
		GrowthExperience:  240,
		MonsterExperience: 555,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 233 {
		t.Fatalf("expected 233-byte empty US100 NOTI 35, got %d", len(empty))
	}
	// Native 0x1434d3f85 subtracts offset 8 from offset 0 for DisplayedBase.
	if got := binary.LittleEndian.Uint32(empty[0:]); got != 1120 {
		t.Fatalf("wire base=%d, want 1120", got)
	}
	if got := binary.LittleEndian.Uint32(empty[4:]); got != 200 {
		t.Fatalf("score=%d, want 200", got)
	}
	if got := binary.LittleEndian.Uint32(empty[8:]); got != 120 {
		t.Fatalf("neo exp=%d, want 120", got)
	}
	if got := binary.LittleEndian.Uint32(empty[33:]); got != 240 {
		t.Fatalf("growth exp=%d, want 240", got)
	}
	// Empty layout: 131 + 8 (G0) + 4 (cost) + 8 (G1) + 8 (G2) = 159.
	// Middle 26B starts at 159: +8 is resultWindowFlag (167), +10 is MonsterExp (169).
	if empty[167] != 1 {
		t.Fatalf("result window flag=%d, want 1", empty[167])
	}
	if got := binary.LittleEndian.Uint32(empty[169:]); got != 555 {
		t.Fatalf("monster exp=%d, want 555", got)
	}

	// Non-empty Group 0 (1 row = +8B) and Group 2 Neo extra card (1 row + 1B style = +9B).
	s := ClearRewardUS224State{
		BaseExperience:    1000,
		ScoreExperience:   100,
		NeoExperience:     110,
		MonsterExperience: 777,
		NeoCardStyle:      1,
	}
	s.Cards[0] = []CardReward{{Template: 0, Amount: 420}}
	s.NeoCards[0] = []CardReward{{Template: 0, Amount: 430}}
	withCards, err := ClearRewardUS224(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(withCards) != 233+8+9 {
		t.Fatalf("expected 250-byte NOTI 35 with G0+G2 cards, got %d", len(withCards))
	}
	// Group 0 participant 0 at offset 131: count=1, template=0, amount=420.
	if withCards[131] != 1 || binary.LittleEndian.Uint32(withCards[132:]) != 0 || binary.LittleEndian.Uint32(withCards[136:]) != 420 {
		t.Fatalf("group 0 row mismatch: %x", withCards[131:140])
	}
	// Group 2 participant 0 starts at 131 + (8+8) + 4 + 8 = 159.
	if withCards[159] != 1 || binary.LittleEndian.Uint32(withCards[160:]) != 0 || binary.LittleEndian.Uint32(withCards[164:]) != 430 || withCards[168] != 1 {
		t.Fatalf("group 2 neo row mismatch: %x", withCards[159:169])
	}
	// MonsterExperience shifts by +8+9 = +17 -> 169+17 = 186.
	if got := binary.LittleEndian.Uint32(withCards[186:]); got != 777 {
		t.Fatalf("shifted monster exp=%d, want 777", got)
	}
}

func TestCardSelectedWithExtraNeoFlag(t *testing.T) {
	base, err := CardSelected(2)
	if err != nil {
		t.Fatal(err)
	}
	noExtra, err := CardSelectedWithExtra(2, false)
	if err != nil || !bytes.Equal(base, noExtra) {
		t.Fatalf("CardSelectedWithExtra(false) diverged: %v", err)
	}
	withExtra, err := CardSelectedWithExtra(2, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(withExtra) != 33 {
		t.Fatalf("expected 33B CMD 71 snapshot, got %d", len(withExtra))
	}
	// Row 0 byte 3 (offset 1 + 3 = 4) is participant 0's extra-card reveal flag (0x144bb2ad0).
	if withExtra[4] != 1 {
		t.Fatalf("participant 0 neo extra reveal flag=%d, want 1", withExtra[4])
	}
	// Row 2 byte 0 (offset 1 + 2*4 = 9) is card slot 2 assigned to participant 0.
	if withExtra[9] != 0 {
		t.Fatalf("card slot 2 owner=%d, want 0", withExtra[9])
	}
}

func TestUS224ClearRewardWithItemCardsAndPaidSelection(t *testing.T) {
	s := ClearRewardUS224State{
		BaseExperience:    1000,
		ScoreExperience:   100,
		NeoExperience:     110,
		MonsterExperience: 500,
		GoldCardCost:      840,
		NeoCardStyle:      1,
	}
	s.Cards[0] = []CardReward{{Template: 0, Amount: 420}, {Template: 27001, Amount: 1}}
	s.GoldCards[0] = []CardReward{{Template: 0, Amount: 0}, {Template: 27002, Amount: 1}}
	s.NeoCards[0] = []CardReward{{Template: 0, Amount: 430}, {Template: 27003, Amount: 1}}

	pkt, err := ClearRewardUS224(s)
	if err != nil {
		t.Fatal(err)
	}
	// Empty total 233 + G0(2*8=16) + G1(2*8=16) + G2(2*8+1=17) = 282.
	if len(pkt) != 282 {
		t.Fatalf("expected 282-byte NOTI 35 with G0+G1+G2 item cards, got %d", len(pkt))
	}
	// Group 0 participant 0 at offset 131: count=2, row0=(0,420), row1=(27001,1).
	if pkt[131] != 2 || binary.LittleEndian.Uint32(pkt[140:]) != 27001 || binary.LittleEndian.Uint32(pkt[144:]) != 1 {
		t.Fatalf("group 0 item row mismatch: %x", pkt[131:148])
	}
	// Group 0: 8 participants -> participant 0 is 1+16=17B, participants 1..7 are 7*1=7B => 24B.
	// GoldCardCost sits at 131 + 24 = 155; Group 1 starts at 159.
	if got := binary.LittleEndian.Uint32(pkt[155:]); got != 840 {
		t.Fatalf("gold card cost=%d, want 840", got)
	}
	// Group 1 participant 0 starts at 159: count=2, row0=(0,0), row1=(27002,1).
	if pkt[159] != 2 || binary.LittleEndian.Uint32(pkt[160:]) != 0 || binary.LittleEndian.Uint32(pkt[164:]) != 0 ||
		binary.LittleEndian.Uint32(pkt[168:]) != 27002 || binary.LittleEndian.Uint32(pkt[172:]) != 1 {
		t.Fatalf("group 1 paid card mismatch: %x", pkt[159:176])
	}

	snap, err := CardSelectedFull(1, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap) != 33 {
		t.Fatalf("expected 33B CMD 71 snapshot, got %d", len(snap))
	}
	// Row 1 byte 0 (1 + 1*4 = 5): free owner 0.
	if snap[5] != 0 || snap[6] != 255 {
		t.Fatalf("free card row mismatch: %x", snap[5:9])
	}
	// Row 3 byte 1 (1 + 3*4 + 1 = 14): paid owner 0.
	if snap[13] != 255 || snap[14] != 0 {
		t.Fatalf("paid card row mismatch: %x", snap[13:17])
	}
	// Row 0 byte 3 (1 + 3 = 4): neo extra flag 1.
	if snap[4] != 1 {
		t.Fatalf("neo extra flag=%d, want 1", snap[4])
	}

	// Verify CardSelectedWithPaidRewards embeds paid item tuples at slot 3 per ACK 71 (0x143481670).
	snapPaid, err := CardSelectedWithPaidRewards(1, 3, true, []CardReward{{Template: 0, Amount: 0}, {Template: 104010674, Amount: 1}})
	if err != nil {
		t.Fatal(err)
	}
	// 33 base bytes + 2 * 8 reward bytes = 49 bytes.
	if len(snapPaid) != 49 {
		t.Fatalf("expected 49B CMD 71 snapshot with 2 paid rewards, got %d", len(snapPaid))
	}
	// Slot 3 begins at offset 1 + 3*4 = 13: freeOwner=255, paidOwner=0, count=2, (0,0), (104010674,1), extra=0.
	if snapPaid[13] != 255 || snapPaid[14] != 0 || snapPaid[15] != 2 ||
		binary.LittleEndian.Uint32(snapPaid[16:]) != 0 || binary.LittleEndian.Uint32(snapPaid[20:]) != 0 ||
		binary.LittleEndian.Uint32(snapPaid[24:]) != 104010674 || binary.LittleEndian.Uint32(snapPaid[28:]) != 1 ||
		snapPaid[32] != 0 {
		t.Fatalf("slot 3 paid rewards layout mismatch: %x", snapPaid[13:33])
	}
	// Trailing slots 4..7 remain [255, 255, 0, 0] at offset 33..48.
	if !bytes.Equal(snapPaid[33:], []byte{255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0}) {
		t.Fatalf("slots 4..7 layout shifted: %x", snapPaid[33:])
	}
}

func TestUS224ClearRewardRankAndMonsterKillExp(t *testing.T) {
	s := ClearRewardUS224State{
		BaseExperience:    1000,
		ScoreExperience:   200,
		MonsterExperience: 30000,
		RankExperience:    [4]uint32{5000, 6000, 9000, 10000},
		MonsterKillExp: []MonsterKillExp{
			{Entity: 0x101b, Exp: 16195},
			{Entity: 0x103a, Exp: 16195},
		},
	}
	s.Cards[0] = []CardReward{{Template: 0, Amount: 420}}

	pkt, err := ClearRewardUS224(s)
	if err != nil {
		t.Fatal(err)
	}
	// Empty base is 233B + 2*8B (MonsterKillExp) + 8B (Group 0 row) = 257B.
	if len(pkt) != 257 {
		t.Fatalf("expected 257-byte NOTI 35, got %d", len(pkt))
	}
	for i, want := range s.RankExperience {
		if got := binary.LittleEndian.Uint32(pkt[111+i*4:]); got != want {
			t.Fatalf("RankExperience[%d]=%d, want %d", i, got, want)
		}
	}
	if got := binary.LittleEndian.Uint32(pkt[127:]); got != 2 {
		t.Fatalf("kill map count=%d, want 2", got)
	}
	if binary.LittleEndian.Uint32(pkt[131:]) != 0x101b || binary.LittleEndian.Uint32(pkt[135:]) != 16195 ||
		binary.LittleEndian.Uint32(pkt[139:]) != 0x103a || binary.LittleEndian.Uint32(pkt[143:]) != 16195 {
		t.Fatalf("kill map entries mismatch: %x", pkt[131:147])
	}
	// Group 0 shifted by +16 to offset 147.
	if pkt[147] != 1 || binary.LittleEndian.Uint32(pkt[148:]) != 0 || binary.LittleEndian.Uint32(pkt[152:]) != 420 {
		t.Fatalf("shifted Group 0 row mismatch: %x", pkt[147:156])
	}
	// MonsterExperience shifted by +16 +8 = +24 from 169 to 193.
	if got := binary.LittleEndian.Uint32(pkt[193:]); got != 30000 {
		t.Fatalf("shifted MonsterExperience=%d, want 30000", got)
	}
}
