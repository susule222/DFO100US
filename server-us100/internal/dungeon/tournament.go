package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
)

// TournamentEnemyPoolEntry represents one weighted opponent entry from a
// tournament map's [tournament enemies] section.
type TournamentEnemyPoolEntry struct {
	Template uint32
	Weight   int32
	IsAPC    bool
}

// ParseTournamentEnemies reads the [tournament enemies] section of a Shonan
// Tournament map script. Observed PVF formats (maps 17100, 17101, 17102, 95265,
// 95266):
//
//	[tournament enemies]
//	1 `[monster]` 56048 900 `<7::zagyu_name>` 56047 300 `<7::moonsu_name>` ...
//	[/tournament enemies]
//
// Real PVF entries include a Type 8 localization string reference after each
// (TemplateID, Weight) pair, and Black Dragon 17102 uses `[apc]` instead of
// `[monster]`.
func ParseTournamentEnemies(script catalog.ScriptRecord) (entries []TournamentEnemyPoolEntry, isAPC bool) {
	c := script.Cells
	inSection := false
	kindSeen := false
	skipTier := false
	for i := 0; i < len(c); i++ {
		cell := c[i]
		if cell.Type == 3 {
			inSection = cell.Text == "[tournament enemies]"
			kindSeen = false
			skipTier = false
			continue
		}
		if !inSection {
			continue
		}
		if !kindSeen {
			if !skipTier && cell.Type == 0 {
				skipTier = true
				continue
			}
			if cell.Type == 6 && (cell.Text == "[monster]" || cell.Text == "[apc]") {
				isAPC = cell.Text == "[apc]"
				kindSeen = true
				continue
			}
			continue
		}
		if cell.Type == 8 {
			continue
		}
		if i+1 >= len(c) {
			break
		}
		idTok := c[i]
		wTok := c[i+1]
		if idTok.Type != 0 || wTok.Type != 0 {
			break
		}
		i++
		if idTok.Value > 0 && wTok.Value > 0 {
			entries = append(entries, TournamentEnemyPoolEntry{
				Template: uint32(idTok.Value),
				Weight:   wTok.Value,
				IsAPC:    isAPC,
			})
		}
	}
	return entries, isAPC
}

// BuildTournamentLineup deterministically constructs a 16-entrant bracket tree
// (4 stages of sizes [16, 8, 4, 2]), the 4 round opponent entries for NOTI 372,
// and the matching 4 server-side DungeonMonster records (entities 4096..4099).
func BuildTournamentLineup(pool []TournamentEnemyPoolEntry, isAPC bool, basisLevel uint32, seed uint32) (
	bracket [4][]protocol.TournamentBracketSlot,
	rounds [4]protocol.TournamentRoundEnemy,
	monsters []protocol.DungeonMonster,
) {
	lvl := basisLevel
	if lvl < 1 {
		lvl = 1
	}
	if lvl > 255 {
		lvl = 255
	}
	level := byte(lvl)
	level16 := uint16(lvl)

	chosen := pickTournamentEntrants(pool, 15, seed)
	// chosen[0..3] are the player's 4 round opponents (R16, QF, SF, Final).
	opp := chosen[0:4]

	// Stage 0 (16 entrants): player at slot 0, opp[0] at slot 1,
	// opp[1] at slot 2, opp[2] at slot 4, opp[3] at slot 8; remaining filled from chosen[4..14].
	s0 := make([]protocol.TournamentBracketSlot, 16)
	s0[0] = protocol.TournamentBracketSlot{ParticipantID: 0, Level: 0}
	s0[1] = protocol.TournamentBracketSlot{ParticipantID: opp[0].Template, Level: level16}
	s0[2] = protocol.TournamentBracketSlot{ParticipantID: opp[1].Template, Level: level16}
	s0[4] = protocol.TournamentBracketSlot{ParticipantID: opp[2].Template, Level: level16}
	s0[8] = protocol.TournamentBracketSlot{ParticipantID: opp[3].Template, Level: level16}
	restIdx := 4
	for i := 0; i < 16; i++ {
		if i == 0 || i == 1 || i == 2 || i == 4 || i == 8 {
			continue
		}
		if restIdx < len(chosen) {
			s0[i] = protocol.TournamentBracketSlot{ParticipantID: chosen[restIdx].Template, Level: level16}
			restIdx++
		}
	}
	bracket[0] = s0

	// Stage 1..3: each stage s+1 slot k is the winner from stage s slot 2*k
	// (so player stays at slot 0 and opp[1..3] advance visibly into slot 1).
	for stage := 1; stage < 4; stage++ {
		prev := bracket[stage-1]
		cur := make([]protocol.TournamentBracketSlot, len(prev)/2)
		for k := range cur {
			cur[k] = prev[2*k]
		}
		bracket[stage] = cur
	}

	monsters = make([]protocol.DungeonMonster, 4)
	for r := 0; r < 4; r++ {
		ent := uint16(4096 + r)
		roundRank := byte(0)
		monsterRank := byte(0)
		if isAPC {
			monsterRank = 5
		}
		if r == 3 {
			roundRank = 3
			if isAPC {
				monsterRank = 8
			} else {
				monsterRank = 3
			}
		}
		rounds[r] = protocol.TournamentRoundEnemy{
			Entity:   ent,
			Template: opp[r].Template,
			Level:    level,
			Rank:     roundRank,
		}
		monsters[r] = protocol.DungeonMonster{
			Entity:      ent,
			SourceIndex: uint32(r),
			Level:       level,
			Template:    opp[r].Template,
			Rank:        monsterRank,
			Team:        100,
		}
	}
	return bracket, rounds, monsters
}

func pickTournamentEntrants(pool []TournamentEnemyPoolEntry, count int, seed uint32) []TournamentEnemyPoolEntry {
	out := make([]TournamentEnemyPoolEntry, 0, count)
	if len(pool) == 0 || count <= 0 {
		return out
	}
	rng := seed
	if rng == 0 {
		rng = 0x9e3779b9
	}
	nextRand := func() uint32 {
		// xorshift32 for deterministic selection
		rng ^= rng << 13
		rng ^= rng >> 17
		rng ^= rng << 5
		return rng
	}

	remaining := make([]TournamentEnemyPoolEntry, len(pool))
	copy(remaining, pool)
	for len(out) < count {
		if len(remaining) == 0 {
			remaining = make([]TournamentEnemyPoolEntry, len(pool))
			copy(remaining, pool)
		}
		var total int64
		for _, e := range remaining {
			w := int64(e.Weight)
			if w <= 0 {
				w = 1
			}
			total += w
		}
		pick := int64(nextRand()) % total
		chosenIdx := 0
		var acc int64
		for i, e := range remaining {
			w := int64(e.Weight)
			if w <= 0 {
				w = 1
			}
			acc += w
			if pick < acc {
				chosenIdx = i
				break
			}
		}
		out = append(out, remaining[chosenIdx])
		remaining = append(remaining[:chosenIdx], remaining[chosenIdx+1:]...)
	}
	return out
}
