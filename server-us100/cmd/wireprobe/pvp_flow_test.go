package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func setupTestArenaSession(t *testing.T, chType uint32, startGold uint32) (*worldSession, *storage.Store) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "arena.db")
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: dbPath})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatalf("MigrateCharacterEvents: %v", err)
	}
	acctID, err := st.DevelopmentAccount(ctx, "arena-tester")
	if err != nil {
		t.Fatalf("DevelopmentAccount: %v", err)
	}
	const testChecksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	cat := catalog.WorldCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: testChecksum},
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(38, 1): {Town: 38, Area: 1, SeriaReturnWarp: true, Walkable: [][4]int32{{0, 0, 1000, 600}}},
			catalog.AreaKey(10, 0): {Town: 10, Area: 0, Walkable: [][4]int32{{127, 223, 890, 136}}},
			catalog.AreaKey(10, 1): {Town: 10, Area: 1, Walkable: [][4]int32{{259, 346, 1100, 134}}},
		},
	}
	worldSvc := &world.Service{Store: st, Catalog: cat}
	baseState, _ := json.Marshal(character.State{Level: 100, Advancement: 1})
	baseState, _ = inventory.SaveBag(baseState, inventory.Bag{Version: "ordinary-bag-v1", Gold: startGold})
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "ArenaFighter",
		Profession:    0,
		ConfigVersion: testChecksum,
		State:         baseState,
	}, 10)
	if err != nil {
		t.Fatalf("CreateCharacter: %v", err)
	}
	ws := &worldSession{
		service:     worldSvc,
		characters:  &character.Service{Store: st},
		account:     acctID,
		channelType: chType,
	}
	spawn := storage.WorldPosition{Town: 38, Area: 1, X: 500, Y: 300}
	if err := ws.enter(role, spawn); err != nil {
		t.Fatalf("ws.enter: %v", err)
	}
	return ws, st
}

func TestArenaChannelEphemeralTown10AndRecovery(t *testing.T) {
	ws, st := setupTestArenaSession(t, 8, 10000)
	if ws.state.Position.Town != 10 || ws.state.Position.Area != 1 {
		t.Fatalf("expected Arena spawn in Town 10 Area 1, got %+v", ws.state.Position)
	}
	if ws.state.Position.X != 809 || ws.state.Position.Y != 413 {
		t.Fatalf("expected center of walkable rect (809,413), got (%d,%d)", ws.state.Position.X, ws.state.Position.Y)
	}
	// Normal channel must still see Town 38 persisted (never clobbered by Arena entry).
	wsNormal, err := st.LoadWorld(context.Background(), ws.account, ws.role.ID, storage.WorldPosition{Town: 38, Area: 1, X: 500, Y: 300}, ws.role.ConfigVersion)
	if err != nil {
		t.Fatalf("store.LoadWorld: %v", err)
	}
	if wsNormal.Position.Town != 38 {
		t.Fatalf("Arena entry clobbered persisted town: got %d want 38", wsNormal.Position.Town)
	}
}

func TestArenaEntryPacketsRespectSwindlerGuard(t *testing.T) {
	ws, _ := setupTestArenaSession(t, 8, 10000)

	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "0")
	pktsDisabled := ws.arenaEntryPackets()
	var sawRecord, sawCounts, sawAPCDisabled bool
	for _, pkt := range pktsDisabled {
		switch pkt.ID {
		case protocol.NotiPvPRecord:
			sawRecord = len(pkt.Payload) == 21
		case protocol.NotiIntegrateMatchingUserCount:
			sawCounts = len(pkt.Payload) >= 5
		case protocol.NotiAPCMatchingData:
			sawAPCDisabled = len(pkt.Payload) == 5 && pkt.Payload[4] == 0
		}
	}
	if !sawRecord || !sawCounts || !sawAPCDisabled {
		t.Fatalf("disabled: expected record=%v counts=%v apc(disabled)=%v", sawRecord, sawCounts, sawAPCDisabled)
	}

	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "1")
	pktsEnabled := ws.arenaEntryPackets()
	var sawAPCEnabled bool
	for _, pkt := range pktsEnabled {
		if pkt.ID == protocol.NotiAPCMatchingData {
			sawAPCEnabled = len(pkt.Payload) == 5 && pkt.Payload[4] == 1
		}
	}
	if !sawAPCEnabled {
		t.Fatalf("enabled: expected apc(enabled)=true")
	}
}

