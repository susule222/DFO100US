package main

import (
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"slices"
	"testing"
)

func TestQuestClearButtonProtocolAndScope(t *testing.T) {
	// The guild dispatcher runs before the quest-clear handler; it must never
	// claim any quest clear/skip command (1449 was previously swallowed as a
	// bogus "guild all member grade" alias, so 清关任务 did nothing).
	for _, cmd := range []uint16{
		protocol.CmdQuestClearCheck,
		protocol.CmdQuestClearCheckAlt,
		protocol.CmdQuestClearByButton,
		protocol.CmdQuestQuickClear,
		protocol.CmdQuestSkipByButton,
		protocol.CmdEpisodeQuestClearButton,
	} {
		if isGuildCommand(cmd) {
			t.Fatalf("isGuildCommand(%d) = true; quest clear command would be swallowed by guild handler", cmd)
		}
	}
	// All Clear/Skip button commands must always retain bodies in observedGameRequest.
	for _, cmd := range []uint16{
		protocol.CmdQuestClearCheck,
		protocol.CmdQuestClearCheckAlt,
		protocol.CmdQuestClearByButton,
		protocol.CmdQuestQuickClear,
		protocol.CmdQuestSkipByButton,
		protocol.CmdEpisodeQuestClearButton,
	} {
		if !observedGameRequest(cmd) {
			t.Fatalf("observedGameRequest(%d) = false, want true", cmd)
		}
	}

	// CMD 1422 decode & ACK
	if v, err := protocol.DecodeQuestClearCheck(nil); err != nil || v != 0 {
		t.Fatalf("DecodeQuestClearCheck(nil) = %d, %v", v, err)
	}
	buf4 := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf4, 0)
	if v, err := protocol.DecodeQuestClearCheck(buf4); err != nil || v != 0 {
		t.Fatalf("DecodeQuestClearCheck(4 zero bytes) = %d, %v", v, err)
	}
	if ack := protocol.QuestClearCheckAck(true); len(ack) != 1 || ack[0] != 1 {
		t.Fatalf("QuestClearCheckAck(true) = %v, want [1]", ack)
	}

	// CMD 1726 decode: u32 questID ([rec+4]), u32 [rec+0x13c], u32 [rec+0x140].
	buf12 := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf12[0:4], 3672)
	binary.LittleEndian.PutUint32(buf12[4:8], 101)
	binary.LittleEndian.PutUint32(buf12[8:12], 7)
	skipReq, err := protocol.DecodeQuestSkipByButton(buf12)
	if err != nil || skipReq.QuestID != 3672 || skipReq.Arg1 != 101 || skipReq.Arg2 != 7 {
		t.Fatalf("DecodeQuestSkipByButton = %+v, err=%v", skipReq, err)
	}

	// CMD 1706 decode: u32 questID.
	if qid, err := protocol.DecodeQuestQuickClear([]byte{0x58, 0x0e, 0, 0}); err != nil || qid != 3672 {
		t.Fatalf("DecodeQuestQuickClear = %d, %v", qid, err)
	}

	// CMD 1423 decode: u8 count, count x (u32, u32), cipher padding ignored.
	batch := []byte{2, 1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0}
	entries, err := protocol.DecodeQuestClearCheckBatch(batch)
	if err != nil || len(entries) != 2 || entries[0].A != 1 || entries[0].B != 2 || entries[1].A != 3 || entries[1].B != 4 {
		t.Fatalf("DecodeQuestClearCheckBatch = %+v, %v", entries, err)
	}
	if _, err := protocol.DecodeQuestClearCheckBatch([]byte{3, 0, 0, 0, 0}); err == nil {
		t.Fatalf("truncated CMD 1423 batch accepted")
	}

	// CMD 1745 decode & ACK
	buf8 := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf8[0:4], 55)
	binary.LittleEndian.PutUint32(buf8[4:8], 3672)
	epReq, err := protocol.DecodeEpisodeQuestClearButton(buf8)
	if err != nil || epReq.EpisodeID != 55 || epReq.QuestID != 3672 {
		t.Fatalf("DecodeEpisodeQuestClearButton = %+v, err=%v", epReq, err)
	}
	if ack := protocol.EpisodeQuestClearAck(); len(ack) != 1 || ack[0] != 1 {
		t.Fatalf("EpisodeQuestClearAck() = %v, want [1]", ack)
	}
}

func TestQuestClearButtonWorldSessionFlows(t *testing.T) {
	w, ctx := setupScenarioTestWorld(t, 86, []uint16{3670, 3671}, 3672)

	// CMD 1726 clears Q3672 and emits NOTI 291, 342, 21.
	cleared, plan, err := w.clearQuestsByButton(protocol.CmdQuestSkipByButton, 3672, false)
	if err != nil {
		t.Fatalf("clearQuestsByButton(1726, 3672): %v", err)
	}
	if !slices.Contains(cleared, 3672) {
		t.Fatalf("expected Q3672 cleared, got %v", cleared)
	}
	if !hasPacket(plan, 0, 291) || !hasPacket(plan, 0, 342) || !hasPacket(plan, 0, 21) {
		t.Fatalf("expected NOTI 291, 342, 21 in plan, got %+v", plan)
	}

	// CMD 1449 clears remaining eligible lower-level epic quests including Q3673.
	cleared2, plan2, err := w.clearQuestsByButton(protocol.CmdQuestClearByButton, 0, false)
	if err != nil {
		t.Fatalf("clearQuestsByButton(1449, 0): %v", err)
	}
	if !slices.Contains(cleared2, 3673) {
		t.Fatalf("expected Q3673 cleared by CMD 1449, got count=%d", len(cleared2))
	}
	if !hasPacket(plan2, 0, 291) || !hasPacket(plan2, 0, 342) || !hasPacket(plan2, 0, 21) {
		t.Fatalf("expected NOTI 291, 342, 21 in CMD 1449 plan")
	}

	// CMD 1745 emits ACK 1745 + NOTI 291, 342, 21.
	_, plan3, err := w.clearQuestsByButton(protocol.CmdEpisodeQuestClearButton, 3672, true)
	if err != nil {
		t.Fatalf("clearQuestsByButton(1745, 3672): %v", err)
	}
	if !hasPacket(plan3, 1, protocol.CmdEpisodeQuestClearButton) || !hasPacket(plan3, 0, 291) || !hasPacket(plan3, 0, 342) || !hasPacket(plan3, 0, 21) {
		t.Fatalf("expected ACK 1745 + NOTI 291, 342, 21 in CMD 1745 plan")
	}

	done, err := w.quests.Completed(ctx, w.role)
	if err != nil {
		t.Fatalf("Completed: %v", err)
	}
	if !slices.Contains(done, 3672) || !slices.Contains(done, 3673) {
		t.Fatalf("expected 3672 and 3673 in completed quests")
	}
}
