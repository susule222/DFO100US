package catalog

import (
	"fmt"
	"slices"
)

const (
	WisdomDungeonID       uint32 = 100000151
	WisdomDungeonWorldmap uint32 = 182
	WisdomDungeonQuest    uint16 = 12177
	WisdomNormalStone     uint32 = 10312874
	WisdomDungeonStart    uint32 = 100000221
	WisdomDungeonBoss     uint32 = 100000222
)

// WisdomAdmissionSpec is isolated historical replay data, not a claim that
// the current client interprets the archived two-integer cost row natively.
// Only the 4165 item from this revision is used in the isolated transaction.
type WisdomAdmissionSpec struct {
	source   string
	tickets  uint32
	fatigue  uint16
	minLevel byte
}

func (p WisdomAdmissionSpec) Source() string  { return p.source }
func (p WisdomAdmissionSpec) Tickets() uint32 { return p.tickets }
func (p WisdomAdmissionSpec) Fatigue() uint16 { return p.fatigue }
func (p WisdomAdmissionSpec) MinLevel() byte  { return p.minLevel }

func ParseHistoricalWisdomAdmission(d DungeonCatalog, world, detection ScriptRecord) (WisdomAdmissionSpec, error) {
	const source = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	roomHashes := map[uint32]string{
		WisdomDungeonStart: "566938aaf0f1c3c849b7cc18a8312d0ff5ab09f76eea971553bf061242d02ee3",
		WisdomDungeonBoss:  "3f972bfd031560177e1e68b5e622725a687069e50139d9c1e2a5fc7961848d03",
	}
	dgn := d.Dungeons[WisdomDungeonID]
	if d.Source.Checksum != source || len(d.Dungeons) != 1 || len(d.Maps) != 2 || dgn.ID != WisdomDungeonID ||
		dgn.Script.Path != "dungeon/kcontents3/hell/hell.dgn" || dgn.Script.SHA256 != "3347379017dbc6a8a8fdf9107f19193f50a3e173982210c8b6bd94344fe66c48" ||
		world.Path != "worldmap/airship_public.wdm" || world.SHA256 != "7a64968479ea78d50f2bb9f97e6f648be8fd5655095c87260cdc99f45f0089d1" ||
		detection.Path != "etc/detectionstone.etc" || detection.SHA256 != "045568fcbb9b285f46d3d3e70baeb52aa73fe0bab1df630534b9153c0db1a797" {
		return WisdomAdmissionSpec{}, fmt.Errorf("unexpected historical Wisdom admission sources")
	}
	want := GateNode{WisdomDungeonID, int32(WisdomDungeonQuest), "[is clear quest]"}
	nodes, err := gateNodes(world.Cells)
	if err != nil || !slices.Contains(nodes, want) {
		return WisdomAdmissionSpec{}, fmt.Errorf("missing Elrox Wisdom quest gate")
	}
	for _, node := range nodes {
		if node.Dungeon == WisdomDungeonID && node != want {
			return WisdomAdmissionSpec{}, fmt.Errorf("ambiguous Elrox Wisdom quest gate")
		}
	}
	for id, hash := range roomHashes {
		rec := d.Maps[id]
		if rec.SHA256 != hash || rec.Path != fmt.Sprintf("map/kcontents3/hell/%d.map", id) {
			return WisdomAdmissionSpec{}, fmt.Errorf("invalid Wisdom room %d", id)
		}
	}
	fees := sectionCells(dgn.Script.Cells, "[hell party required item count add]")
	fp, e1 := miniGameNum(dgn.Script.Cells, "use fatigue only start dungeon")
	minFP, e2 := miniGameNum(dgn.Script.Cells, "minimum enter fatigue")
	stone, e3 := miniGameNum(detection.Cells, "default guidance stone index")
	list, e4 := legacyInts(sectionCells(detection.Cells, "[guidance stone list]"))
	if len(fees) != 2 || fees[0].Type != 0 || fees[0].Value != -2 || fees[1].Type != 0 || fees[1].Value != 18 ||
		e1 != nil || e2 != nil || e3 != nil || e4 != nil || fp != 8 || minFP != 1 || stone != WisdomNormalStone ||
		!slices.Contains(list, WisdomTicketTemplate) || !slices.Contains(list, WisdomNormalStone) ||
		slices.Contains(list, WisdomStoneTemplate) || dgn.MinimumLevel != 96 || dgn.NoFatigue || dgn.Tutorial ||
		dgn.DungeonType != "guidance of wisdom" || len(dgn.Mazes) != 1 {
		return WisdomAdmissionSpec{}, fmt.Errorf("unsupported historical Wisdom fees or map")
	}
	m := dgn.Mazes[0]
	if m.Quest != 0 || m.Start != [2]byte{0, 0} || m.Boss != [2]byte{1, 0} || len(m.Pending) != 0 ||
		!slices.EqualFunc(m.Rooms, []DungeonRoom{{X: 0, Y: 0, Map: WisdomDungeonStart}, {X: 1, Y: 0, Map: WisdomDungeonBoss, Boss: true}},
			func(a, b DungeonRoom) bool {
				return a.X == b.X && a.Y == b.Y && a.Map == b.Map && a.Boss == b.Boss && len(a.LayeredMaps) == 0
			}) {
		return WisdomAdmissionSpec{}, fmt.Errorf("unverified historical Wisdom room layout")
	}
	return WisdomAdmissionSpec{source: source, tickets: uint32(fees[1].Value), fatigue: uint16(fp), minLevel: uint8(dgn.MinimumLevel)}, nil
}
