package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestTournamentInfoEncoding(t *testing.T) {
	var state TournamentInfoState
	state.DungeonID = 123
	state.Difficulty = 2
	state.TeamSize = 1

	sizes := [4]int{16, 8, 4, 2}
	for stage := 0; stage < 4; stage++ {
		slots := make([]TournamentBracketSlot, sizes[stage])
		for i := range slots {
			if i == 0 {
				slots[i] = TournamentBracketSlot{ParticipantID: 0, Level: 0}
			} else {
				slots[i] = TournamentBracketSlot{ParticipantID: uint32(56000 + stage*10 + i), Level: 86}
			}
		}
		state.Bracket[stage] = slots
		state.Rounds[stage] = []TournamentRoundEnemy{{
			Entity:   uint16(4096 + stage),
			Template: uint32(56040 + stage),
			Level:    86,
			Rank:     map[bool]byte{true: 3, false: 0}[stage == 3],
		}}
	}

	raw, err := TournamentInfo(state)
	if err != nil {
		t.Fatalf("TournamentInfo failed: %v", err)
	}

	// Expected length:
	// Header: 4 + 1 + 1 = 6
	// Bracket: sum_{s=0..3}(2 + sizes[s]*(1 + 6)) = (2+112)+(2+56)+(2+28)+(2+14) = 218
	// Rounds: 4 * (1 + 2 + 4 + 1 + 1) = 36
	// Total = 260
	if len(raw) != 260 {
		t.Fatalf("unexpected NOTI 372 length: got %d want 260", len(raw))
	}

	off := 0
	if got := binary.LittleEndian.Uint32(raw[off:]); got != 123 {
		t.Fatalf("dungeon id = %d want 123", got)
	}
	off += 4
	if raw[off] != 2 || raw[off+1] != 1 {
		t.Fatalf("diff/teamSize = %d/%d want 2/1", raw[off], raw[off+1])
	}
	off += 2

	for stage := 0; stage < 4; stage++ {
		if raw[off] != byte(stage) || raw[off+1] != byte(sizes[stage]) {
			t.Fatalf("stage %d header = %d/%d", stage, raw[off], raw[off+1])
		}
		off += 2
		for i := 0; i < sizes[stage]; i++ {
			if raw[off] != byte(i) {
				t.Fatalf("stage %d slot %d index = %d", stage, i, raw[off])
			}
			off++
			pid := binary.LittleEndian.Uint32(raw[off:])
			lvl := binary.LittleEndian.Uint16(raw[off+4:])
			off += 6
			want := state.Bracket[stage][i]
			if pid != want.ParticipantID || lvl != want.Level {
				t.Fatalf("stage %d slot %d = (%d,%d) want (%d,%d)", stage, i, pid, lvl, want.ParticipantID, want.Level)
			}
		}
	}

	for round := 0; round < 4; round++ {
		if raw[off] != byte(round) {
			t.Fatalf("round %d byte = %d", round, raw[off])
		}
		off++
		ent := binary.LittleEndian.Uint16(raw[off:])
		tpl := binary.LittleEndian.Uint32(raw[off+2:])
		lvl := raw[off+6]
		rank := raw[off+7]
		off += 8
		want := state.Rounds[round][0]
		if ent != want.Entity || tpl != want.Template || lvl != want.Level || rank != want.Rank {
			t.Fatalf("round %d = (%d,%d,%d,%d) want (%d,%d,%d,%d)", round, ent, tpl, lvl, rank, want.Entity, want.Template, want.Level, want.Rank)
		}
	}
	if off != len(raw) {
		t.Fatalf("unconsumed bytes: %d/%d", off, len(raw))
	}
}

func TestTournamentMapInfoEncoding(t *testing.T) {
	if _, err := TournamentMapInfo(TournamentMapInfoState{}); err == nil {
		t.Fatal("expected error for map 0")
	}
	raw, err := TournamentMapInfo(TournamentMapInfoState{
		Position: [2]byte{0, 0},
		Seed:     0x12345678,
		Map:      95265,
	})
	if err != nil {
		t.Fatalf("TournamentMapInfo failed: %v", err)
	}
	if len(raw) != 15 {
		t.Fatalf("NOTI 373 length = %d want 15", len(raw))
	}
	if binary.LittleEndian.Uint32(raw[2:6]) != 0x12345678 {
		t.Fatalf("bad seed: %x", raw[2:6])
	}
	if raw[6] != 0 || raw[7] != 1 {
		t.Fatalf("bad global/mode bytes: %x %x", raw[6], raw[7])
	}
	if binary.LittleEndian.Uint32(raw[8:12]) != 95265 {
		t.Fatalf("bad map id: %d", binary.LittleEndian.Uint32(raw[8:12]))
	}
	if raw[12] != 0 || raw[13] != 0 || raw[14] != 0 {
		t.Fatalf("expected zero monster/object/hell bytes, got %x", raw[12:15])
	}
}

