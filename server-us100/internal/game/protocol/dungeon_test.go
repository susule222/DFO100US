package protocol

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestDecodeMoveDungeonRoom(t *testing.T) {
	// First verified CMD45 from the 100US Mirkwood east exit.
	const capture = "0101eb030000c4000000003d900e00000000000000000000000000000000000000000000" +
		"00000000000000000000000000000000000000000000000000b2009c000000eb030000c4" +
		"000000000000000000000000000000000000000000000000000000000000000000000000" +
		"000000000000000000000000000000000000000000000002000000000000000000000000"
	body, err := hex.DecodeString(capture)
	if err != nil {
		t.Fatal(err)
	}
	legacy := make([]byte, 160)
	legacy[0], legacy[1] = 1, 1
	for _, p := range [][]byte{body, legacy} {
		if xy, err := DecodeMoveDungeonRoom(p); err != nil || xy != [2]byte{1, 1} {
			t.Fatalf("move with %d bytes: xy=%v err=%v", len(p), xy, err)
		}
		if req, err := DecodeMoveDungeonRoomRequest(p); err != nil || req.Target != [2]byte{1, 1} || req.Layered {
			t.Fatalf("DecodeMoveDungeonRoomRequest(%d bytes p[10]=0) = %+v err=%v", len(p), req, err)
		}
	}
	layered := append([]byte(nil), body...)
	layered[10] = 1
	if req, err := DecodeMoveDungeonRoomRequest(layered); err != nil || req.Target != [2]byte{1, 1} || !req.Layered {
		t.Fatalf("DecodeMoveDungeonRoomRequest(p[10]=1) = %+v err=%v", req, err)
	}
	if pkt, err := StartMapUS100(StartMapState{Position: [2]byte{1, 0}, LayerMode: 1, Map: 70172}); err != nil || len(pkt) < 3 || pkt[2] != 1 {
		t.Fatalf("StartMapUS100(LayerMode=1) failed: len=%d p[2]=%v err=%v", len(pkt), pkt[2], err)
	}
	if _, err := StartMapUS100(StartMapState{Position: [2]byte{1, 0}, LayerMode: 3, Map: 70172}); err == nil {
		t.Fatalf("StartMapUS100(LayerMode=3) unexpectedly succeeded")
	}
	body[10] = 2
	legacy[155] = 1
	for _, p := range [][]byte{body, legacy, make([]byte, 143), make([]byte, 145)} {
		if _, err := DecodeMoveDungeonRoom(p); err == nil {
			t.Fatalf("accepted invalid %d-byte room move", len(p))
		}
	}
}

func TestDungeonGateNativeCursor(t *testing.T) {
	b, e := os.ReadFile("testdata/native_dungeon_gate_cursor.json")
	if e != nil {
		t.Fatal(e)
	}
	var native struct {
		Payload  string                       `json:"payload_hex"`
		Consumed int                          `json:"consumed"`
		Reads    []struct{ Offset, Size int } `json:"reads"`
	}
	if e = json.Unmarshal(b, &native); e != nil {
		t.Fatal(e)
	}
	want, e := hex.DecodeString(native.Payload)
	if e != nil {
		t.Fatal(e)
	}
	got := EnterDungeonSelection()
	if !bytes.Equal(got, want) || len(got) != native.Consumed {
		t.Fatalf("native cursor mismatch: %x", got)
	}
	for _, p := range [][]byte{nil, make([]byte, 7), make([]byte, 9), {0, 0, 0, 0, 1, 0, 0, 0}} {
		if _, e = DecodeDungeonGate(p); e == nil {
			t.Fatalf("accepted invalid gate %x", p)
		}
	}
	if id, e := DecodeDungeonGate(make([]byte, 8)); e != nil || id != 0 {
		t.Fatalf("live19 gate: %d %v", id, e)
	}
}

