package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func setupFullArenaEnv(t *testing.T, chType uint32, level byte, gold uint32) (*worldSession, *storage.Store) {
	t.Helper()
	ws, st := setupTestArenaSession(t, chType, gold)
	ws.role.WireID = 1001
	ws.level = level

	charsCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatalf("load loot: %v", err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatalf("load bag rules: %v", err)
	}
	cs, err := character.New(st, charsCat, character.Rules{MaxCharacters: 20, InitialLevel: 1})
	if err != nil {
		t.Fatalf("character.New: %v", err)
	}
	learn, err := character.LoadLearningCatalog("../../configs/us100/skills.generated.json", charsCat.Source.Checksum)
	if err != nil {
		t.Fatalf("LoadLearningCatalog: %v", err)
	}
	cs.Learning = learn
	ws.characters = cs
	ws.loot = &loot.Service{Store: st, Catalog: lootCat, BagRules: bagRules}

	// Update persisted character level + config version so skill & shop commits match.
	ctx := context.Background()
	prof := charsCat.Professions[0]
	var csState character.State
	_ = json.Unmarshal(ws.role.State, &csState)
	csState.Level = level
	csState.SkillPoints[0] = 5000
	csState.TechniquePoints[0] = 20
	csState.SourcePath = prof.Path
	csState.SourceSHA256 = prof.RawSHA256
	bag, _ := inventory.ReadBag(ws.role.State)
	raw, _ := json.Marshal(csState)
	raw, _ = inventory.SaveBag(raw, bag)
	saved, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     ws.account,
		Name:          "ArenaFull",
		Profession:    0,
		ConfigVersion: charsCat.Source.Checksum,
		State:         raw,
	}, 20)
	if err != nil {
		t.Fatalf("create test char: %v", err)
	}
	saved.WireID = ws.role.WireID
	ws.role = saved
	return ws, st
}

