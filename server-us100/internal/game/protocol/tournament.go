package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// NotiTournamentInfo is S0/0174 (372, 0x1434e4220): populates the 16-entrant
	// bracket tree and 4-round opponent list inside CNTournamentModule.
	NotiTournamentInfo = 372
	// NotiTournamentMapInfo is S0/0175 (373, 0x1434e4760): enters the tournament
	// arena map. Monsters are spawned per-round from NOTI 372, so monsterCount=0.
	NotiTournamentMapInfo = 373
	// NotiTournamentClearReward is S0/0176 (374, 0x1434e3fd0): delivers clear exp
	// and normal/special reward cards after winning the championship round.
	NotiTournamentClearReward = 374
	// CmdTournamentRewardSelectState is C0/01C1 (449, ACK 0x1434821e0).
	CmdTournamentRewardSelectState = 449
	// CmdTournamentRewardSelect is C0/01C2 (450, ACK 0x1434820f0).
	CmdTournamentRewardSelect = 450
)

// TournamentBracketSlot represents one participant slot in a bracket stage
// (NOTI 372 first loop, 0x1434e42c0..0x1434e434d). ParticipantID==0 marks the
// local player slot via 0x143930560.
type TournamentBracketSlot struct {
	ParticipantID uint32
	Level         uint16
}

// TournamentRoundEnemy represents one opponent entry for a tournament round
// (NOTI 372 second loop, 0x1434e43d0..0x1434e4460).
type TournamentRoundEnemy struct {
	Entity   uint16
	Template uint32
	Level    byte
	Rank     byte // 0 = normal (rounds 0..2), 3 = boss (final round 3)
}

// TournamentInfoState is the payload state for NOTI 372 (TOURNAMENT_INFO).
// CNRDTournamentParticipantTree::Init(0x10) expects 4 stages of lengths
// [16, 8, 4, 2] and 4 rounds each containing TeamSize opponents.
type TournamentInfoState struct {
	DungeonID  uint32
	Difficulty byte
	TeamSize   byte // 1 for solo 1v1
	Bracket    [4][]TournamentBracketSlot
	Rounds     [4][]TournamentRoundEnemy
}

// TournamentInfo encodes NOTI 372 (0x1434e4220).
func TournamentInfo(s TournamentInfoState) ([]byte, error) {
	if s.TeamSize == 0 {
		return nil, fmt.Errorf("tournament team size must be >= 1")
	}
	expectedSlots := [4]int{16, 8, 4, 2}
	for stage := 0; stage < 4; stage++ {
		if len(s.Bracket[stage]) != expectedSlots[stage] {
			return nil, fmt.Errorf("tournament bracket stage %d must have %d slots, got %d", stage, expectedSlots[stage], len(s.Bracket[stage]))
		}
		if len(s.Rounds[stage]) != int(s.TeamSize) {
			return nil, fmt.Errorf("tournament round %d must have %d enemies, got %d", stage, s.TeamSize, len(s.Rounds[stage]))
		}
	}
	p := add32(nil, s.DungeonID)
	p = append(p, s.Difficulty, s.TeamSize)
	for stage := 0; stage < 4; stage++ {
		p = append(p, byte(stage), byte(len(s.Bracket[stage])))
		for slot, entry := range s.Bracket[stage] {
			p = append(p, byte(slot))
			for m := byte(0); m < s.TeamSize; m++ {
				p = add32(p, entry.ParticipantID)
				p = add16(p, entry.Level)
			}
		}
	}
	for round := 0; round < 4; round++ {
		p = append(p, byte(round))
		for _, enemy := range s.Rounds[round] {
			p = add16(p, enemy.Entity)
			p = add32(p, enemy.Template)
			p = append(p, enemy.Level, enemy.Rank)
		}
	}
	return p, nil
}

// TournamentMapInfoState is the payload state for NOTI 373 (TOURNAMENT_MAP_INFO).
type TournamentMapInfoState struct {
	Position [2]byte
	Seed     uint32
	Map      uint32
}

// TournamentMapInfo encodes the 15-byte NOTI 373 (0x1434e4760) payload with
// mode=1, monsterCount=0, objectCount=0, and hellEventFlag=0.
func TournamentMapInfo(s TournamentMapInfoState) ([]byte, error) {
	if s.Map == 0 {
		return nil, fmt.Errorf("invalid tournament map id")
	}
	p := []byte{s.Position[0], s.Position[1]}
	p = add32(p, s.Seed)
	p = append(p, 0, 1) // global 0x149789b0a, mode=1 (enters 0x1434e4892 map block)
	p = add32(p, s.Map)
	p = append(p, 0, 0, 0) // monsterCount=0, objectCount=0, hellEventFlag=0
	return p, nil
}