func TestEnterDungeonSelectionDirect(t *testing.T) {
	base := EnterDungeonSelection()
	direct := EnterDungeonSelectionDirect()
	if len(direct) != 36 {
		t.Fatalf("EnterDungeonSelectionDirect len = %d, want 36", len(direct))
	}
	if direct[0] != 1 {
		t.Fatalf("EnterDungeonSelectionDirect[0] = %d, want 1", direct[0])
	}
	for i := 1; i < len(direct); i++ {
		if direct[i] != 0 {
			t.Fatalf("EnterDungeonSelectionDirect[%d] = %d, want 0", i, direct[i])
		}
	}
	if base[0] != 0 {
		t.Fatalf("EnterDungeonSelection mutated: base[0] = %d", base[0])
	}
}

func TestStartMapUS100RoomInitialisation(t *testing.T) {
	s := StartMapState{Position: [2]byte{0, 1}, Seed: 12345, Map: 76121}
	const header = "000100393000000000010000000159290100"
	const trailer = "00000000"
	// The flag at offset 13 selects a map and a counted list. The native
	// loop at 0x1434e2d50..30ce skips all 25 row bytes when the count is zero.
	body, err := StartMapUS100(s)
	if err != nil || hex.EncodeToString(body) != header+"00"+trailer {
		t.Fatalf("empty room: %x, %v", body, err)
	}
	s.Monsters = []DungeonMonster{
		{SourceIndex: 7, Entity: 0x1002, Template: 0x12345678, Level: 3, Rank: 1, Team: 100},
		{SourceIndex: 9, Entity: 0x1003, Template: 0x22334455, Level: 5, Team: 0},
	}
	const first = "0000000000" + "07000000" + "0210" + "78563412" + "03010000ff" + "64000000" + "00"
	const second = "0000000000" + "09000000" + "0310" + "55443322" + "05000000ff" + "00000000" + "00"
	body, err = StartMapUS100(s)
	if err != nil || hex.EncodeToString(body) != header+"02"+first+second+trailer {
		t.Fatalf("populated room: %x, %v", body, err)
	}
	s.Monsters[1].Entity = s.Monsters[0].Entity
	if _, err := StartMapUS100(s); err == nil {
		t.Fatal("accepted duplicate monster entities")
	}
	if _, err := StartMapUS100(StartMapState{Map: 0}); err == nil {
		t.Fatal("accepted an empty map")
	}
}

