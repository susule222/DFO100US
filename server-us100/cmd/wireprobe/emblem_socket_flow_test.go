package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"

	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func newEmblemTestWorldSession(t *testing.T, bag inventory.Bag) (*worldSession, *storage.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "emblem.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	bag.Version = "ordinary-bag-v1"
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 10, "name": "SocketMage", "profession": 2,
			"config_version": "abababababababababababababababababababababababababababababababab",
			"state": map[string]any{
				"level":      100,
				"attributes": map[string]any{"[hp max]": 1000, "[mp max]": 1000},
				"inventory":  bag,
			},
		})
	})
	if err != nil {
		t.Fatalf("seed character: %v", err)
	}
	roles, err := store.Characters(ctx, 42)
	if err != nil || len(roles) != 1 {
		t.Fatalf("store.Characters: roles=%d err=%v", len(roles), err)
	}
	role := roles[0]
	role.WireID = 10
	return &worldSession{characters: &character.Service{Store: store}, role: role}, store
}

func TestAddAvatarSocketAndUseEmblemEndToEnd(t *testing.T) {
	const (
		skinTemplate      uint32 = 42215
		generatorTemplate uint32 = 50002361 // Skin Avatar Socket Generator ([action type] [add avatar socket] 3)
		emblem1Template   uint32 = 2500001
		emblem2Template   uint32 = 2500002
	)
	seedBag := inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 72, Template: generatorTemplate, Amount: 2},
			{Slot: 289, Template: emblem1Template, Amount: 3},
			{Slot: 290, Template: emblem2Template, Amount: 1},
		},
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: skinTemplate},
		},
	}
	ws, store := newEmblemTestWorldSession(t, seedBag)

	// 1. CMD 206: open 2 Multi-color sockets on Skin Avatar at Space 1 slot 0 using generator at Space 0 slot 72.
	req206 := make([]byte, 8)
	binary.LittleEndian.PutUint16(req206[0:2], 0)
	binary.LittleEndian.PutUint32(req206[2:6], skinTemplate)
	binary.LittleEndian.PutUint16(req206[6:8], 72)

	plan, code, err := ws.handleAddAvatarSocket(req206, append([]byte{0x01, 0xce, 0x00, 0x01}, req206...))
	if err != nil || code != 0 {
		t.Fatalf("handleAddAvatarSocket failed: code=0x%x err=%v", code, err)
	}
	if len(plan) != 3 {
		t.Fatalf("expected 3 outbound packets (NOTI14 space1, ACK206, NOTI14 space0), got %d", len(plan))
	}
	if plan[0].Kind != 0 || plan[0].ID != 14 || plan[0].Payload[0] != 1 {
		t.Fatalf("packet 0 should be NOTI 14 space 1, got %+v", plan[0])
	}
	wantSockets := protocol.AvatarEmblemSockets{
		{Color: protocol.EmblemColorMulti},
		{Color: protocol.EmblemColorMulti},
	}
	if !bytes.Contains(plan[0].Payload, wantSockets.EncodeTrailer()) {
		t.Fatalf("NOTI 14 space 1 missing expected 30-byte multi-color socket trailer")
	}
	if plan[1].Kind != 1 || plan[1].ID != protocol.CmdAddAvatarSocket || !bytes.Equal(plan[1].Payload, protocol.AddAvatarSocketSuccess(0, 72)) {
		t.Fatalf("unexpected ACK 206 packet: %+v", plan[1])
	}
	if plan[2].Kind != 0 || plan[2].ID != 14 || plan[2].Payload[0] != 0 {
		t.Fatalf("packet 2 should be NOTI 14 space 0, got %+v", plan[2])
	}

	// Verify persisted state: generator decremented to 1, avatar has 2 Multi-color sockets.
	bagAfter, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	if len(bagAfter.Avatars) != 1 || bagAfter.Avatars[0].AvatarEmblems() != wantSockets {
		t.Fatalf("persisted avatar sockets = %+v, want %+v", bagAfter.Avatars[0].AvatarEmblems(), wantSockets)
	}
	if bagAfter.Items[0].Slot != 72 || bagAfter.Items[0].Amount != 1 {
		t.Fatalf("expected generator amount 1 at slot 72, got %+v", bagAfter.Items[0])
	}

	// 2. Idempotent replay of exact same frame must NOT consume a second generator!
	if _, code2, err2 := ws.handleAddAvatarSocket(req206, append([]byte{0x01, 0xce, 0x00, 0x01}, req206...)); err2 != nil || code2 != 0 {
		t.Fatalf("idempotent replay failed: code=0x%x err=%v", code2, err2)
	}
	bagReplay, _ := inventory.ReadBag(ws.role.State)
	if bagReplay.Items[0].Amount != 1 {
		t.Fatalf("idempotent replay consumed extra generator: amount=%d", bagReplay.Items[0].Amount)
	}

	// 3. Re-applying generator with a new frame to the already-socketed avatar must refuse with 0x16.
	if _, code3, err3 := ws.handleAddAvatarSocket(req206, append([]byte{0x01, 0xce, 0x00, 0x02}, req206...)); err3 == nil || code3 != 0x16 {
		t.Fatalf("expected 0x16 refusal on already-socketed avatar, got code=0x%x err=%v", code3, err3)
	}

	// 4. CMD 201: socket emblem1 into socket 0 and emblem2 into socket 1 on Space 1 slot 0.
	req201 := make([]byte, 24)
	req201[0] = 1
	binary.LittleEndian.PutUint16(req201[1:3], 0)
	binary.LittleEndian.PutUint32(req201[3:7], skinTemplate)
	req201[7] = 2
	binary.LittleEndian.PutUint16(req201[8:10], 289)
	binary.LittleEndian.PutUint32(req201[10:14], emblem1Template)
	req201[14] = 0
	binary.LittleEndian.PutUint16(req201[15:17], 290)
	binary.LittleEndian.PutUint32(req201[17:21], emblem2Template)
	req201[21] = 1

	plan201, code201, err201 := ws.handleUseEmblem(req201, append([]byte{0x01, 0xc9, 0x00, 0x03}, req201...))
	if err201 != nil || code201 != 0 {
		t.Fatalf("handleUseEmblem failed: code=0x%x err=%v", code201, err201)
	}
	if len(plan201) != 3 {
		t.Fatalf("expected 3 outbound packets for space 1 use_emblem, got %d", len(plan201))
	}
	wantSocketed := protocol.AvatarEmblemSockets{
		{Color: protocol.EmblemColorMulti, Emblem: emblem1Template},
		{Color: protocol.EmblemColorMulti, Emblem: emblem2Template},
	}
	if !bytes.Contains(plan201[0].Payload, wantSocketed.EncodeTrailer()) {
		t.Fatalf("NOTI 14 space 1 missing updated socketed emblem trailer")
	}
	wantAck201 := protocol.UseEmblemSuccess([]protocol.UseEmblemAckEntry{
		{EmblemSlot: 289, RemainingAmount: 2},
		{EmblemSlot: 290, RemainingAmount: 0},
	})
	if plan201[1].Kind != 1 || plan201[1].ID != protocol.CmdUseEmblem || !bytes.Equal(plan201[1].Payload, wantAck201) {
		t.Fatalf("unexpected ACK 201 payload: got %x want %x", plan201[1].Payload, wantAck201)
	}

	// Verify persisted state after socketing: emblem1 has 2 left, emblem2 deleted, avatar has both emblems.
	bagSock, _ := inventory.ReadBag(ws.role.State)
	if bagSock.Avatars[0].AvatarEmblems() != wantSocketed {
		t.Fatalf("persisted socketed emblems = %+v, want %+v", bagSock.Avatars[0].AvatarEmblems(), wantSocketed)
	}
	var found289, found290 bool
	for _, it := range bagSock.Items {
		if it.Slot == 289 {
			found289 = true
			if it.Amount != 2 {
				t.Fatalf("slot 289 remaining = %d, want 2", it.Amount)
			}
		}
		if it.Slot == 290 {
			found290 = true
		}
	}
	if !found289 || found290 {
		t.Fatalf("unexpected Space 0 emblem state: found289=%v found290=%v", found289, found290)
	}

	// 5. Verify relog persistence for worn avatar in ActorWornUS224 (NOTI 2 mode 1) and Space 3 WornPayload.
	bagSock.WornAvatars = []inventory.BagEquipment{{
		Slot:          8,
		Template:      skinTemplate,
		EmblemSockets: bagSock.Avatars[0].EmblemSockets,
	}}
	bagSock.Avatars = nil
	wornState, err := inventory.SaveBag(ws.role.State, bagSock)
	if err != nil {
		t.Fatalf("SaveBag worn: %v", err)
	}
	ws.role.State = wornState
	wornBody, err := inventory.WornPayload(ws.role.State)
	if err != nil {
		t.Fatalf("WornPayload: %v", err)
	}
	if !bytes.Contains(wornBody, wantSocketed.EncodeTrailer()) {
		t.Fatal("WornPayload missing persisted avatar emblem trailer")
	}
	charSvc := &character.Service{Store: store}
	entryStats, err := charSvc.EntryAdditionStatsUS100(ws.role)
	if err != nil {
		t.Fatalf("EntryAdditionStatsUS100: %v", err)
	}
	if !bytes.Contains(entryStats, wantSocketed.EncodeTrailer()) {
		t.Fatal("EntryAdditionStats (NOTI 2 mode-1) missing persisted avatar emblem trailer")
	}

	// 6. CMD 201 on a Worn Avatar (Space 3 slot 8) replaces socket 0 emblem and emits statusRecalcPacket.
	ws.role, _, err = store.CommitCharacterEvent(context.Background(), ws.role.AccountID, ws.role.ID, ws.role.ConfigVersion, "equip-skin-for-test", "test", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		return wornState, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatalf("commit worn skin: %v", err)
	}
	ws.role.WireID = 10

	req201Worn := make([]byte, 16)
	req201Worn[0] = 3
	binary.LittleEndian.PutUint16(req201Worn[1:3], 8)
	binary.LittleEndian.PutUint32(req201Worn[3:7], skinTemplate)
	req201Worn[7] = 1
	binary.LittleEndian.PutUint16(req201Worn[8:10], 289)
	binary.LittleEndian.PutUint32(req201Worn[10:14], emblem1Template)
	req201Worn[14] = 1 // overwrite socket 1 with emblem1

	planWorn, codeWorn, errWorn := ws.handleUseEmblem(req201Worn, append([]byte{0x01, 0xc9, 0x00, 0x04}, req201Worn...))
	if errWorn != nil || codeWorn != 0 {
		t.Fatalf("handleUseEmblem(worn) failed: code=0x%x err=%v", codeWorn, errWorn)
	}
	if len(planWorn) != 4 {
		t.Fatalf("expected 4 packets for worn avatar use_emblem (NOTI14 space3, ACK201, NOTI14 space0, statusRecalc), got %d", len(planWorn))
	}
	if planWorn[0].Payload[0] != 3 {
		t.Fatalf("expected NOTI 14 space 3, got space %d", planWorn[0].Payload[0])
	}
	bagWornAfter, _ := inventory.ReadBag(ws.role.State)
	if bagWornAfter.WornAvatars[0].AvatarEmblems()[1].Emblem != emblem1Template {
		t.Fatalf("expected worn avatar socket 1 emblem=%d, got %+v", emblem1Template, bagWornAfter.WornAvatars[0].AvatarEmblems())
	}
}