// TournamentRewardCard is one reward card entry in NOTI 374.
type TournamentRewardCard struct {
	ItemID uint32
	Count  uint32
	Option uint16
}

// Tournament rank indices for NOTI 374 leading u8 (0x1434e4007 -> +0x88),
// rendered as frames 2*Rank and 2*Rank+1 of pve_rank.img (10 frames total).
const (
	TournamentRankQualifiers   byte = 0
	TournamentRankSemis        byte = 1
	TournamentRankFinals       byte = 2
	TournamentRankChampionship byte = 3
	TournamentRankWin          byte = 4
)

// TournamentClearRewardState is the payload state for NOTI 374.
type TournamentClearRewardState struct {
	Rank         byte
	ClearExp     uint32
	NormalCards  []TournamentRewardCard
	SpecialCards []TournamentRewardCard
}

// TournamentClearReward encodes NOTI 374 (0x1434e3fd0).
// SpecialCards must be non-empty on championship win so the client sets
// CNTournamentModule+0x344 = 1 and opens the victory + reward card flow.
func TournamentClearReward(s TournamentClearRewardState) ([]byte, error) {
	if s.Rank > TournamentRankWin {
		return nil, fmt.Errorf("invalid tournament clear rank: %d", s.Rank)
	}
	if len(s.NormalCards) > 4 {
		return nil, fmt.Errorf("too many tournament normal cards: %d", len(s.NormalCards))
	}
	if len(s.SpecialCards) > 4 {
		return nil, fmt.Errorf("too many tournament special cards: %d", len(s.SpecialCards))
	}
	p := []byte{s.Rank}
	p = add32(p, s.ClearExp)
	p = append(p, 0) // count1 (unused player reward rows)
	p = append(p, byte(len(s.NormalCards)))
	for _, c := range s.NormalCards {
		p = add32(p, c.ItemID)
		p = add32(p, c.Count)
		p = add16(p, c.Option)
	}
	p = append(p, byte(len(s.SpecialCards)))
	for _, c := range s.SpecialCards {
		p = add32(p, c.ItemID)
		p = add32(p, c.Count)
		p = add16(p, c.Option)
	}
	return p, nil
}

// TournamentRewardSelectStateAck encodes ACK 449 (0x1434821e0):
// u8 success (1) followed by 8 bytes consumed by the client loop (ebx=8).
func TournamentRewardSelectStateAck() []byte {
	return []byte{1, 0, 0, 0, 0, 0, 0, 0, 0}
}

// TournamentRewardSelectRequest is the decoded body of CMD 450 (0x143929f39 / 0x143929fae).
type TournamentRewardSelectRequest struct {
	IsSpecial bool
	CardIndex byte
}

// DecodeTournamentRewardSelect parses CMD 450 (2 bytes: u8 isSpecial, u8 cardIndex,
// optionally zero-padded to 16 bytes by the codec).
func DecodeTournamentRewardSelect(p []byte) (TournamentRewardSelectRequest, error) {
	if len(p) < 2 || len(p) > 16 {
		return TournamentRewardSelectRequest{}, fmt.Errorf("tournament reward select must contain 2..16 bytes, got %d", len(p))
	}
	if p[0] > 1 {
		return TournamentRewardSelectRequest{}, fmt.Errorf("invalid tournament reward card group %d", p[0])
	}
	if p[1] >= 4 {
		return TournamentRewardSelectRequest{}, fmt.Errorf("invalid tournament reward card index %d", p[1])
	}
	for _, b := range p[2:] {
		if b != 0 {
			return TournamentRewardSelectRequest{}, fmt.Errorf("non-zero padding in tournament reward select")
		}
	}
	return TournamentRewardSelectRequest{
		IsSpecial: p[0] == 1,
		CardIndex: p[1],
	}, nil
}

// TournamentRewardSelectAck encodes ACK 450 (0x1434820f0):
// u8 success (1), u8 n1, n1 bytes (normal card slot states), u8 n2, n2 bytes (special card slot states).
// In solo play, 0 marks picked by player slot 0 and 0xFF marks unpicked.
func TournamentRewardSelectAck(normalSlots, specialSlots []byte) []byte {
	p := make([]byte, 0, 3+len(normalSlots)+len(specialSlots))
	p = append(p, 1, byte(len(normalSlots)))
	p = append(p, normalSlots...)
	p = append(p, byte(len(specialSlots)))
	p = append(p, specialSlots...)
	return p
}

// DecodeTournamentRewardSelectAck is kept internal for tests only? No, helper omitted.
var _ = binary.LittleEndian