func TestDungeonEntryNativeCursors(t *testing.T) {
	// start_map keeps its byte-exact comparison: that encoder is untouched.
	start, e := StartMap(StartMapState{Position: [2]byte{0, 1}, Seed: 12345, Map: 76121, Monsters: []DungeonMonster{{Entity: 1, SourceIndex: 0, Level: 3, Rank: 3, Team: 100, Template: 109014870}}})
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile("testdata/native_start_map_cursor.json")
	if e != nil {
		t.Fatal(e)
	}
	var native struct {
		Payload  string `json:"payload_hex"`
		Consumed int    `json:"consumed"`
	}
	if e = json.Unmarshal(b, &native); e != nil {
		t.Fatal(e)
	}
	want, e := hex.DecodeString(native.Payload)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(start, want) || len(start) != native.Consumed {
		t.Fatalf("start_map cursor mismatch\ngot %x\nwant%x", start, want)
	}

	if got := DungeonSelectAckUS100(); !bytes.Equal(got, []byte{1}) {
		t.Fatalf("CMD16 success: got %x, want 01", got)
	}
	info := DungeonInfo(DungeonInfoState{ID: 3, Maze: 1, Boss: [2]byte{3, 0}})
	cursor, e := os.ReadFile("testdata/native_dungeon_info_cursor.json")
	if e != nil {
		t.Fatal(e)
	}
	var chain struct {
		Payload  string                       `json:"payload_hex"`
		Consumed int                          `json:"consumed"`
		Reads    []struct{ Offset, Size int } `json:"reads"`
	}
	if e = json.Unmarshal(cursor, &chain); e != nil {
		t.Fatal(e)
	}
	want, e = hex.DecodeString(chain.Payload)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(info, want) {
		t.Fatalf("US100 NOTI28: got %x, want %x", info, want)
	}
	offset := 0
	for _, read := range chain.Reads {
		if read.Offset != offset {
			t.Fatalf("US100 NOTI28 cursor: got offset %d, want %d", read.Offset, offset)
		}
		offset += read.Size
	}
	if offset != chain.Consumed || offset != len(info) {
		t.Fatalf("US100 NOTI28 cursor ends at %d, fixture %d, encoded %d", offset, chain.Consumed, len(info))
	}

	live, _ := hex.DecodeString("030000000000000000ffff0000000000490c0000000000000000000000000000")
	r, e := DecodeDungeonSelection(live)
	if e != nil || r.ID != 3 || r.Difficulty != 0 || r.Extra16 != 0xffff {
		t.Fatalf("live20 selection: %+v %v", r, e)
	}
	live[31] = 1
	if _, e = DecodeDungeonSelection(live); e == nil {
		t.Fatal("accepted nonzero padding")
	}
	// Stage3 live bodies (90 US reference: flow-dungeon_enter.parse_0010_plain
	// evidence). 17 bytes, extra16 = 0xffff, and the helper byte is 0x00 on the
	// ordinary pages and 0x01 on the special one.
	for _, c := range []struct {
		hex        string
		id         uint32
		difficulty byte
		sso        byte
	}{
		{"900000000000000000ffff000000000000", 0x90, 0, 0x00},
		{"881300000000000001ffff000000000000", 5000, 0, 0x01},
		{"d90700000100000000ffff000000000000", 2009, 1, 0x00},
	} {
		body, e := hex.DecodeString(c.hex)
		if e != nil {
			t.Fatal(e)
		}
		if len(body) != 17 {
			t.Fatalf("stage3 fixture %s is %d bytes, not 17", c.hex, len(body))
		}
		got, e := DecodeDungeonSelection(body)
		if e != nil {
			t.Fatalf("stage3 %s: %v", c.hex, e)
		}
		if got.ID != c.id || got.Difficulty != c.difficulty || got.SSO != c.sso || got.Extra16 != 0xffff {
			t.Fatalf("stage3 %s decoded %+v", c.hex, got)
		}
	}
}

func TestSourceTeamsReachNativeSpawnReader(t *testing.T) {
	p, e := StartMap(StartMapState{Position: [2]byte{0, 1}, Seed: 12345, Map: 76121, Monsters: []DungeonMonster{
		{Entity: 1, SourceIndex: 0, Level: 3, Rank: 3, Team: 100, Template: 109014870},
		{Entity: 2, SourceIndex: 1, Level: 3, Team: 0, Template: 109014870, NonCombat: true},
	}})
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile("testdata/native_start_map_teams.json")
	if e != nil {
		t.Fatal(e)
	}
	var native struct {
		Payload  string `json:"payload_hex"`
		Consumed int    `json:"consumed"`
		Spawns   []struct{ Team uint32 }
	}
	if e = json.Unmarshal(b, &native); e != nil {
		t.Fatal(e)
	}
	want, e := hex.DecodeString(native.Payload)
	if e != nil || !bytes.Equal(p, want) || len(p) != native.Consumed || len(native.Spawns) != 2 || native.Spawns[0].Team != 100 || native.Spawns[1].Team != 0 {
		t.Fatal("source teams do not match native reader")
	}
}

func TestDungeonDailyEnterCount(t *testing.T) {
	if NotiDungeonDailyEnterCount != 537 {
		t.Fatalf("unexpected opcode: %d", NotiDungeonDailyEnterCount)
	}
	if got := hex.EncodeToString(DungeonDailyEnterCount(4000, 1, 1)); got != "a00f00000101" {
		t.Fatalf("4000 (1,1): got %s, want a00f00000101", got)
	}
	if got := hex.EncodeToString(DungeonDailyEnterCount(4000, 0, 0)); got != "a00f00000000" {
		t.Fatalf("4000 (0,0): got %s, want a00f00000000", got)
	}
}