func TestUseEmblemRefusesUnopenedSocketAndInvalidEmblem(t *testing.T) {
	seedBag := inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 72, Template: 50002361, Amount: 1},
			{Slot: 289, Template: 2500001, Amount: 1},
		},
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: 42215}, // no sockets opened yet
		},
	}
	ws, _ := newEmblemTestWorldSession(t, seedBag)

	req := make([]byte, 16)
	req[0] = 1
	binary.LittleEndian.PutUint16(req[1:3], 0)
	binary.LittleEndian.PutUint32(req[3:7], 42215)
	req[7] = 1
	binary.LittleEndian.PutUint16(req[8:10], 289)
	binary.LittleEndian.PutUint32(req[10:14], 2500001)
	req[14] = 0

	if _, code, err := ws.handleUseEmblem(req, append([]byte{0x01, 0xc9, 0x00, 0x05}, req...)); err == nil || code != 0x04 {
		t.Fatalf("expected 0x04 refusal on unopened socket, got code=0x%x err=%v", code, err)
	}
}

func TestUseEmblemOnDefaultSocketedRareCloneCoat(t *testing.T) {
	const (
		rareCoatTemplate uint32 = 42609   // Rare Clone Coat: auto-backfilled 1x Platinum + 2x Green
		platEmblem       uint32 = 2500001 // valid avatar emblem
		greenEmblem      uint32 = 2500002
	)
	seedBag := inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 289, Template: platEmblem, Amount: 1},
			{Slot: 290, Template: greenEmblem, Amount: 2},
		},
		WornAvatars: []inventory.BagEquipment{
			{Slot: 4, Template: rareCoatTemplate}, // no saved sockets -> ReadBag auto-backfills Platinum + 2x Green
		},
	}
	ws, store := newEmblemTestWorldSession(t, seedBag)

	// CMD 201 on Space 3 slot 4: socket 0 (Platinum) + sockets 1 & 2 (Green).
	req := make([]byte, 32)
	req[0] = 3
	binary.LittleEndian.PutUint16(req[1:3], 4)
	binary.LittleEndian.PutUint32(req[3:7], rareCoatTemplate)
	req[7] = 3
	binary.LittleEndian.PutUint16(req[8:10], 289)
	binary.LittleEndian.PutUint32(req[10:14], platEmblem)
	req[14] = 0
	binary.LittleEndian.PutUint16(req[15:17], 290)
	binary.LittleEndian.PutUint32(req[17:21], greenEmblem)
	req[21] = 1
	binary.LittleEndian.PutUint16(req[22:24], 290)
	binary.LittleEndian.PutUint32(req[24:28], greenEmblem)
	req[28] = 2

	plan, code, err := ws.handleUseEmblem(req, append([]byte{0x01, 0xc9, 0x00, 0x06}, req...))
	if err != nil || code != 0 {
		t.Fatalf("handleUseEmblem(rare coat) failed: code=0x%x err=%v", code, err)
	}
	wantSockets := protocol.AvatarEmblemSockets{
		{Color: protocol.EmblemColorPlatinum, Emblem: platEmblem},
		{Color: protocol.EmblemColorGreen, Emblem: greenEmblem},
		{Color: protocol.EmblemColorGreen, Emblem: greenEmblem},
	}
	if !bytes.Contains(plan[0].Payload, wantSockets.EncodeTrailer()) {
		t.Fatal("NOTI 14 space 3 missing Rare Clone Coat Platinum+2xGreen emblem trailer")
	}
	bagAfter, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	if bagAfter.WornAvatars[0].AvatarEmblems() != wantSockets {
		t.Fatalf("persisted Rare Clone Coat sockets = %+v, want %+v", bagAfter.WornAvatars[0].AvatarEmblems(), wantSockets)
	}
	charSvc := &character.Service{Store: store}
	entryStats, err := charSvc.EntryAdditionStatsUS100(ws.role)
	if err != nil {
		t.Fatalf("EntryAdditionStatsUS100: %v", err)
	}
	if !bytes.Contains(entryStats, wantSockets.EncodeTrailer()) {
		t.Fatal("EntryAdditionStatsUS100 missing Rare Clone Coat Platinum+2xGreen emblem trailer")
	}
}

