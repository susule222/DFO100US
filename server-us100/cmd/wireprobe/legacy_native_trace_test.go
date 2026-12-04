package main

import (
	"encoding/json"
	"strings"
	"testing"

	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func TestLegacyNativeTraceIsBoundedTypedAndOptIn(t *testing.T) {
	w := &worldSession{account: 5, role: storage.Character{ID: 7, AccountID: 5, WireID: 42}}
	var rows []map[string]any
	emit := func(row map[string]any) { rows = append(rows, row) }
	lotus := nativeEventQueryPlain(t, makeEventCMD(618, 4, 1))
	w.emitLegacyNativeTrace(emit, protocol.CmdEventQuery, lotus, nil, nil)
	if len(rows) != 0 {
		t.Fatal("observations out of the private batch")
	}
	w.legacyBatchPreview = true
	w.emitLegacyNativeTrace(emit, protocol.CmdEventQuery, nativeEventQueryPlain(t, makeEventCMD(617, 7, 999901, 1, 41, 240)),
		[]outboundPacket{{"event_617_trial_refused", 1, 681, []byte("not-for-the-log")}}, nil)
	w.emitLegacyNativeTrace(emit, protocol.CmdEventQuery, lotus, nil, nil)
	w.emitLegacyNativeTrace(emit, 45, make([]byte, 144), nil, nil) // no paid run
	if len(rows) != 2 || rows[0]["schema_ok"] != true || rows[0]["action"] != uint32(7) ||
		rows[1]["mode"] != uint8(2) || rows[1]["pinned_result_image"] != false {
		t.Fatalf("wrong typed observations: %+v", rows)
	}
	b, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(b), "999901") || strings.Contains(string(b), "not-for-the-log") {
		t.Fatal("unnecessary client or reply data copied into a native trace")
	}
	w.legacyNativeTraceCount = legacyNativeTraceLimit - 1
	w.emitLegacyNativeTrace(emit, protocol.CmdEventQuery, lotus, nil, nil)
	w.emitLegacyNativeTrace(emit, protocol.CmdEventQuery, lotus, nil, nil)
	if len(rows) != 3 || rows[2]["observation"] != uint16(legacyNativeTraceLimit) {
		t.Fatal("private connection trace exceeded its limit")
	}
}