func TestStartMapUS100CanPassAndEventSourceIndex(t *testing.T) {
	s := StartMapState{
		Position: [2]byte{0, 1},
		Seed:     12345,
		Map:      91461,
		Monsters: []DungeonMonster{
			{SourceIndex: 0, Entity: 0x1000, Template: 0x12345678, Level: 45, Rank: 0, Team: 100, CanPass: false},
			{SourceIndex: 10000, Entity: 0x1001, Template: 500000292, Level: 45, Rank: 0, Team: 0, NonCombat: true, CanPass: true},
		},
	}
	body, err := StartMapUS100(s)
	if err != nil {
		t.Fatalf("StartMapUS100 error: %v", err)
	}
	const wantHeader = "000100393000000000010000000145650100" + "02"
	const row0 = "0000000000" + "00000000" + "0010" + "78563412" + "2d000000ff" + "64000000" + "00"
	const row1 = "0000000000" + "10270000" + "0110" + "2466cd1d" + "2d000000ff" + "00000000" + "01"
	const wantTrailer = "00000000"
	if got := hex.EncodeToString(body); got != wantHeader+row0+row1+wantTrailer {
		t.Fatalf("StartMapUS100 CanPass/EventSource mismatch\ngot:  %s\nwant: %s", got, wantHeader+row0+row1+wantTrailer)
	}
}

func TestDungeonInfoEventObjects(t *testing.T) {
	empty := DungeonInfo(DungeonInfoState{ID: 36, Difficulty: 0, Maze: 1, Boss: [2]byte{3, 1}})
	if len(empty) != 41 {
		t.Fatalf("empty EventObjects len = %d, want 41", len(empty))
	}
	if empty[29] != 0 {
		t.Fatalf("empty EventObjects count = %d, want 0", empty[29])
	}

	withEmber := DungeonInfo(DungeonInfoState{
		ID:           36,
		Difficulty:   0,
		Maze:         1,
		Boss:         [2]byte{3, 1},
		EventObjects: []DungeonEventObject{{ObjectIndex: 500000292, Room: [2]byte{0, 1}}},
	})
	if len(withEmber) != 47 {
		t.Fatalf("single EventObject len = %d, want 47", len(withEmber))
	}
	if !bytes.Equal(withEmber[:29], empty[:29]) {
		t.Fatalf("prefix bytes 0..28 differ when EventObjects present")
	}
	if withEmber[29] != 1 {
		t.Fatalf("EventObjects count = %d, want 1", withEmber[29])
	}
	if got := hex.EncodeToString(withEmber[30:36]); got != "2466cd1d0001" {
		t.Fatalf("EventObject entry = %s, want 2466cd1d0001", got)
	}
	for i := 36; i < 47; i++ {
		if withEmber[i] != 0 {
			t.Fatalf("trailing byte %d = %#x, want 0", i, withEmber[i])
		}
	}
}

func TestStartMapUS100ArbitraryTeams(t *testing.T) {
	body, err := StartMapUS100(StartMapState{
		Position: [2]byte{1, 1},
		Seed:     12345,
		Map:      70094,
		Monsters: []DungeonMonster{
			{SourceIndex: 0, Entity: 0x1000, Template: 63515, Level: 39, Rank: 0, Team: 120},
			{SourceIndex: 1, Entity: 0x1001, Template: 68002, Level: 39, Rank: 0, Team: 130},
		},
	})
	if err != nil {
		t.Fatalf("StartMapUS100 with Team 120/130 failed: %v", err)
	}
	// Header 18 bytes + count (1) + 2*25 bytes + trailer 4 bytes = 73 bytes.
	if len(body) != 73 {
		t.Fatalf("StartMapUS100 len = %d, want 73", len(body))
	}
	// Row 0 Team at offset 19 + 20 = 39..43 -> 120 (0x78000000).
	// Row 1 Team at offset 19 + 25 + 20 = 64..68 -> 130 (0x82000000).
	if got := hex.EncodeToString(body[39:43]); got != "78000000" {
		t.Fatalf("row 0 team bytes = %s, want 78000000", got)
	}
	if got := hex.EncodeToString(body[64:68]); got != "82000000" {
		t.Fatalf("row 1 team bytes = %s, want 82000000", got)
	}
}

