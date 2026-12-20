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
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"
)

func setupAuraTeleportTestSession(t *testing.T, level byte) (*worldSession, *storage.Store) {
	t.Helper()
	const testChecksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "aura_tp.db")})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	acctID, err := st.DevelopmentAccount(ctx, "aura-tp-tester")
	if err != nil {
		t.Fatalf("DevelopmentAccount: %v", err)
	}
	cat := catalog.WorldCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: testChecksum},
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(38, 1): {
				Town: 38, Area: 1, SeriaReturnWarp: true,
				Walkable: [][4]int32{{0, 0, 1000, 600}},
			},
			catalog.AreaKey(40, 0): {
				Town: 40, Area: 0, MinimumLevel: 20,
				Walkable: [][4]int32{{100, 100, 2000, 500}},
			},
			catalog.AreaKey(42, 0): {
				Town: 42, Area: 0, MinimumLevel: 1,
				Walkable: [][4]int32{{100, 100, 800, 400}},
			},
		},
	}
	worldSvc := &world.Service{Store: st, Catalog: cat, Rules: world.Rules{RequirePortalProximity: true, PortalMargin: 48}}
	state, err := json.Marshal(character.State{Level: level, Advancement: 1})
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	state, err = inventory.SaveBag(state, inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatalf("SaveBag: %v", err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "AuraRunner",
		Profession:    0,
		ConfigVersion: testChecksum,
		State:         state,
	}, 10)
	if err != nil {
		t.Fatalf("CreateCharacter: %v", err)
	}
	role.WireID = 1002
	ws := &worldSession{
		service:    worldSvc,
		account:    acctID,
		role:       role,
		level:      level,
		characters: &character.Service{Store: st},
		ai:         &worldAIState{},
	}
	if err := ws.enter(role, storage.WorldPosition{Town: 38, Area: 1, X: 400, Y: 300}); err != nil {
		t.Fatalf("enter: %v", err)
	}
	return ws, st
}

func TestAuraTeleportSoloLiveCapture(t *testing.T) {
	ws, st := setupAuraTeleportTestSession(t, 100)
	raw, err := hex.DecodeString("ffffffffffffffff280000000043073901050000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	var sent []outboundPacket
	send := func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: payload})
		return nil
	}
	if err := ws.handleAuraTeleport(raw, send, func(map[string]any) {}); err != nil {
		t.Fatalf("handleAuraTeleport: %v", err)
	}
	if len(sent) < 3 {
		t.Fatalf("expected ACK 462 + NOTI 23 + NOTI 24, got %+v", sent)
	}
	if sent[0].Kind != 1 || sent[0].ID != protocol.CmdAuraTeleport || hex.EncodeToString(sent[0].Payload) != "01" {
		t.Fatalf("expected ACK 462 [01], got %+v", sent[0])
	}
	if sent[1].Kind != 0 || sent[1].ID != 23 {
		t.Fatalf("expected NOTI 23 second, got %+v", sent[1])
	}
	found24 := false
	for _, p := range sent[2:] {
		if p.Kind == 0 && p.ID == 24 {
			found24 = true
			break
		}
	}
	if !found24 {
		t.Fatalf("expected NOTI 24 in batch: %+v", sent)
	}
	dbPos, err := st.LoadWorld(context.Background(), ws.account, ws.role.ID, storage.WorldPosition{Town: 38, Area: 1, X: 400, Y: 300}, ws.service.Catalog.Source.Checksum)
	if err != nil {
		t.Fatalf("LoadWorld: %v", err)
	}
	if dbPos.Position.Town != 40 || dbPos.Position.Area != 0 || dbPos.Position.X != 1859 || dbPos.Position.Y != 313 {
		t.Fatalf("unexpected persisted position: %+v", dbPos.Position)
	}
}

func TestAuraTeleportToPartyMember(t *testing.T) {
	ws, _ := setupAuraTeleportTestSession(t, 100)
	st := ws.aiState()
	st.mu.Lock()
	mgr := ws.ensureTownAILocked()
	ai := mgr.spawnRandomAI(42, 0, 520, 260)
	targetActor := ai.ActorID
	st.mu.Unlock()

	pkt := make([]byte, 24)
	binary.LittleEndian.PutUint32(pkt[0:4], uint32(targetActor))
	binary.LittleEndian.PutUint32(pkt[4:8], 0xffffffff)
	binary.LittleEndian.PutUint32(pkt[8:12], 0xffffffff)
	pkt[12] = 0xff
	binary.LittleEndian.PutUint16(pkt[13:15], 0xffff)
	binary.LittleEndian.PutUint16(pkt[15:17], 0xffff)
	pkt[17] = 0xff

	var sent []outboundPacket
	send := func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: payload})
		return nil
	}
	if err := ws.handleAuraTeleport(pkt, send, func(map[string]any) {}); err != nil {
		t.Fatalf("handleAuraTeleport party: %v", err)
	}
	if len(sent) == 0 || sent[0].ID != protocol.CmdAuraTeleport || hex.EncodeToString(sent[0].Payload) != "01" {
		t.Fatalf("expected ACK 462 success for party teleport, got %+v", sent)
	}
	if ws.state.Position.Town != 42 || ws.state.Position.Area != 0 || ws.state.Position.X != 520 || ws.state.Position.Y != 260 {
		t.Fatalf("unexpected party teleport position: %+v", ws.state.Position)
	}
}

func TestAuraTeleportLevelRefusal(t *testing.T) {
	ws, _ := setupAuraTeleportTestSession(t, 10)
	raw, _ := hex.DecodeString("ffffffffffffffff280000000043073901050000000000000000000000000000")
	var sent []outboundPacket
	send := func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: payload})
		return nil
	}
	if err := ws.handleAuraTeleport(raw, send, func(map[string]any) {}); err != nil {
		t.Fatalf("handleAuraTeleport level refusal: %v", err)
	}
	if len(sent) != 1 || sent[0].Kind != 1 || sent[0].ID != protocol.CmdAuraTeleport || hex.EncodeToString(sent[0].Payload) != "00080000000000" {
		t.Fatalf("expected 7-byte ACK 462 failure code=8, got %+v", sent)
	}
}