func TestArenaWireLayoutsAndResultCodes(t *testing.T) {
	ws, st := setupFullArenaEnv(t, 8, 100, 100000)

	// 1. Default-name + password Free PvP room (CMD 50 -> ACK 50) & simulation room (CMD 635 -> ACK 635).
	freeReq := []byte{1, 0x50, 0xc3, 1, 4, 0, 0, 0, 'p', 'a', 's', 's', 0, 0}
	dec, err := protocol.DecodeMakePvPRoomRequest(freeReq)
	if err != nil || dec.Flag0 != 1 || dec.MapIndex != 50000 || dec.RoomType != 0 {
		t.Fatalf("DecodeMakePvPRoomRequest default+pw failed: dec=%+v err=%v", dec, err)
	}
	makePlan, err := ws.handleMakePvPRoom(freeReq)
	if err != nil || len(makePlan) != 2 || makePlan[0].ID != protocol.CmdMakePvPRoom {
		t.Fatalf("handleMakePvPRoom failed: %+v err=%v", makePlan, err)
	}
	simPlan, err := ws.handlePvPSimpleAck(protocol.CmdPvPRoomForSimulation, freeReq)
	if err != nil || len(simPlan) != 2 || simPlan[0].ID != protocol.CmdPvPRoomForSimulation {
		t.Fatalf("CMD 635 must return ACK 635, got %+v err=%v", simPlan, err)
	}

	// 2. ACK 51 is 17 bytes; NOTI 45 has [mapSlot, gameMode]; CMD 52/53/54/59/298/299 emit proper NOTIs.
	enterPlan, _ := ws.handlePvPSimpleAck(protocol.CmdEnterPvPRoom, nil)
	if len(enterPlan) < 1 || enterPlan[0].ID != protocol.CmdEnterPvPRoom || len(enterPlan[0].Payload) != 17 {
		t.Fatalf("ACK 51 must be 17B, got %+v", enterPlan)
	}
	if p, _ := ws.handlePvPSimpleAck(protocol.CmdSetPvPSeatState, []byte{1, 2}); len(p) != 1 || p[0].ID != protocol.NotiPvPSeatState || len(p[0].Payload) != 8 || p[0].Payload[2] != ws.arenaState().Room.GameMode {
		t.Fatalf("CMD 52 non-0xFE expected NOTI 43 with gameMode, got %+v", p)
	}
	if p, _ := ws.handlePvPSimpleAck(protocol.CmdSetPvPReadyState, []byte{1}); len(p) != 2 || p[1].ID != protocol.NotiPvPReadyState {
		t.Fatalf("CMD 53 expected ACK + NOTI 44, got %+v", p)
	}
	if p, _ := ws.handlePvPSimpleAck(protocol.CmdSetPvPTeamMode, []byte{2}); len(p) != 2 || p[0].ID != protocol.NotiPvPSeatState || p[0].Payload[2] != ws.arenaState().Room.GameMode || p[1].ID != protocol.NotiPvPRoomState || p[1].Payload[2] != protocol.PvPRoomStateWaiting || p[1].Payload[3] != 0 {
		t.Fatalf("CMD 54 expected NOTI 43(gameMode) + NOTI 42(state=1,hostSeat=0), got %+v", p)
	}
	if p, _ := ws.handlePvPSimpleAck(protocol.CmdSetPvPMapIndex, []byte{0x51, 0xc3}); len(p) != 1 || p[0].ID != protocol.NotiPvPRoomState || p[0].Payload[2] != protocol.PvPRoomStateWaiting || p[0].Payload[3] != 0 || binary.LittleEndian.Uint16(p[0].Payload[4:6]) != 0 {
		t.Fatalf("CMD 59 out-of-range 50001 must sanitize to 0 in NOTI 42(state=1,hostSeat=0), got %+v", p)
	}
	if p, _ := ws.handlePvPSimpleAck(protocol.CmdSetPvPMapIndex, []byte{0x03, 0x00}); len(p) != 1 || p[0].ID != protocol.NotiPvPRoomState || p[0].Payload[2] != protocol.PvPRoomStateWaiting || p[0].Payload[3] != 0 || binary.LittleEndian.Uint16(p[0].Payload[4:6]) != 3 {
		t.Fatalf("CMD 59 valid index 3 must stay 3 in NOTI 42(state=1,hostSeat=0), got %+v", p)
	}
	if p, _ := ws.handleMakePvPRoom(freeReq); len(p) != 2 || p[1].ID != protocol.NotiPvPRoomInfo {
		t.Fatalf("handleMakePvPRoom sanitize check failed: %+v", p)
	} else {
		// freeReq sends MapIndex=50000 (0xc350); NOTI 41 header must sanitize it to 0 (< 8).
		body41 := p[1].Payload
		nameLen := int(binary.LittleEndian.Uint32(body41[5:9]))
		mapOff := 9 + nameLen + 2
		if gotMap := binary.LittleEndian.Uint16(body41[mapOff : mapOff+2]); gotMap != 0 {
			t.Fatalf("handleMakePvPRoom NOTI 41 MapIndex=%d, want 0", gotMap)
		}
	}
	if mPlan, err := ws.handleRequestIntegratedMatching([]byte{1, 0, 0}); err != nil {
		t.Fatalf("handleRequestIntegratedMatching(1,0) failed: %v", err)
	} else {
		var foundAck512, foundNoti492 bool
		for _, pkt := range mPlan {
			if pkt.ID == protocol.CmdRequestIntegratedMatching && pkt.Kind == 1 {
				foundAck512 = true
			}
			if pkt.ID == protocol.NotiIntegrateMatchingState && pkt.Kind == 0 && len(pkt.Payload) == 1 && pkt.Payload[0] == 1 {
				foundNoti492 = true
			}
			if pkt.ID == protocol.NotiPvPRoomInfo {
				t.Fatalf("CMD 512 must not emit unsolicited NOTI 41: %+v", mPlan)
			}
		}
		if !foundAck512 || !foundNoti492 {
			t.Fatalf("CMD 512 expected ACK 512 + NOTI 492(1), got %+v", mPlan)
		}
	}
	// Reset map index to 0 before checking CmdCompleteLoadPvP payload[0].
	_, _ = ws.handlePvPSimpleAck(protocol.CmdSetPvPMapIndex, []byte{0x00, 0x00})
	loadPlan, _ := ws.handlePvPSimpleAck(protocol.CmdCompleteLoadPvP, nil)
	if len(loadPlan) != 2 || loadPlan[0].ID != protocol.NotiCompleteLoadPvP || loadPlan[1].ID != protocol.NotiStartPvP || loadPlan[1].Payload[0] != 0 {
		t.Fatalf("CMD 298 expected NOTI 281 + NOTI 45 [0, mode], got %+v", loadPlan)
	}
	if p, _ := ws.handlePvPSimpleAck(protocol.CmdConnectP2PPvP, nil); len(p) != 1 || p[0].ID != protocol.NotiConnectP2PPvP || len(p[0].Payload) != 0 {
		t.Fatalf("CMD 299 expected empty NOTI 282, got %+v", p)
	}

	// 3. CMD 1263/1264: no active match refused; body[0]=1 -> Win; body[0]=2 equal HP -> Draw; body[0]=2 lower HP -> Loss.
	ws.arenaState().Room.State = 0
	if p, _ := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("no-room"), []byte{1, 0, 80, 0, 0x20, 0x03, 0, 0}); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatalf("expected inactive room CMD 1263 refusal, got %+v", p)
	}
	startBuf := make([]byte, 13)
	binary.LittleEndian.PutUint32(startBuf[9:13], 800)
	_, _ = ws.handleAPCPvPStart(startBuf)
	winPlan, _ := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("win-1"), []byte{protocol.APCPvPResultWin, 0, 80, 0, 0x20, 0x03, 0, 0})
	rec := ws.loadArenaRecord()
	if rec.Wins != 1 || rec.Losses != 0 || rec.RP != 825 || rec.WinStreak != 1 {
		t.Fatalf("body[0]=1 must be Win, got %+v", rec)
	}
	var sawTrailer bool
	for _, pkt := range winPlan {
		if pkt.ID == protocol.NotiEndPvP {
			sawTrailer = len(pkt.Payload) == 11+31+15 && pkt.Payload[5] == rec.Grade && pkt.Payload[11+6] == rec.Grade
		}
	}
	if !sawTrailer {
		t.Fatalf("NOTI 47 missing 15B trailer or grade preservation")
	}
	// Repeat without restart refused.
	if p, _ := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("win-1"), []byte{protocol.APCPvPResultWin, 0, 80, 0, 0x20, 0x03, 0, 0}); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatalf("expected replay refusal when Room.State==0, got %+v", p)
	}

	// Draw (body[0]=2, equal non-zero HP%)
	_, _ = ws.handleAPCPvPStart(startBuf)
	_, _ = ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPTimeOut, []byte("draw-1"), []byte{protocol.APCPvPResultLossOrDraw, 50, 50, 0, 0x20, 0x03, 0, 0})
	rec = ws.loadArenaRecord()
	if rec.Wins != 1 || rec.Losses != 0 || rec.RP != 830 {
		t.Fatalf("body[0]=2 equal HP must be Draw (+5 RP), got %+v", rec)
	}

	// Loss (body[0]=2, lower HP%)
	_, _ = ws.handleAPCPvPStart(startBuf)
	_, _ = ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("loss-1"), []byte{protocol.APCPvPResultLossOrDraw, 60, 0, 0, 0x20, 0x03, 0, 0})
	rec = ws.loadArenaRecord()
	if rec.Losses != 1 || rec.WinStreak != 0 || rec.RP != 818 {
		t.Fatalf("body[0]=2 loss must be Defeat (-12 RP), got %+v", rec)
	}

	// Verify Colosseum Stamps (10092947) were awarded (3 win + 1 draw + 1 loss + 170 Daily Victory mission 100 = 175).
	liveRole, _ := st.LiveCharacter(ws.account, ws.role.ID)
	bag, _ := inventory.ReadBag(liveRole.State)
	if got := bagTemplateTotal(bag, arenaColosseumStampTemplate); got != 175 {
		t.Fatalf("expected 175 Colosseum Stamps awarded, got %d", got)
	}

	// 4. CMD 1279: EventType=0 ignored; EventType=1 uses body[12] WinFlag and deduplicates same round.
	ws.arenaState().Room.StartedAt = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rndStart := make([]byte, 13)
	rndStart[0] = 0
	_, _ = ws.handleArcadeRoundInfoWithFrame([]byte("r-start"), rndStart)
	if afterStart := ws.loadArenaRecord(); afterStart.Losses != 1 || afterStart.Wins != 1 {
		t.Fatalf("EventType=0 must not mutate record, got %+v", afterStart)
	}
	rndLoss := make([]byte, 13)
	rndLoss[0] = 1
	rndLoss[5] = 5  // MaxRound
	rndLoss[6] = 1  // RoundNum
	rndLoss[12] = 0 // WinFlag=0 (LOSS)
	_, _ = ws.handleArcadeRoundInfoWithFrame([]byte("r1-loss"), rndLoss)
	if afterLoss := ws.loadArenaRecord(); afterLoss.Losses != 2 || afterLoss.Wins != 1 {
		t.Fatalf("EventType=1 body[12]=0 must be Loss, got %+v", afterLoss)
	}
	rndWin := make([]byte, 13)
	rndWin[0] = 1
	rndWin[5] = 5
	rndWin[6] = 2
	rndWin[12] = 1
	_, _ = ws.handleArcadeRoundInfoWithFrame([]byte("r2-win"), rndWin)
	if afterWin := ws.loadArenaRecord(); afterWin.Wins != 2 || afterWin.ArcadeBestRound != 2 {
		t.Fatalf("EventType=1 body[12]=1 round 2 must be Win with best=2, got %+v", afterWin)
	}
	// Duplicate round 2 must not double-grant.
	_, _ = ws.handleArcadeRoundInfoWithFrame([]byte("r2-win-dup"), rndWin)
	if afterDup := ws.loadArenaRecord(); afterDup.Wins != 2 {
		t.Fatalf("duplicate round 2 double-counted win: %+v", afterDup)
	}

	// 5. CMD 512 (0,0) query returns 12B ACK only; CMD 374 returns 69B ACK; CMD 518/519 emit NOTI 596/597.
	qPlan, _ := ws.handleRequestIntegratedMatching([]byte{0, 0, 0})
	if len(qPlan) != 1 || qPlan[0].ID != protocol.CmdRequestIntegratedMatching || len(qPlan[0].Payload) != 12 {
		t.Fatalf("CMD 512 (0,0) query must return 12B ACK only, got %+v", qPlan)
	}
	var scoreReq [2]byte
	binary.LittleEndian.PutUint16(scoreReq[:], ws.role.WireID)
	scorePlan, _ := ws.handleIntegrateMatchPvPScore(scoreReq[:])
	if len(scorePlan) != 1 || scorePlan[0].ID != protocol.CmdIntegrateMatchPvPScore || len(scorePlan[0].Payload) != 69 {
		t.Fatalf("CMD 374 expected 69B ACK, got %+v", scorePlan)
	}
	tPlan, _ := ws.handlePvPSimpleAckWithFrame(protocol.CmdColosseumPurchaseTicket, []byte("colo-tkt"), nil)
	if len(tPlan) < 2 || tPlan[0].ID != protocol.CmdColosseumPurchaseTicket || tPlan[1].ID != protocol.NotiPvPColosseumContext {
		t.Fatalf("CMD 518 expected ACK + NOTI 596, got %+v", tPlan)
	}
	rPlan, _ := ws.handlePvPSimpleAckWithFrame(protocol.CmdColosseumUpdateReward, []byte("colo-rew"), nil)
	if len(rPlan) != 3 || rPlan[1].ID != protocol.NotiPvPColosseumContext || rPlan[2].ID != protocol.NotiPvPColosseumReward {
		t.Fatalf("CMD 519 expected ACK + NOTI 596 + NOTI 597, got %+v", rPlan)
	}
}