func TestUseEmblemSocketsLinglongEmblem490706359(t *testing.T) {
	const (
		avatarTemplate uint32 = 42215
		linglongMAtk   uint32 = 490706359
	)
	seedBag := inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 289, Template: linglongMAtk, Amount: 1},
		},
		WornAvatars: []inventory.BagEquipment{
			{
				Slot:     0,
				Template: avatarTemplate,
				EmblemSockets: &protocol.AvatarEmblemSockets{
					{Color: protocol.EmblemColorBlue},
				},
			},
		},
	}
	ws, _ := newEmblemTestWorldSession(t, seedBag)

	req := make([]byte, 16)
	req[0] = 3
	binary.LittleEndian.PutUint16(req[1:3], 0)
	binary.LittleEndian.PutUint32(req[3:7], avatarTemplate)
	req[7] = 1
	binary.LittleEndian.PutUint16(req[8:10], 289)
	binary.LittleEndian.PutUint32(req[10:14], linglongMAtk)
	req[14] = 0

	plan, code, err := ws.handleUseEmblem(req, append([]byte{0x01, 0xc9, 0x00, 0x07}, req...))
	if err != nil || code != 0 {
		t.Fatalf("handleUseEmblem(490706359) failed: code=0x%x err=%v", code, err)
	}
	wantSockets := protocol.AvatarEmblemSockets{
		{Color: protocol.EmblemColorBlue, Emblem: linglongMAtk},
	}
	if !bytes.Contains(plan[0].Payload, wantSockets.EncodeTrailer()) {
		t.Fatal("NOTI 14 space 3 missing Linglong emblem 490706359 trailer")
	}
	bagAfter, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	if len(bagAfter.Items) != 0 {
		t.Fatalf("expected consumed Linglong emblem 490706359 removed from emblem tab, got %+v", bagAfter.Items)
	}
	if bagAfter.WornAvatars[0].AvatarEmblems() != wantSockets {
		t.Fatalf("persisted avatar sockets = %+v, want %+v", bagAfter.WornAvatars[0].AvatarEmblems(), wantSockets)
	}
}
