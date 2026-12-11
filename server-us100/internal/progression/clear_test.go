package progression

import (
	"dfolan/internal/catalog"
	"testing"
)

func TestSourceClearBaseAndReferenceRankFormula(t *testing.T) {
	c, e := catalog.LoadProgression("../../configs/progression.next25.json")
	if e != nil {
		t.Fatal(e)
	}
	d, e := catalog.LoadDungeons("../../configs/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	got, e := DungeonClear(c, d.Dungeons[3], 0, 50)
	// Current level3 base126, decimal rate1.3, rank50 crosses four thresholds.
	// The explicit reference formula floors base to163 and its15% score to24.
	if e != nil || got.Base != 163 || got.Score != 24 || got.Grade != 50 {
		t.Fatal(got, e)
	}
	c.DifficultyRates[0] = 2
	got, e = DungeonClear(c, d.Dungeons[3], 0, 50)
	if e != nil || got.Base != 252 || got.Score != 37 {
		t.Fatal("rate did not follow source", got, e)
	}
	if _, e = DungeonClear(c, d.Dungeons[3], 255, 50); e == nil {
		t.Fatal("unknown difficulty accepted")
	}
}

func TestHighRankClearScoreExperienceBonus(t *testing.T) {
	c, e := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	d, e := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		rank      byte
		wantGrade byte
	}{
		{rank: 80, wantGrade: 80},
		{rank: 90, wantGrade: 90},
		{rank: 99, wantGrade: 99},
	} {
		got, err := DungeonClear(c, d.Dungeons[3], 0, tc.rank)
		if err != nil {
			t.Fatalf("rank %d: %v", tc.rank, err)
		}
		if got.Grade != tc.wantGrade {
			t.Fatalf("rank %d Grade=%d, want %d", tc.rank, got.Grade, tc.wantGrade)
		}
		wantScore := uint32(float64(got.Base) * 0.20)
		if got.Base == 0 || got.Score == 0 || got.Score != wantScore {
			t.Fatalf("rank %d got Base=%d Score=%d, want Score=%d", tc.rank, got.Base, got.Score, wantScore)
		}
	}
}