func TestArenaAIDuelLifecycleAndRewards(t *testing.T) {
	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "1")
	ws, st := setupTestArenaSession(t, 8, 1000)

	// 1. Integrated matching (CMD 512) acknowledges queue with ACK 512 + NOTI 492(1)
	// and MUST NOT emit unsolicited NOTI 41 (which softlocks DFO.exe in State 4).
	matchOut, err := ws.handleRequestIntegratedMatching([]byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil {
		t.Fatalf("handleRequestIntegratedMatching: %v", err)
	}
	var sawAck512, sawNoti492, sawNoti41 bool
	for _, pkt := range matchOut {
		if pkt.Kind == 1 && pkt.ID == protocol.CmdRequestIntegratedMatching && pkt.Payload[0] == 1 {
			sawAck512 = true
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiIntegrateMatchingState && len(pkt.Payload) == 1 && pkt.Payload[0] == 1 {
			sawNoti492 = true
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomInfo {
			sawNoti41 = true
		}
	}
	if !sawAck512 || !sawNoti492 || sawNoti41 {
		t.Fatalf("CMD 512 expected ACK 512 + NOTI 492(1) without NOTI 41: ack=%v noti492=%v noti41=%v", sawAck512, sawNoti492, sawNoti41)
	}

	// 1b. Native TriggerHiddenAPC CMD 50 (RoomType=2, MapIndex=0) creates HiddenAPC room (mode 9) with a randomized valid MapIndex (< MaxPvPMapIndex).
	hiddenReq := []byte{1, 0, 0, 0, 2, 0}
	makeOut, err := ws.handleMakePvPRoom(hiddenReq)
	if err != nil {
		t.Fatalf("handleMakePvPRoom(HiddenAPC): %v", err)
	}
	var sawAck50, sawRoomNoti41 bool
	for _, pkt := range makeOut {
		if pkt.Kind == 1 && pkt.ID == protocol.CmdMakePvPRoom && pkt.Payload[0] == 1 {
			sawAck50 = true
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomInfo && len(pkt.Payload) >= 13 {
			// Header: u16 count + u16 roomID + u8 useDefault + [u32 nameLen + name] + u8 maxUsers + u8 state + u16 mapIdx + u8 mode
			pos := 5
			if pkt.Payload[4] == 0 {
				nameLen := int(binary.LittleEndian.Uint32(pkt.Payload[5:9]))
				pos = 9 + nameLen
			}
			if pos+5 <= len(pkt.Payload) {
				gotMap := binary.LittleEndian.Uint16(pkt.Payload[pos+2 : pos+4])
				gotMode := pkt.Payload[pos+4]
				if gotMap < protocol.MaxPvPMapIndex && gotMode == protocol.PvPModeHiddenAPC {
					sawRoomNoti41 = true
				}
			}
		}
	}
	if !sawAck50 || !sawRoomNoti41 {
		t.Fatalf("CMD 50 HiddenAPC expected ACK 50 + NOTI 41(map<%d,mode=9): ack=%v noti41=%v", protocol.MaxPvPMapIndex, sawAck50, sawRoomNoti41)
	}

	// 2. Start & Win Hidden APC AI Duel.
	startBuf := make([]byte, 13)
	binary.LittleEndian.PutUint32(startBuf[0:4], 1296)
	binary.LittleEndian.PutUint32(startBuf[9:13], 800)
	if _, err := ws.handleAPCPvPStart(startBuf); err != nil {
		t.Fatalf("handleAPCPvPStart: %v", err)
	}
	endBuf := []byte{protocol.APCPvPResultWin, 0, 80, 1, 0x20, 0x03, 0, 0} // player win (body[0]=1), apcRP=800
	endOut, err := ws.handleAPCPvPEnd(protocol.CmdAPCPvPDie, endBuf)
	if err != nil {
		t.Fatalf("handleAPCPvPEnd: %v", err)
	}
	var sawEnd, sawRec, sawResult bool
	for _, pkt := range endOut {
		switch pkt.ID {
		case protocol.NotiEndPvP:
			sawEnd = len(pkt.Payload) == 11+31+15
		case protocol.NotiPvPRecord:
			sawRec = binary.LittleEndian.Uint32(pkt.Payload[0:4]) == 1 &&
				binary.LittleEndian.Uint32(pkt.Payload[8:12]) == 120 &&
				pkt.Payload[12] == 0 &&
				binary.LittleEndian.Uint32(pkt.Payload[13:17]) == 825
		case protocol.NotiEndPvPResult:
			sawResult = true
		}
	}
	if !sawEnd || !sawRec || !sawResult {
		t.Fatalf("expected end=%v rec(1W/120Exp/G0/825RP)=%v result=%v", sawEnd, sawRec, sawResult)
	}

	// Confirm reward gold persisted in character bag.
	role, err := st.LiveCharacter(ws.account, ws.role.ID)
	if err != nil {
		t.Fatalf("st.LiveCharacter: %v", err)
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	if bag.Gold != 1000+arenaWinGold {
		t.Fatalf("gold mismatch: got %d want %d", bag.Gold, 1000+arenaWinGold)
	}

	// 3. CMD 57 completes settlement and returns Hidden APC 1v1 player to Arena Town 10.
	settleOut, err := ws.handlePvPSimpleAck(protocol.CmdEndPvPResult, nil)
	if err != nil {
		t.Fatalf("handlePvPSimpleAck(CmdEndPvPResult): %v", err)
	}
	var sawWait42, sawClose42 bool
	for _, pkt := range settleOut {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomState && len(pkt.Payload) == 11 {
			if pkt.Payload[2] == protocol.PvPRoomStateWaiting && pkt.Payload[3] == 0 {
				sawWait42 = true
			} else if pkt.Payload[2] == protocol.PvPRoomStateClosed {
				sawClose42 = true
			}
		}
	}
	if !sawWait42 || !sawClose42 || ws.arenaState().Room != nil {
		t.Fatalf("CMD 57 expected waiting+closed NOTI 42 and room cleared: wait42=%v close42=%v roomNil=%v", sawWait42, sawClose42, ws.arenaState().Room == nil)
	}
}

func TestTownPvPRecordPacketAndGradeCurve(t *testing.T) {
	ws, _ := setupTestArenaSession(t, 38, 0)
	ws.saveArenaRecord(arenaRecordData{
		RP:        950,
		Wins:      4,
		Losses:    2,
		WinStreak: 3,
		PvPExp:    15000,
		Grade:     15, // stale legacy grade must be normalized by loadArenaRecord
	})
	ws.arena.Loaded = false

	pkt := ws.townPvPRecordPacket()
	if pkt.Kind != 0 || pkt.ID != protocol.NotiPvPRecord || len(pkt.Payload) != 21 {
		t.Fatalf("unexpected townPvPRecordPacket: %+v", pkt)
	}
	if got := binary.LittleEndian.Uint32(pkt.Payload[0:4]); got != 4 {
		t.Fatalf("wins=%d want 4", got)
	}
	if got := binary.LittleEndian.Uint32(pkt.Payload[4:8]); got != 2 {
		t.Fatalf("losses=%d want 2", got)
	}
	if got := binary.LittleEndian.Uint32(pkt.Payload[8:12]); got != 15000 {
		t.Fatalf("pvpExp=%d want 15000", got)
	}
	if got := pkt.Payload[12]; got != 2 {
		t.Fatalf("grade=%d want 2", got)
	}
	if got := binary.LittleEndian.Uint32(pkt.Payload[13:17]); got != 950 {
		t.Fatalf("rp=%d want 950", got)
	}
	if got := binary.LittleEndian.Uint32(pkt.Payload[17:21]); got != 3 {
		t.Fatalf("winStreak=%d want 3", got)
	}
	if g := computePvPGradeFromExp(0); g != 0 {
		t.Fatalf("grade(0)=%d want 0", g)
	}
	if g := computePvPGradeFromExp(6345000); g != 22 {
		t.Fatalf("grade(6345000)=%d want 22", g)
	}
}

func TestArenaRandomMapAndTierRP(t *testing.T) {
	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "1")
	cases := [][2]uint32{
		{600, 600},
		{700, 701},
		{800, 801},
		{900, 901},
		{1200, 1200},
	}
	for _, tc := range cases {
		if got := arenaAPCTierRP(tc[0]); got != tc[1] {
			t.Fatalf("arenaAPCTierRP(%d)=%d want %d", tc[0], got, tc[1])
		}
	}

	ws, _ := setupTestArenaSession(t, 8, 1000)
	extractMap := func(pkts []outboundPacket) uint16 {
		for _, pkt := range pkts {
			if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomInfo && len(pkt.Payload) >= 13 {
				pos := 5
				if pkt.Payload[4] == 0 {
					nameLen := int(binary.LittleEndian.Uint32(pkt.Payload[5:9]))
					pos = 9 + nameLen
				}
				if pos+5 <= len(pkt.Payload) {
					return binary.LittleEndian.Uint16(pkt.Payload[pos+2 : pos+4])
				}
			}
		}
		t.Fatalf("NOTI 41 missing from %+v", pkts)
		return 0
	}

	hiddenReq := []byte{1, 0, 0, 0, 2, 0}
	seen := map[uint16]bool{}
	var prev uint16
	for i := 0; i < 16; i++ {
		out, err := ws.handleMakePvPRoom(hiddenReq)
		if err != nil {
			t.Fatalf("iter %d handleMakePvPRoom(HiddenAPC): %v", i, err)
		}
		m := extractMap(out)
		if m >= protocol.MaxPvPMapIndex {
			t.Fatalf("iter %d map=%d >= MaxPvPMapIndex(%d)", i, m, protocol.MaxPvPMapIndex)
		}
		if i > 0 && m == prev {
			t.Fatalf("iter %d repeated immediately preceding map %d", i, m)
		}
		seen[m] = true
		prev = m
	}
	if len(seen) < 2 {
		t.Fatalf("expected at least 2 distinct maps across 16 matches, got %v", seen)
	}

	// Free PvP (RoomType=0, MapIndex=0) must preserve MapIndex=0.
	freeReq := []byte{1, 0, 0, 0, 0, 0}
	freeOut, err := ws.handleMakePvPRoom(freeReq)
	if err != nil {
		t.Fatalf("handleMakePvPRoom(Free): %v", err)
	}
	if got := extractMap(freeOut); got != 0 {
		t.Fatalf("Free PvP MapIndex=%d want 0", got)
	}
}