func TestTournamentClearRewardEncoding(t *testing.T) {
	normal := []TournamentRewardCard{
		{ItemID: 3037, Count: 10, Option: 0},
		{ItemID: 2680778, Count: 5, Option: 1},
	}
	special := []TournamentRewardCard{
		{ItemID: 2600014, Count: 5, Option: 0},
		{ItemID: 10000070, Count: 10, Option: 2},
	}
	raw, err := TournamentClearReward(TournamentClearRewardState{
		Rank:         TournamentRankWin,
		ClearExp:     10000,
		NormalCards:  normal,
		SpecialCards: special,
	})
	if err != nil {
		t.Fatalf("TournamentClearReward failed: %v", err)
	}
	// 1 (rank) + 4 (exp) + 1 (count1=0) + 1 (n=2) + 2*10 + 1 (n=2) + 2*10 = 48
	if len(raw) != 48 {
		t.Fatalf("NOTI 374 length = %d want 48", len(raw))
	}
	if raw[0] != TournamentRankWin || binary.LittleEndian.Uint32(raw[1:5]) != 10000 || raw[5] != 0 || raw[6] != 2 {
		t.Fatalf("bad NOTI 374 header: %x", raw[:7])
	}
	if binary.LittleEndian.Uint32(raw[7:11]) != 3037 || binary.LittleEndian.Uint32(raw[11:15]) != 10 || binary.LittleEndian.Uint16(raw[15:17]) != 0 {
		t.Fatalf("bad first normal card: %x", raw[7:17])
	}
	if raw[27] != 2 {
		t.Fatalf("bad special card count: %d", raw[27])
	}
	if binary.LittleEndian.Uint32(raw[38:42]) != 10000070 || binary.LittleEndian.Uint32(raw[42:46]) != 10 || binary.LittleEndian.Uint16(raw[46:48]) != 2 {
		t.Fatalf("bad second special card: %x", raw[38:48])
	}
	if _, err := TournamentClearReward(TournamentClearRewardState{Rank: 5}); err == nil {
		t.Fatal("expected error for invalid tournament clear rank 5")
	}
}

func TestTournamentRewardSelectAndAck(t *testing.T) {
	stateAck := TournamentRewardSelectStateAck()
	wantState := []byte{1, 0, 0, 0, 0, 0, 0, 0, 0}
	if !bytes.Equal(stateAck, wantState) {
		t.Fatalf("ACK 449 = %x want %x", stateAck, wantState)
	}

	req, err := DecodeTournamentRewardSelect([]byte{1, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil {
		t.Fatalf("DecodeTournamentRewardSelect failed: %v", err)
	}
	if !req.IsSpecial || req.CardIndex != 2 {
		t.Fatalf("decoded req = %+v want {IsSpecial:true CardIndex:2}", req)
	}

	req2, err := DecodeTournamentRewardSelect([]byte{0, 1})
	if err != nil {
		t.Fatalf("DecodeTournamentRewardSelect 2-byte failed: %v", err)
	}
	if req2.IsSpecial || req2.CardIndex != 1 {
		t.Fatalf("decoded req2 = %+v want {IsSpecial:false CardIndex:1}", req2)
	}

	if _, err := DecodeTournamentRewardSelect([]byte{2, 0}); err == nil {
		t.Fatal("expected error for invalid card group")
	}
	if _, err := DecodeTournamentRewardSelect([]byte{0, 4}); err == nil {
		t.Fatal("expected error for invalid card index")
	}
	if _, err := DecodeTournamentRewardSelect([]byte{0, 0, 1}); err == nil {
		t.Fatal("expected error for non-zero padding")
	}

	ack := TournamentRewardSelectAck([]byte{0xFF, 0, 0xFF, 0xFF}, []byte{0xFF, 0xFF, 0, 0xFF})
	wantAck := []byte{1, 4, 0xFF, 0, 0xFF, 0xFF, 4, 0xFF, 0xFF, 0, 0xFF}
	if !bytes.Equal(ack, wantAck) {
		t.Fatalf("ACK 450 = %x want %x", ack, wantAck)
	}
}
