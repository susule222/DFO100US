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
	"time"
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
			if pos+5+24 <= len(pkt.Payload) {
				gotMap := binary.LittleEndian.Uint16(pkt.Payload[pos+2 : pos+4])
				gotMode := pkt.Payload[pos+4]
				if gotMap < protocol.MaxPvPMapIndex && gotMode == protocol.PvPModeHiddenAPC {
					sawRoomNoti41 = true
				}
				seatOff := pos + 5
				for i := 1; i < 8; i++ {
					if act := binary.LittleEndian.Uint16(pkt.Payload[seatOff+i*3+1 : seatOff+i*3+3]); act != protocol.PvPEmptySeatActorID {
						t.Fatalf("NOTI 41 seat %d actorID=%#x want %#x", i, act, protocol.PvPEmptySeatActorID)
					}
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
			sawEnd = len(pkt.Payload) == 11+31+15 &&
				binary.LittleEndian.Uint32(pkt.Payload[11+2:11+6]) == 1 &&
				binary.LittleEndian.Uint32(pkt.Payload[11+19:11+23]) == 1 &&
				binary.LittleEndian.Uint32(pkt.Payload[11+23:11+27]) == 0
		case protocol.NotiPvPRecord:
			sawRec = binary.LittleEndian.Uint32(pkt.Payload[0:4]) == 1 &&
				binary.LittleEndian.Uint32(pkt.Payload[8:12]) == arenaWinPvPExp &&
				pkt.Payload[12] == 0 &&
				binary.LittleEndian.Uint32(pkt.Payload[13:17]) == 825 &&
				binary.LittleEndian.Uint32(pkt.Payload[17:21]) == protocol.PvPWarmUpGames
		case protocol.NotiEndPvPResult:
			sawResult = true
		}
	}
	if !sawEnd || !sawRec || !sawResult {
		t.Fatalf("expected end=%v rec(1W/%dExp/G0/825RP/PC%d)=%v result=%v", sawEnd, arenaWinPvPExp, protocol.PvPWarmUpGames, sawRec, sawResult)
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
	var sawAck57, sawSeat43, sawWait42, sawClose42 bool
	for _, pkt := range settleOut {
		switch {
		case pkt.Kind == 1 && pkt.ID == protocol.CmdEndPvPResult:
			sawAck57 = true
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPSeatState && len(pkt.Payload) == 8 && pkt.Payload[4] == 0 && pkt.Payload[5] == 0 && binary.LittleEndian.Uint16(pkt.Payload[6:8]) == protocol.PvPEmptySeatActorID:
			sawSeat43 = true
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomState && len(pkt.Payload) == 11:
			if pkt.Payload[2] == protocol.PvPRoomStateWaiting && pkt.Payload[3] == 0 {
				sawWait42 = true
			} else if pkt.Payload[2] == protocol.PvPRoomStateClosed {
				sawClose42 = true
			}
		}
	}
	if !sawAck57 || !sawSeat43 || sawWait42 || !sawClose42 || ws.arenaState().Room != nil {
		t.Fatalf("CMD 57 expected ACK57 + NOTI43(clear) + closed NOTI42 (no waiting NOTI42) and room cleared: ack57=%v seat43=%v wait42=%v close42=%v roomNil=%v",
			sawAck57, sawSeat43, sawWait42, sawClose42, ws.arenaState().Room == nil)
	}

	// 4. Second win promotes PvPExp to 5000 (Grade 1); subsequent loss resets WinStreak
	//    while keeping PlayCount >= PvPWarmUpGames (10) so the player never reverts to unranked.
	if _, err := ws.handleMakePvPRoom([]byte{1, 0, 0, 0, 2, 0}); err != nil {
		t.Fatalf("second CMD 50 failed: %v", err)
	}
	if _, err := ws.handleAPCPvPStart(startBuf); err != nil {
		t.Fatalf("second handleAPCPvPStart: %v", err)
	}
	win2Out, err := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("apc-win-2"), endBuf)
	if err != nil {
		t.Fatalf("second handleAPCPvPEnd: %v", err)
	}
	var promoted bool
	for _, pkt := range win2Out {
		if pkt.ID == protocol.NotiPvPRecord {
			promoted = binary.LittleEndian.Uint32(pkt.Payload[8:12]) == 5000 &&
				pkt.Payload[12] == 1 &&
				binary.LittleEndian.Uint32(pkt.Payload[17:21]) == protocol.PvPWarmUpGames
		}
	}
	if !promoted {
		t.Fatalf("expected second win to promote PvPExp=5000, Grade=1, PlayCount=%d", protocol.PvPWarmUpGames)
	}
	if _, err := ws.handleAPCPvPStart(startBuf); err != nil {
		t.Fatalf("third handleAPCPvPStart: %v", err)
	}
	lossBuf := []byte{protocol.APCPvPResultLossOrDraw, 0, 0, 1, 0x20, 0x03, 0, 0}
	lossOut, err := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("apc-loss-1"), lossBuf)
	if err != nil {
		t.Fatalf("third handleAPCPvPEnd (loss): %v", err)
	}
	var keptRanked bool
	for _, pkt := range lossOut {
		if pkt.ID == protocol.NotiPvPRecord {
			keptRanked = binary.LittleEndian.Uint32(pkt.Payload[17:21]) == protocol.PvPWarmUpGames &&
				pkt.Payload[12] == 1
		}
	}
	if !keptRanked || ws.loadArenaRecord().WinStreak != 0 {
		t.Fatalf("expected loss to reset WinStreak=0 while keeping PlayCount=%d and Grade=1 (keptRanked=%v rec=%+v)",
			protocol.PvPWarmUpGames, keptRanked, ws.loadArenaRecord())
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
	if got := binary.LittleEndian.Uint32(pkt.Payload[17:21]); got != protocol.PvPWarmUpGames {
		t.Fatalf("playCount=%d want %d", got, protocol.PvPWarmUpGames)
	}
	ws.saveArenaRecord(arenaRecordData{RP: 1050, Wins: 8, Losses: 5, PvPExp: 30000})
	ws.arena.Loaded = false
	if got := binary.LittleEndian.Uint32(ws.townPvPRecordPacket().Payload[17:21]); got != 13 {
		t.Fatalf("playCount(8W/5L)=%d want 13", got)
	}
	if g := computePvPGradeFromExp(0); g != 0 {
		t.Fatalf("grade(0)=%d want 0", g)
	}
	if g := computePvPGradeFromExp(6345000); g != 22 {
		t.Fatalf("grade(6345000)=%d want 22", g)
	}
}