func TestDungeonSelectRefusedUS100(t *testing.T) {
	got := DungeonSelectRefused(DungeonSelectErrFatigue, 0)
	want := []byte{0x00, 0x16, 0x00, 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("DungeonSelectRefused(fatigue, 0) = %x, want %x", got, want)
	}
	daily := DungeonSelectRefused(DungeonSelectErrDailyLimit, 2)
	wantDaily := []byte{0x00, 0xf6, 0x00, 0x02}
	if !bytes.Equal(daily, wantDaily) {
		t.Fatalf("DungeonSelectRefused(daily, 2) = %x, want %x", daily, wantDaily)
	}
}

func TestStartMapUS100SpecialPassiveObjectAttachment(t *testing.T) {
	body, err := StartMapUS100(StartMapState{
		Position:  [2]byte{1, 2},
		LayerMode: 1,
		Seed:      0x8d2280b5,
		Map:       76384,
		Monsters: []DungeonMonster{
			{SourceIndex: 0, Entity: 0x101a, Template: 1, Level: 50, Rank: 0, Team: 100},
			{SourceIndex: 0, Entity: 0x101b, Template: 56716, Level: 49, Rank: 0, Team: 100, SpecialPassiveObject: true, SpecialPassiveObjectIndex: 0},
			{SourceIndex: 0, Entity: 0x101c, Template: 56717, Level: 50, Rank: 0, Team: 100, SpecialPassiveObject: true, SpecialPassiveObjectIndex: 2},
		},
	})
	if err != nil {
		t.Fatalf("StartMapUS100 failed: %v", err)
	}
	// Header: 18 bytes + 1 byte monster count (3) + 3*25 bytes + 4 bytes trailer = 98 bytes.
	if len(body) != 98 {
		t.Fatalf("StartMapUS100 len = %d, want 98", len(body))
	}
	// Each US100 monster row is 25 bytes; [level, rank, extra, spoFlag, spoIndex] sit at bytes 15..19.
	if got := body[19+15 : 19+20]; !bytes.Equal(got, []byte{50, 0, 0, 0, 0xff}) {
		t.Fatalf("row 0 flags = %x, want 32000000ff", got)
	}
	if got := body[19+25+15 : 19+25+20]; !bytes.Equal(got, []byte{49, 0, 0, 1, 0x00}) {
		t.Fatalf("row 1 SPO flags = %x, want 3100000100", got)
	}
	if got := body[19+50+15 : 19+50+20]; !bytes.Equal(got, []byte{50, 0, 0, 1, 0x02}) {
		t.Fatalf("row 2 SPO flags = %x, want 3200000102", got)
	}
}

func TestStartMapUS100LayerReturnRevisitLayout(t *testing.T) {
	body, err := StartMapUS100(StartMapState{
		Position:  [2]byte{3, 2},
		LayerMode: 2,
		Revisit:   true,
		Seed:      0x11223344,
		Map:       53654,
	})
	if err != nil {
		t.Fatalf("StartMapUS100 revisit failed: %v", err)
	}
	want := []byte{
		3, 2, 2,
		0x44, 0x33, 0x22, 0x11,
		0, 0,
		1, 0, 0, 0,
		0, 0, 0,
	}
	if !bytes.Equal(body, want) {
		t.Fatalf("StartMapUS100 revisit = %x (len=%d), want %x (len=%d)", body, len(body), want, len(want))
	}
}
