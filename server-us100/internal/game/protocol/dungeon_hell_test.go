package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestStartMapUS100HellRoomFlagAndWaveEncoding(t *testing.T) {
	monsters := []DungeonMonster{
		{
			Entity:                    4097,
			SourceIndex:               0,
			Template:                  10618,
			Level:                     85,
			Rank:                      1,
			Team:                      100,
			SpecialPassiveObject:      true,
			SpecialPassiveObjectIndex: -1,
			HellWave:                  1,
		},
		{
			Entity:                    4098,
			SourceIndex:               DynamicAIAllySourceIndex,
			Template:                  166,
			Level:                     85,
			Rank:                      7,
			Team:                      100,
			SpecialPassiveObject:      true,
			SpecialPassiveObjectIndex: -1,
			HellWave:                  1,
		},
		{
			Entity:   4099,
			Template: 64002,
			Level:    85,
			Rank:     0,
		},
	}

	normal, err := StartMapUS100(StartMapState{
		Position:       [2]byte{3, 1},
		Seed:           0x12345678,
		Map:            21420,
		IsHellRoom:     false,
		HellDifficulty: 0,
		Monsters:       monsters,
	})
	if err != nil {
		t.Fatalf("StartMapUS100 normal failed: %v", err)
	}
	if normal[7] != 0 {
		t.Fatalf("expected normal offset 7 HellDifficulty=0, got %d", normal[7])
	}
	if !bytes.Equal(normal[len(normal)-4:], []byte{0, 0, 0, 0}) {
		t.Fatalf("expected normal trailer 00000000, got %x", normal[len(normal)-4:])
	}

	hell, err := StartMapUS100(StartMapState{
		Position:       [2]byte{3, 1},
		Seed:           0x12345678,
		Map:            21420,
		IsHellRoom:     true,
		HellDifficulty: 2,
		Monsters:       monsters,
	})
	if err != nil {
		t.Fatalf("StartMapUS100 hell failed: %v", err)
	}
	if hell[7] != 2 {
		t.Fatalf("expected hell offset 7 HellDifficulty=2, got %d", hell[7])
	}
	if !bytes.Equal(hell[len(hell)-4:], []byte{0, 1, 0, 0}) {
		t.Fatalf("expected hell trailer 00010000, got %x", hell[len(hell)-4:])
	}

	infoNormal := DungeonInfo(DungeonInfoState{ID: 85, Difficulty: 4, Maze: 0, Boss: [2]byte{2, 0}})
	if infoNormal[12] != 0 {
		t.Fatalf("expected normal NOTI 28 offset 12 HellMode=0, got %d", infoNormal[12])
	}
	infoHell := DungeonInfo(DungeonInfoState{ID: 85, Difficulty: 4, Maze: 0, Boss: [2]byte{2, 0}, HasRandomHell: true, RandomHell: [2]byte{1, 0}})
	if infoHell[12] != 0 {
		t.Fatalf("expected NOTI 28 offset 12 (practice mode) == 0 for Hell run, got %d", infoHell[12])
	}

	// Verify 25-byte monster rows encode HellWave u16[0] and SpoFlag/SpoIndex.
	// Header: pos(2) + layerMode(1) + seed(4) + 0,0(2) + u32(1)(4) + firstLoad(1) + map(4) + count(1) = 19 bytes.
	const rowStart = 19
	const rowLen = 25
	if len(hell) != rowStart+len(monsters)*rowLen+4 {
		t.Fatalf("unexpected hell StartMapUS100 length: %d", len(hell))
	}
	for i, want := range monsters {
		row := hell[rowStart+i*rowLen : rowStart+(i+1)*rowLen]
		if gotWave := binary.LittleEndian.Uint16(row[0:2]); gotWave != want.HellWave {
			t.Fatalf("row %d HellWave=%d want %d", i, gotWave, want.HellWave)
		}
		if src := binary.LittleEndian.Uint32(row[5:9]); src != want.SourceIndex {
			t.Fatalf("row %d SourceIndex=%d want %d", i, src, want.SourceIndex)
		}
		if ent := binary.LittleEndian.Uint16(row[9:11]); ent != want.Entity {
			t.Fatalf("row %d Entity=%d want %d", i, ent, want.Entity)
		}
		if tpl := binary.LittleEndian.Uint32(row[11:15]); tpl != want.Template {
			t.Fatalf("row %d Template=%d want %d", i, tpl, want.Template)
		}
		if row[15] != want.Level || row[16] != want.Rank {
			t.Fatalf("row %d level/rank=%d/%d want %d/%d", i, row[15], row[16], want.Level, want.Rank)
		}
		if want.SpecialPassiveObject {
			if row[18] != 1 || row[19] != 0xff {
				t.Fatalf("row %d spo=%d/%#x want 1/0xff", i, row[18], row[19])
			}
		} else if row[18] != 0 || row[19] != 0xff {
			t.Fatalf("row %d normal spo=%d/%#x want 0/0xff", i, row[18], row[19])
		}
		if team := binary.LittleEndian.Uint32(row[20:24]); team != want.Team {
			t.Fatalf("row %d Team=%d want %d", i, team, want.Team)
		}
	}
}
