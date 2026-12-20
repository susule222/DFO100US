package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"path/filepath"
	"testing"
)

func TestGuideFlagsPersistAndRestoreOnEntry(t *testing.T) {
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "guide.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	const charA int64 = 48
	const charB int64 = 49

	// 1. Fresh character receives 0x160-byte all-zero NOTI 1362 payload.
	p0, err := guideFlagsOnEntry(store, charA)
	if err != nil {
		t.Fatal(err)
	}
	if len(p0) != protocol.GuidePayloadBytes {
		t.Fatalf("len(NOTI 1362) = %d, want %d", len(p0), protocol.GuidePayloadBytes)
	}
	for i, b := range p0 {
		if b != 0 {
			t.Fatalf("expected all-zero fresh NOTI 1362, byte %d = 0x%02x", i, b)
		}
	}

	// 2. Decode and persist captured Ghostblade CMD 1424 frames (89=0x59, 90=0x5a) and kind=0 id=5.
	for _, rawHex := range []string{"0159000000000000", "015a000000000000", "0159000000000000", "0005000000000000"} {
		raw, err := hex.DecodeString(rawHex)
		if err != nil {
			t.Fatal(err)
		}
		upd, err := protocol.DecodeGuideFlagUpdate(raw)
		if err != nil {
			t.Fatalf("DecodeGuideFlagUpdate(%s): %v", rawHex, err)
		}
		if err := recordGuideFlag(store, charA, upd); err != nil {
			t.Fatalf("recordGuideFlag(%+v): %v", upd, err)
		}
	}

	// 3. Re-entry restores bit 5 at +0x08 and bits 89, 90 at +0x120..+0x15F.
	p1, err := guideFlagsOnEntry(store, charA)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint64(p1[protocol.GuideBitmaskOffset : protocol.GuideBitmaskOffset+8]); got != (1 << 5) {
		t.Fatalf("kind0 mask = 0x%x, want 0x%x", got, uint64(1)<<5)
	}
	for _, id := range []int{89, 90} {
		b := p1[protocol.SkillGuideOffset+(id>>3)]
		if (b & (1 << uint(id&7))) == 0 {
			t.Fatalf("expected skill guide bit %d set in NOTI 1362", id)
		}
	}
	if (p1[protocol.SkillGuideOffset+(91>>3)] & (1 << uint(91&7))) != 0 {
		t.Fatalf("unexpected skill guide bit 91 set")
	}

	// 4. Flags are isolated per character.
	pOther, err := guideFlagsOnEntry(store, charB)
	if err != nil {
		t.Fatal(err)
	}
	if (pOther[protocol.SkillGuideOffset+(89>>3)] & (1 << uint(89&7))) != 0 {
		t.Fatalf("character %d leaked skill guide bit 89 to character %d", charA, charB)
	}

	// 5. entryPayloads emits NOTI 1362 before NOTI 124 (ENTER_GAMEWORLD_COMPLETE).
	plan := entryPayloads{
		GuideFlags: p1,
		Complete:   protocol.EnterGameworldComplete(),
	}
	guideIdx, completeIdx := -1, -1
	for i, pkt := range plan.packets() {
		if pkt.ID == protocol.NotiGuideFlags && pkt.Kind == 0 {
			guideIdx = i
		}
		if pkt.ID == 124 && pkt.Kind == 0 {
			completeIdx = i
		}
	}
	if guideIdx < 0 || completeIdx < 0 || guideIdx >= completeIdx {
		t.Fatalf("expected NOTI 1362 (%d) before NOTI 124 (%d)", guideIdx, completeIdx)
	}
}

func TestGuideFlagUpdateRetainedPastBodySampleLimit(t *testing.T) {
	if !observedGameRequest(protocol.CmdGuideFlagUpdate) {
		t.Fatalf("expected observedGameRequest(CmdGuideFlagUpdate=%d) == true", protocol.CmdGuideFlagUpdate)
	}
	seen := map[uint16]int{}
	for i := 0; i < BodySampleLimit*3; i++ {
		if !retainRequestBody(protocol.CmdGuideFlagUpdate, seen) {
			t.Fatalf("retainRequestBody(CmdGuideFlagUpdate) stopped retaining at occurrence %d", i+1)
		}
	}
}