func TestArenaSettlementExitAndHiddenAPCDedup(t *testing.T) {
	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "1")

	// a. Hidden APC 1v1 full settlement & exit on Channel 71 (channelType=8).
	ws, _ := setupFullArenaEnv(t, 8, 100, 10000)
	if _, err := ws.handleMakePvPRoom([]byte{1, 0, 0, 0, 2, 0}); err != nil {
		t.Fatalf("CMD 50 HiddenAPC failed: %v", err)
	}
	startBuf := make([]byte, 13)
	binary.LittleEndian.PutUint32(startBuf[0:4], 6297)
	binary.LittleEndian.PutUint32(startBuf[9:13], 1000)
	if _, err := ws.handleAPCPvPStart(startBuf); err != nil {
		t.Fatalf("CMD 1262 failed: %v", err)
	}
	// DFO.exe sends CMD 1279 (EventType=1, MaxRound=0, RoundNum=1, WinFlag=0) right before CMD 1263.
	preRound := make([]byte, 13)
	preRound[0] = 1
	binary.LittleEndian.PutUint32(preRound[1:5], 6297)
	preRound[5] = 0 // MaxRound=0
	preRound[6] = 1 // RoundNum=1
	preRound[12] = 0
	if _, err := ws.handleArcadeRoundInfoWithFrame([]byte("hidden-1279"), preRound); err != nil {
		t.Fatalf("CMD 1279 HiddenAPC failed: %v", err)
	}
	if rec := ws.loadArenaRecord(); rec.Wins != 0 || rec.Losses != 0 {
		t.Fatalf("CMD 1279 in Hidden APC 1v1 must not mutate record, got %+v", rec)
	}
	if _, err := ws.handleAPCPvPEndWithFrame(protocol.CmdAPCPvPDie, []byte("hidden-1263-loss"), []byte{protocol.APCPvPResultLossOrDraw, 62, 0, 0, 0x20, 0x03, 0, 0}); err != nil {
		t.Fatalf("CMD 1263 failed: %v", err)
	}
	if rec := ws.loadArenaRecord(); rec.Wins != 0 || rec.Losses != 1 {
		t.Fatalf("expected Losses=1 (no double-count), got %+v", rec)
	}
	end57, err := ws.handlePvPSimpleAck(protocol.CmdEndPvPResult, nil)
	if err != nil {
		t.Fatalf("CMD 57 failed: %v", err)
	}
	var idxAck57, idxWait42, idxSeat43, idxClose42, idxState3, idxArea23, idxUsers24, idxIdle492, idxRec48 = -1, -1, -1, -1, -1, -1, -1, -1, -1
	for i, pkt := range end57 {
		switch {
		case pkt.Kind == 1 && pkt.ID == protocol.CmdEndPvPResult:
			idxAck57 = i
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomState && len(pkt.Payload) == 11 && pkt.Payload[2] == protocol.PvPRoomStateWaiting && pkt.Payload[3] == 0:
			idxWait42 = i
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPSeatState && len(pkt.Payload) == 8 && pkt.Payload[2] == protocol.PvPModeHiddenAPC && pkt.Payload[4] == 0 && pkt.Payload[5] == 0 && binary.LittleEndian.Uint16(pkt.Payload[6:8]) == 0:
			idxSeat43 = i
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomState && len(pkt.Payload) == 11 && pkt.Payload[2] == protocol.PvPRoomStateClosed:
			idxClose42 = i
		case pkt.Kind == 0 && pkt.ID == 3:
			idxState3 = i
		case pkt.Kind == 0 && pkt.ID == 23:
			idxArea23 = i
		case pkt.Kind == 0 && pkt.ID == 24:
			idxUsers24 = i
		case pkt.Kind == 0 && pkt.ID == protocol.NotiIntegrateMatchingState && len(pkt.Payload) == 1 && pkt.Payload[0] == 0:
			idxIdle492 = i
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRecord:
			idxRec48 = i
		}
	}
	if idxAck57 < 0 || idxWait42 < 0 || idxSeat43 < 0 || idxClose42 < 0 || idxState3 < 0 || idxArea23 < 0 || idxUsers24 < 0 || idxIdle492 < 0 || idxRec48 < 0 {
		t.Fatalf("CMD 57 HiddenAPC missing expected packets: ack57=%d wait42=%d seat43=%d close42=%d state3=%d area23=%d users24=%d idle492=%d rec48=%d",
			idxAck57, idxWait42, idxSeat43, idxClose42, idxState3, idxArea23, idxUsers24, idxIdle492, idxRec48)
	}
	if !(idxWait42 < idxSeat43 && idxSeat43 < idxClose42 && idxClose42 < idxUsers24) {
		t.Fatalf("CMD 57 HiddenAPC packet ordering wrong: wait42=%d seat43=%d close42=%d users24=%d", idxWait42, idxSeat43, idxClose42, idxUsers24)
	}
	if ws.arenaState().Room != nil {
		t.Fatalf("expected Room cleared after HiddenAPC CMD 57")
	}

	// b. Arcade AI Ladder settlement & CMD 52 (0xFE) exit.
	wsArc, _ := setupFullArenaEnv(t, 8, 100, 10000)
	if _, err := wsArc.handleMakePvPRoom([]byte{1, 0, 0, 0, 3, 1}); err != nil {
		t.Fatalf("CMD 50 Arcade failed: %v", err)
	}
	wsArc.arenaState().Room.StartedAt = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	arcRound := make([]byte, 13)
	arcRound[0] = 1
	arcRound[5] = 5 // MaxRound=5
	arcRound[6] = 1 // RoundNum=1
	arcRound[12] = 1
	if _, err := wsArc.handleArcadeRoundInfoWithFrame([]byte("arcade-r1-win"), arcRound); err != nil {
		t.Fatalf("CMD 1279 Arcade failed: %v", err)
	}
	if rec := wsArc.loadArenaRecord(); rec.Wins != 1 {
		t.Fatalf("expected Arcade MaxRound=5 CMD 1279 to record win, got %+v", rec)
	}
	exit52, err := wsArc.handlePvPSimpleAck(protocol.CmdSetPvPSeatState, []byte{0, 0xFE})
	if err != nil {
		t.Fatalf("CMD 52 0xFE failed: %v", err)
	}
	var gotSeat43, gotClose42, gotS3, gotA23, gotU24, got492, got48 bool
	for _, pkt := range exit52 {
		switch {
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPSeatState && pkt.Payload[2] == protocol.PvPModeArcadeAI && pkt.Payload[4] == 0 && pkt.Payload[5] == 0:
			gotSeat43 = true
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomState && pkt.Payload[2] == protocol.PvPRoomStateClosed:
			gotClose42 = true
		case pkt.Kind == 0 && pkt.ID == 3:
			gotS3 = true
		case pkt.Kind == 0 && pkt.ID == 23:
			gotA23 = true
		case pkt.Kind == 0 && pkt.ID == 24:
			gotU24 = true
		case pkt.Kind == 0 && pkt.ID == protocol.NotiIntegrateMatchingState && pkt.Payload[0] == 0:
			got492 = true
		case pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRecord:
			got48 = true
		}
	}
	if !gotSeat43 || !gotClose42 || !gotS3 || !gotA23 || !gotU24 || !got492 || !got48 || wsArc.arenaState().Room != nil {
		t.Fatalf("CMD 52 0xFE exit incomplete: seat43=%v close42=%v s3=%v a23=%v u24=%v 492=%v 48=%v roomNil=%v",
			gotSeat43, gotClose42, gotS3, gotA23, gotU24, got492, got48, wsArc.arenaState().Room == nil)
	}

	// c. Free PvP on Channel 72 (channelType=13) CMD 57 returns to Waiting Room, then CMD 52 (0xFE) exits.
	wsFree, _ := setupFullArenaEnv(t, 13, 100, 10000)
	if _, err := wsFree.handleMakePvPRoom([]byte{1, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("CMD 50 Free failed: %v", err)
	}
	wsFree.arenaState().Room.State = 1
	free57, err := wsFree.handlePvPSimpleAck(protocol.CmdEndPvPResult, nil)
	if err != nil {
		t.Fatalf("Free CMD 57 failed: %v", err)
	}
	if len(free57) != 3 || free57[0].ID != protocol.CmdEndPvPResult || free57[1].ID != protocol.NotiPvPRoomState || free57[1].Payload[2] != protocol.PvPRoomStateWaiting || free57[1].Payload[3] != 0 || free57[2].ID != protocol.NotiPvPRecord {
		t.Fatalf("Free CMD 57 expected ACK57 + NOTI42(1,0) + NOTI48, got %+v", free57)
	}
	if wsFree.arenaState().Room == nil || wsFree.arenaState().Room.State != 0 {
		t.Fatalf("Free CMD 57 must keep player in waiting room, got %+v", wsFree.arenaState().Room)
	}
	if _, err := wsFree.handlePvPSimpleAck(protocol.CmdSetPvPSeatState, []byte{0, 0xFE}); err != nil || wsFree.arenaState().Room != nil {
		t.Fatalf("Free CMD 52 0xFE must clear room, room=%+v err=%v", wsFree.arenaState().Room, err)
	}
}

