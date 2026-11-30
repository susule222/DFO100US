package character

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"testing"
)

func TestUS100ExistingGhostbladeGetsPassiveRanksWithoutSaveMigration(t *testing.T) {
	const dir = "../../configs/us100/"
	c, err := catalog.LoadCharacters(dir + "characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := LoadLearningCatalog(dir+"skills.generated.json", c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Catalog: c, Learning: l, V224: true}
	p := c.Professions[0]
	st := State{
		Level: 32, Advancement: 5, InitialSkills: p.InitialSkills, SourceSHA256: p.RawSHA256,
		SkillPoints: [2]uint16{25, 2010}, LearnedSkills: [2]map[uint16]byte{{283: 1}, nil},
		SkillSlots: [2]map[uint16]uint16{{283: 7}, nil},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{Profession: 0, ConfigVersion: c.Source.Checksum, State: raw}
	trees, err := s.entrySkillTrees(role, st)
	if err != nil {
		t.Fatal(err)
	}
	for style, tree := range trees {
		got := map[uint16]byte{}
		for _, row := range tree {
			got[row.ID] = row.Level
		}
		if got[281] != 1 || got[305] != 1 || got[295] != 0 || got[283] != byte(1-style) {
			t.Fatalf("unexpected entry ranks in style %d: %v", style, got)
		}
		rows, err := s.skillRows(role, st, style)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if (row.ID == 281 || row.ID == 305) && row.Slot < 14 {
				t.Fatalf("passive added to a shortcut: %+v", row)
			}
			if row.ID == 283 && row != (protocol.LearnedSkill{ID: 283, Slot: 7, Level: 1}) {
				t.Fatalf("existing shortcut changed: %+v", row)
			}
		}
	}
	if st.LearnedSkills[0][281] != 0 || st.LearnedSkills[0][305] != 0 || st.SkillPoints != [2]uint16{25, 2010} {
		t.Fatalf("projection mutated stored rank or SP: %+v", st)
	}
	other := role
	other.ConfigVersion = "another archive"
	if got := s.advancementSkillGrants(other, st); len(got) != 0 {
		t.Fatalf("wrong archive granted passives: %v", got)
	}
	st.Level = 14
	if got := s.advancementSkillGrants(role, st); len(got) != 0 {
		t.Fatalf("below advancement level granted passives: %v", got)
	}
}
