package character

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"slices"
	"testing"
)

func TestLeapStyleIIShadow(t *testing.T) {
	type skill = protocol.LearnedSkill
	for _, tc := range []struct {
		first, second byte
		omit          bool
	}{
		{1, 0, true}, {2, 1, false}, {0, 0, false}, {0, 1, false},
	} {
		a := []skill{{ID: 175, Level: tc.first, Slot: 18}}
		b := []skill{{ID: 25, Level: 1, Slot: 15}, {ID: 175, Level: tc.second, Slot: 46}, {ID: 180, Slot: 47}}
		orig := slices.Clone(b)
		want := b
		if tc.omit {
			want = []skill{b[0], b[2]}
		}
		got := omitStyleIICommandShadows(a, b, func(id uint16) bool { return id == 175 })
		if !slices.Equal(got, want) || !slices.Equal(orig, b) {
			t.Fatalf("%+v: got %+v, original %+v", tc, got, b)
		}
	}
}

func TestEntrySkillsStyleIINativeCleanupAndCustomCommandShadow(t *testing.T) {
	c, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Catalog: c, Learning: l}
	prof := c.Professions[0]
	// Skill 20 (normalwave) has native command (DOWN),(RIGHT),(SKILL) = {1,3,4}.
	// Skill 67 (weaponcombo) has no native command, so Style II Level=0 shadow
	// should only be omitted when Style I has a custom command bound to it.
	st := State{
		Level:         100,
		Advancement:   1,
		SourceSHA256:  prof.RawSHA256,
		InitialSkills: prof.InitialSkills,
		LearnedSkills: [2]map[uint16]byte{
			{20: 1, 67: 1},
			{20: 1},
		},
		SkillCommands: [2]map[uint16][]byte{
			{67: {0, 4}},
			{20: {1, 3, 4}},
		},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.EntrySkills(storage.Character{Profession: 0, State: raw, ConfigVersion: c.Source.Checksum})
	if err != nil {
		t.Fatal(err)
	}
	trees := pbFields(t, b[4:])[2]
	if len(trees) != 2 {
		t.Fatalf("expected 2 skill trees, got %d", len(trees))
	}
	style2Has67 := false
	style2Skill20HasCmd := false
	for _, item := range pbFields(t, trees[1])[3] {
		f := pbFields(t, item)
		id, _ := binary.Uvarint(f[2][0])
		if id == 67 {
			style2Has67 = true
		}
		if id == 20 && len(f[4]) > 0 {
			style2Skill20HasCmd = true
		}
	}
	if style2Has67 {
		t.Fatal("expected Style II Level=0 shadow for skill 67 (with Style I custom command) to be omitted")
	}
	if style2Skill20HasCmd {
		t.Fatal("expected Style II native-equivalent command on skill 20 to be stripped")
	}
}