func TestArenaGuardsTown10ShopAndIsolation(t *testing.T) {
	// 1. Lv.1 character can move inside Town 10 Arena Lobby without ErrLevel.
	wsLow, _ := setupFullArenaEnv(t, 8, 1, 0)
	if err := wsLow.service.ValidateInAreaMove(1, storage.WorldPosition{Town: 10, Area: 1, X: 809, Y: 413}); err != nil {
		t.Fatalf("Lv.1 character blocked in Town 10: %v", err)
	}

	// 2. Town AI is suppressed in Arena; Aura Teleport, Party Create, and Dungeon Gate are refused.
	if ai := wsLow.refreshTownAIForCurrentArea(); len(ai) != 0 {
		t.Fatalf("expected Town AI suppressed in Arena, got %d", len(ai))
	}
	var auraOut []byte
	_ = wsLow.handleAuraTeleport(make([]byte, 20), func(_ byte, _ uint16, p []byte) error {
		auraOut = p
		return nil
	}, func(map[string]any) {})
	if len(auraOut) == 0 || auraOut[0] != 0 {
		t.Fatalf("expected Aura Teleport refused in Arena, got %x", auraOut)
	}
	if _, err := wsLow.dungeonGateAt(make([]byte, 8), time.Now()); err == nil {
		t.Fatalf("expected dungeonGateAt refused in Arena")
	}
	if _, _, err := wsLow.selectDungeonAt(make([]byte, 32), time.Now()); err == nil {
		t.Fatalf("expected selectDungeonAt refused in Arena")
	}
	clearSelectedWorld(wsLow)
	if wsLow.arena != nil {
		t.Fatalf("expected clearSelectedWorld to nil ws.arena")
	}

	// 3. PvE session refuses Arena match CMDs.
	wsPvE, _ := setupFullArenaEnv(t, 1, 100, 100000)
	if p, _ := wsPvE.handleMakePvPRoom([]byte{1, 0x50, 0xc3, 0, 0}); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatalf("expected PvE channel to refuse CMD 50, got %+v", p)
	}

	// 4. Arena Shop 73 unpriced item (10315599) refuses 0-cost buy and charges 5 Colosseum Stamps.
	wsShop, stShop := setupFullArenaEnv(t, 8, 100, 10000)
	buyReq := make([]byte, 17)
	binary.LittleEndian.PutUint32(buyReq[0:4], 10315599) // ItemTemplate
	binary.LittleEndian.PutUint32(buyReq[4:8], 1)        // Quantity
	binary.LittleEndian.PutUint32(buyReq[8:12], 73)      // ShopID
	binary.LittleEndian.PutUint32(buyReq[12:16], 157)    // NPCID
	buyReq[16] = 0                                       // TabIndex
	if _, code, err := wsShop.handleNPCShopBuy(context.Background(), nil, []byte("buy-free-0"), buyReq, time.Now()); err == nil || code == 0 {
		t.Fatalf("expected Shop 73 unpriced item refused without stamps, got code=%d err=%v", code, err)
	}
	// Grant 5 Colosseum Stamps and confirm purchase succeeds & consumes all 5 stamps.
	wsShop.awardArenaItems(0, 5, []byte("seed-stamps"), "seed")
	if _, code, err := wsShop.handleNPCShopBuy(context.Background(), nil, []byte("buy-with-stamps"), buyReq, time.Now()); err != nil || code != 0 {
		t.Fatalf("expected Shop 73 item bought with 5 stamps, got code=%d err=%v", code, err)
	}
	afterRole, _ := stShop.LiveCharacter(wsShop.account, wsShop.role.ID)
	afterBag, _ := inventory.ReadBag(afterRole.State)
	if got := bagTemplateTotal(afterBag, arenaColosseumStampTemplate); got != 0 {
		t.Fatalf("expected 5 stamps consumed, remaining=%d", got)
	}

	// 5. Title Book [pvp quest] unlocks Q6592 (5 wins) and Tab 2 Grade title Q6663 (Grade 3).
	tbCat, err := catalog.LoadTitleBookCatalog("../../configs/us100/titlebook.generated.json")
	if err != nil {
		t.Skipf("titlebook catalog unavailable: %v", err)
	}
	tbState := persistedTitleBook{}
	rec := arenaRecordData{Wins: 5, PvPExp: 35000, Grade: protocol.PvPGradeFromExp(35000)}
	_, changed := evaluateServerTitleQuests(&tbState, tbCat, nil, wsShop.role, nil, nil, rec)
	if !changed || !tbState.CompletedQuests[6592] || !tbState.CompletedQuests[6663] {
		t.Fatalf("expected Q6592 & Q6663 unlocked for 5W/Grade 3, got changed=%v done=%+v", changed, tbState.CompletedQuests)
	}
}