func TestEntryBasicProbeSyncsPersistedPvPRank(t *testing.T) {
	ws, _ := setupTestArenaSession(t, 8, 1000)
	ws.saveArenaRecord(arenaRecordData{
		RP:        1080,
		Wins:      4,
		Losses:    2,
		WinStreak: 0,
		PvPExp:    15000,
	})
	raw, err := ws.characters.EntryBasicProbe(ws.role, [2]byte{1, 8})
	if err != nil {
		t.Fatalf("EntryBasicProbe: %v", err)
	}
	nameLen := len(ws.role.Name)
	eqStart := 138 + nameLen + 5
	eqCount := int(raw[eqStart])
	tailStart := eqStart + 1 + eqCount*31
	if got := raw[138+nameLen+3]; got != 2 {
		t.Fatalf("NOTI 2 PvPGrade=%d want 2", got)
	}
	if got := binary.LittleEndian.Uint32(raw[tailStart+8 : tailStart+12]); got != 1080 {
		t.Fatalf("NOTI 2 PvPRP=%d want 1080", got)
	}
	if got := binary.LittleEndian.Uint32(raw[tailStart+12 : tailStart+16]); got != protocol.PvPWarmUpGames {
		t.Fatalf("NOTI 2 PvPPlayCount=%d want %d", got, protocol.PvPWarmUpGames)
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

func TestArenaEntryPacketsEmitNoti1222BeforeNoti1223(t *testing.T) {
	ws, _ := setupFullArenaEnv(t, 8, 100, 0)

	pkts := ws.arenaEntryPackets()
	idx1221, idx1222, idx1223 := -1, -1, -1
	var raw1222 []byte
	for i, pkt := range pkts {
		switch pkt.ID {
		case protocol.NotiPvPSkillToggle:
			idx1221 = i
		case protocol.NotiPvPSkillBinary:
			idx1222 = i
			raw1222 = pkt.Payload
		case protocol.NotiPvPSkillProto:
			idx1223 = i
		}
	}
	if idx1221 < 0 || idx1222 < 0 || idx1223 < 0 {
		t.Fatalf("expected NOTI 1221, 1222, 1223 in arenaEntryPackets, got indices (%d, %d, %d)", idx1221, idx1222, idx1223)
	}
	if !(idx1221 < idx1222 && idx1222 < idx1223) {
		t.Fatalf("expected packet order 1221 < 1222 < 1223, got (%d, %d, %d)", idx1221, idx1222, idx1223)
	}
	if len(raw1222) < 10 {
		t.Fatalf("NOTI 1222 payload too short: %d", len(raw1222))
	}
	pos := 0
	for tree := 0; tree < 2; tree++ {
		if pos >= len(raw1222) {
			t.Fatalf("NOTI 1222 truncated at tree %d count", tree)
		}
		cnt := int(raw1222[pos])
		pos++
		if pos+cnt*4 > len(raw1222) {
			t.Fatalf("NOTI 1222 truncated at tree %d entries: pos=%d cnt=%d len=%d", tree, pos, cnt, len(raw1222))
		}
		pos += cnt * 4
	}
	if pos+8 != len(raw1222) {
		t.Fatalf("NOTI 1222 expected exact 8-byte SP/TP footer: pos=%d len=%d", pos, len(raw1222))
	}
}

func TestArenaMissionListProgressionRewardsAndReset(t *testing.T) {
	if !observedGameRequest(protocol.CmdPvPMissionUserData) {
		t.Fatalf("CmdPvPMissionUserData (%d) must be in observedGameRequest", protocol.CmdPvPMissionUserData)
	}
	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "1")
	ws, _ := setupTestArenaSession(t, 8, 1000)

	// 1. Entry pushes NOTI 323 with all 15 official missions (10 bytes each -> 1 + 150 = 151 bytes).
	entry := ws.arenaEntryPackets()
	var listPayload []byte
	for _, pkt := range entry {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPMissionList {
			listPayload = pkt.Payload
		}
	}
	if len(listPayload) != 1+15*10 || listPayload[0] != 15 {
		t.Fatalf("NOTI 323 expected 15 missions (151 bytes), got count=%d len=%d", func() int {
			if len(listPayload) == 0 {
				return -1
			}
			return int(listPayload[0])
		}(), len(listPayload))
	}

	// 2. Start Hidden APC match, report 700 damage via ackless CMD 1746, and win via CMD 1263.
	if _, err := ws.handleMakePvPRoom([]byte{1, 0, 0, 0, 2, 0}); err != nil {
		t.Fatalf("handleMakePvPRoom: %v", err)
	}
	startBuf := make([]byte, 13)
	binary.LittleEndian.PutUint32(startBuf[0:4], 1296)
	binary.LittleEndian.PutUint32(startBuf[9:13], 800)
	if _, err := ws.handleAPCPvPStart(startBuf); err != nil {
		t.Fatalf("handleAPCPvPStart: %v", err)
	}

	statBuf := make([]byte, 1+6)
	statBuf[0] = 1
	binary.LittleEndian.PutUint16(statBuf[1:3], protocol.PvPMissionStatAttackDamageSum)
	binary.LittleEndian.PutUint32(statBuf[3:7], 700)
	statOut, err := ws.handlePvPSimpleAckWithFrame(protocol.CmdPvPMissionUserData, statBuf, statBuf)
	if err != nil {
		t.Fatalf("CMD 1746 failed: %v", err)
	}
	var saw565OnStat, sawAckOnStat bool
	for _, pkt := range statOut {
		if pkt.Kind == 1 {
			sawAckOnStat = true
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiUpdatePvPMission {
			saw565OnStat = true
		}
	}
	if sawAckOnStat || !saw565OnStat {
		t.Fatalf("CMD 1746 must be ackless and emit NOTI 565: ack=%v noti565=%v", sawAckOnStat, saw565OnStat)
	}

	endBuf := []byte{protocol.APCPvPResultWin, 0, 80, 1, 0x20, 0x03, 0, 0}
	endOut, err := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("win-m1"), endBuf)
	if err != nil {
		t.Fatalf("handleAPCPvPEndWithFrame win1: %v", err)
	}
	var saw565OnEnd bool
	for _, pkt := range endOut {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiUpdatePvPMission {
			saw565OnEnd = true
		}
	}
	if !saw565OnEnd {
		t.Fatalf("expected NOTI 565 on Hidden APC match end")
	}

	rec := ws.loadArenaRecord()
	// Daily 100 (1/1) and 103 (700/700) completed and rewarded; Weekly 201 cascaded to 2/12; Weekly 200 = 3 (win stamps) + 100 + 170 = 273.
	if rec.MissionProgress[100] != 1 || !rec.MissionRewarded[100] {
		t.Fatalf("mission 100 expected 1/1 rewarded, got prog=%d rewarded=%v", rec.MissionProgress[100], rec.MissionRewarded[100])
	}
	if rec.MissionProgress[103] != 700 || !rec.MissionRewarded[103] {
		t.Fatalf("mission 103 expected 700/700 rewarded, got prog=%d rewarded=%v", rec.MissionProgress[103], rec.MissionRewarded[103])
	}
	if rec.MissionProgress[201] != 2 {
		t.Fatalf("weekly 201 (daily clears) expected 2, got %d", rec.MissionProgress[201])
	}
	if rec.MissionProgress[200] != 273 {
		t.Fatalf("weekly 200 (emblems) expected 273, got %d", rec.MissionProgress[200])
	}
	if rec.MissionProgress[202] != 1 || rec.MissionProgress[203] != 1 {
		t.Fatalf("weekly 202/203 expected 1/1, got %d/%d", rec.MissionProgress[202], rec.MissionProgress[203])
	}
	if rec.MissionProgress[300] != 1 || rec.MissionProgress[301] != 700 || rec.MissionProgress[302] != 1 {
		t.Fatalf("season 300/301/302 mismatch: %d/%d/%d", rec.MissionProgress[300], rec.MissionProgress[301], rec.MissionProgress[302])
	}

	// 3. Second win must not double-reward already completed Daily 100 or push 201 again for 100.
	_, _ = ws.handleAPCPvPStart(startBuf)
	_, _ = ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("win-m2"), endBuf)
	rec = ws.loadArenaRecord()
	if rec.MissionProgress[201] != 3 {
		t.Fatalf("second win should only complete Daily 102 (2/2), so weekly 201=3, got %d", rec.MissionProgress[201])
	}
	if rec.MissionProgress[102] != 2 || !rec.MissionRewarded[102] {
		t.Fatalf("daily 102 expected 2/2 rewarded, got prog=%d rewarded=%v", rec.MissionProgress[102], rec.MissionRewarded[102])
	}

	// 4. Daily rollover resets 100..103 while keeping Weekly 200..203 and Season 300..306.
	rec.MissionDay = "2020-01-01"
	ws.saveArenaRecord(rec)
	if !ensureArenaMissions(&rec, time.Now()) {
		t.Fatalf("expected ensureArenaMissions to reset daily missions")
	}
	if rec.MissionProgress[100] != 0 || rec.MissionRewarded[100] || rec.MissionProgress[103] != 0 {
		t.Fatalf("daily missions not reset: prog=%+v rewarded=%+v", rec.MissionProgress, rec.MissionRewarded)
	}
	if rec.MissionProgress[201] != 3 || rec.MissionProgress[300] != 2 {
		t.Fatalf("weekly/season missions must survive daily reset: 201=%d 300=%d", rec.MissionProgress[201], rec.MissionProgress[300])
	}

	// 5. Weekly rollover resets 200..203 while keeping Season 300..306.
	rec.MissionWeek = "2020-W01"
	if !ensureArenaMissions(&rec, time.Now()) {
		t.Fatalf("expected ensureArenaMissions to reset weekly missions")
	}
	if rec.MissionProgress[200] != 0 || rec.MissionProgress[201] != 0 {
		t.Fatalf("weekly missions not reset: %+v", rec.MissionProgress)
	}
	// Second win did not send CMD 1746, so fallback damage (+350) brings Season 301 to 700 + 350 = 1050.
	if rec.MissionProgress[300] != 2 || rec.MissionProgress[301] != 1050 {
		t.Fatalf("season missions must survive weekly reset: 300=%d 301=%d", rec.MissionProgress[300], rec.MissionProgress[301])
	}
}