func TestArenaIsolatedPvPSkillTree(t *testing.T) {
	ws, _ := setupFullArenaEnv(t, 8, 100, 0)

	// Seed PvE Tree 0 state.
	var before character.State
	_ = json.Unmarshal(ws.role.State, &before)
	pveSPBefore := before.SkillPoints[0]

	requireValidNoti1223 := func(label string, payload []byte) {
		t.Helper()
		pb, err := dnfpb.UnwrapLengthPrefixed(payload, 1)
		if err != nil {
			t.Fatalf("%s: UnwrapLengthPrefixed failed (len=%d): %v", label, len(payload), err)
		}
		var level uint64
		var trees [][]byte
		if err := dnfpb.DecodeFields(pb, func(f dnfpb.Field) error {
			switch {
			case f.Number == 1 && f.WireType == dnfpb.WireVarint:
				level = f.Varint
			case f.Number == 2 && f.WireType == dnfpb.WireBytes:
				trees = append(trees, f.Bytes)
			}
			return nil
		}); err != nil {
			t.Fatalf("%s: DecodeFields failed: %v", label, err)
		}
		if level != 100 {
			t.Fatalf("%s: level=%d want 100", label, level)
		}
		if len(trees) != 2 {
			t.Fatalf("%s: got %d SkillTreePB entries, want 2", label, len(trees))
		}
		var skillCount int
		if err := dnfpb.DecodeFields(trees[0], func(f dnfpb.Field) error {
			if f.Number == 3 && f.WireType == dnfpb.WireBytes {
				skillCount++
			}
			return nil
		}); err != nil {
			t.Fatalf("%s: DecodeFields(tree[0]) failed: %v", label, err)
		}
		if skillCount == 0 {
			t.Fatalf("%s: tree[0] has no field 3 skill entries", label)
		}
	}

	// Copy PvE -> PvP (CMD 1260) emits NOTI 1223 + NOTI 33 status recalc.
	copyPlan, err := ws.handlePvPSimpleAckWithFrame(protocol.CmdArcadePvPDataCopy, []byte("copy-1"), nil)
	if err != nil || len(copyPlan) != 2 || copyPlan[0].ID != protocol.NotiPvPSkillProto || len(copyPlan[0].Payload) < 4 || copyPlan[1].ID != 33 {
		t.Fatalf("CMD 1260 expected [NOTI 1223, NOTI 33], got %+v err=%v", copyPlan, err)
	}
	requireValidNoti1223("CMD 1260 copyPlan", copyPlan[0].Payload)

	// Reset PvP skills (CMD 483 mode=3) emits NOTI 1223 and leaves PvE SP intact.
	ss := &skillSession{}
	resetReq := make([]byte, 16)
	resetReq[0] = 0
	resetReq[1] = 3 // autoAllocate | isPvP
	resetPlan, err := ss.handle(ws.characters, ws, protocol.CmdSkillInit, resetReq, []byte("pvp-reset"))
	if err != nil {
		t.Fatalf("PvP reset failed: %v", err)
	}
	var saw1223 bool
	for _, pkt := range resetPlan {
		if pkt.ID == protocol.NotiPvPSkillProto {
			saw1223 = true
			requireValidNoti1223("CMD 483 resetPlan", pkt.Payload)
		}
		if pkt.ID == 19 {
			t.Fatalf("PvP reset must NOT emit PvE NOTI 19")
		}
	}
	if !saw1223 {
		t.Fatalf("PvP reset missing NOTI 1223: %+v", resetPlan)
	}
	var after character.State
	_ = json.Unmarshal(ws.role.State, &after)
	if after.SkillPoints[0] != pveSPBefore {
		t.Fatalf("PvP reset leaked into PvE SP: before=%d after=%d", pveSPBefore, after.SkillPoints[0])
	}
	if after.PvPSkills == nil {
		t.Fatalf("expected isolated PvPSkills persisted")
	}

	// Full LearnPvP -> auto-bind hotbar (<14) -> MovePvPSkill -> NOTI 1223 verification.
	ws.role, _, err = ws.characters.LearnPvP(context.Background(), ws.role, "wire-pvp-learn-20", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("LearnPvP skill 20 failed: %v", err)
	}
	_ = json.Unmarshal(ws.role.State, &after)
	slot20, ok := after.PvPSkills.SkillSlots[0][20]
	if !ok || slot20 >= 14 {
		t.Fatalf("expected skill 20 auto-bound onto PvP hotbar (<14), got ok=%v slot=%d", ok, slot20)
	}
	ws.role, _, err = ws.characters.MovePvPSkill(context.Background(), ws.role, "wire-pvp-move-20", protocol.SkillMove{
		Tree: 0,
		From: byte(slot20),
		To:   6,
	})
	if err != nil {
		t.Fatalf("MovePvPSkill failed: %v", err)
	}
	// Also verify standalone temp copy of PvP skill proto payload is non-empty, length-prefixed, and preserves slot 6.
	entryBody, err := ws.characters.EntryPvPSkills(ws.role)
	if err != nil || len(entryBody) <= 4 || int(binary.LittleEndian.Uint32(entryBody[0:4])) != len(entryBody)-4 {
		t.Fatalf("invalid EntryPvPSkills NOTI 1223 payload: len=%d err=%v", len(entryBody), err)
	}
	requireValidNoti1223("EntryPvPSkills", entryBody)
	pb, _ := dnfpb.UnwrapLengthPrefixed(entryBody, 1)
	foundSlot6 := false
	_ = dnfpb.DecodeFields(pb, func(f dnfpb.Field) error {
		if f.Number == 2 && f.WireType == dnfpb.WireBytes && !foundSlot6 {
			_ = dnfpb.DecodeFields(f.Bytes, func(tf dnfpb.Field) error {
				if tf.Number == 3 && tf.WireType == dnfpb.WireBytes {
					var sl, sid uint64
					_ = dnfpb.DecodeFields(tf.Bytes, func(sf dnfpb.Field) error {
						if sf.Number == 1 {
							sl = sf.Varint
						} else if sf.Number == 2 {
							sid = sf.Varint
						}
						return nil
					})
					if sid == 20 && sl == 6 {
						foundSlot6 = true
					}
				}
				return nil
			})
		}
		return nil
	})
	if !foundSlot6 {
		t.Fatalf("expected skill 20 at hotbar slot 6 in EntryPvPSkills NOTI 1223")
	}
	_ = bytes.Equal
	_ = filepath.Join
}
