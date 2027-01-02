package main

import (
	"bytes"
	"context"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func makeBuffRegPayload(skillID uint16, switchSlot, invSpace byte, invSlot uint16) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint16(p[0:2], skillID)
	p[2] = switchSlot
	p[3] = invSpace
	binary.LittleEndian.PutUint16(p[4:6], invSlot)
	return p
}

func makeBuffInspectPayload(actorID uint16) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint16(p[0:2], actorID)
	return p
}

func makeBuffTestCharState(t *testing.T, bag inventory.Bag) json.RawMessage {
	t.Helper()
	base := character.State{
		Level:      100,
		Experience: 0,
		Attributes: map[string]float32{
			"[hp max]":           1000,
			"[mp max]":           1000,
			"[physical attack]":  100,
			"[physical defense]": 100,
			"[magical attack]":   100,
			"[magical defense]":  100,
		},
	}
	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	out, err := inventory.SaveBag(raw, bag)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBuffEnhancementFullLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "buff_enh.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "buff-enh-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"

	var platEmblem protocol.AvatarEmblemSockets
	platEmblem[0] = protocol.AvatarEmblemSocket{Color: protocol.EmblemColorPlatinum, Emblem: 10300915}
	platEmblem[1] = protocol.AvatarEmblemSocket{Color: protocol.EmblemColorGreen, Emblem: 10300887}

	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 100290001, Durability: 30, Upgrade: 12},
			{Slot: 12, Template: 100290002, Durability: 30, Upgrade: 7},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 17, Template: 100290017, Durability: 30, Upgrade: 10},
			{Slot: 26, Template: 100400026, CreatureID: 9001},
		},
		Avatars: []inventory.BagEquipment{
			{Slot: 3, Template: 101550001, EmblemSockets: &platEmblem},
		},
		WornAvatars: []inventory.BagEquipment{
			{Slot: 5, Template: 101550005, EmblemSockets: &platEmblem},
		},
		Creatures: []inventory.BagEquipment{
			{Slot: 2, Template: 100400002, CreatureID: 9002},
		},
	}

	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "BuffMain",
		Profession:    0,
		ConfigVersion: checksum,
		State:         makeBuffTestCharState(t, bag),
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 101

	vaultSvc := &inventory.VaultService{
		Store: store,
		Rules: inventory.VaultRules{
			SourceSHA256:  checksum,
			InitialSlots:  24,
			VerifiedSlots: []uint16{8, 24, 40},
		},
	}
	// Seed Personal Safe I (space 2) slot 0 and Account Vault (space 0x0c) slot 1.
	pvItems, err := inventory.MarshalVaultItems([]inventory.VaultItem{
		{Slot: 0, Template: 100290100, IsEquipment: true, Durability: 30, Upgrade: 11},
	})
	if err != nil {
		t.Fatal(err)
	}
	avItems, err := inventory.MarshalVaultItems([]inventory.VaultItem{
		{Slot: 1, Template: 100290200, IsEquipment: true, Durability: 30, Upgrade: 9},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := store.CommitVaultOp(ctx, acctID, role.ID, 24, checksum, checksum, "seed-buff-vaults", "test", func(r storage.Character, pv storage.VaultState, av storage.AccountVaultState) (json.RawMessage, storage.VaultState, storage.AccountVaultState, json.RawMessage, error) {
		pv.Items = pvItems
		av.Slots = 24
		av.Items = avItems
		return r.State, pv, av, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}

	hub := newWorldHub()
	charSvc := &character.Service{Store: store}
	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: charSvc,
		vaults:     vaultSvc,
		hub:        hub,
	}
	hub.mu.Lock()
	hub.byActor[role.WireID] = w
	hub.bySession[w] = role.WireID
	hub.mu.Unlock()

	reg := func(tag string, skillID uint16, switchSlot, invSpace byte, invSlot uint16) []outboundPacket {
		t.Helper()
		p := makeBuffRegPayload(skillID, switchSlot, invSpace, invSlot)
		raw := append([]byte(tag), p...)
		pkts, err := w.handleBuffEnhancementRegister(ctx, raw, p)
		if err != nil {
			t.Fatalf("%s failed: %v", tag, err)
		}
		return pkts
	}

	// 1. Register Buff skill (290 = 双魂共鸣).
	pkts := reg("skill-on", 290, protocol.BuffSwitchSlotNone, protocol.BuffSwitchSpaceNone, protocol.BuffSwitchInvSlotNone)
	if len(pkts) != 1 || !bytes.Equal(pkts[0].Payload, []byte{1}) {
		t.Fatalf("skill register ACK = %+v, want [1]", pkts)
	}

	// 2. Register across Space 0, Space 3 (worn equip/avatar/creature), Space 1 (avatar bag),
	//    Space 7 (creature bag), Space 2 (Personal Safe I), and Space 0x0c (Account Vault).
	cases := []struct {
		tag        string
		switchSlot byte
		invSpace   byte
		invSlot    uint16
	}{
		{"bag-equip", 0x0c, 0, 9},
		{"worn-equip", 0x11, 3, 17},
		{"worn-avatar", 0x05, 3, 5},
		{"worn-creature", 0x1a, 3, 26},
		{"bag-avatar", 0x03, 1, 3},
		{"bag-creature", 0x1b, 7, 2},
		{"safe1-equip", 0x0e, 2, 0},
		{"acct-vault-equip", 0x0f, 0x0c, 1},
	}
	for _, tc := range cases {
		res := reg(tc.tag, 290, tc.switchSlot, tc.invSpace, tc.invSlot)
		if len(res) != 1 || !bytes.Equal(res[0].Payload, []byte{1}) {
			t.Fatalf("%s ACK = %+v, want [1]", tc.tag, res)
		}
	}

	// 3. Reject registering an empty/nonexistent slot without corrupting persisted state.
	refused := reg("empty-slot", 290, 0x10, 0, 50)
	if len(refused) != 1 || !bytes.Equal(refused[0].Payload, []byte{0, 1, 0}) {
		t.Fatalf("empty slot ACK = %+v, want [0 1 0]", refused)
	}
	st, err := inventory.ReadBuffEnhancement(w.role.State)
	if err != nil || st.SkillID != 290 || len(st.Slots) != len(cases) {
		t.Fatalf("unexpected state after refused register: %+v err=%v", st, err)
	}

	// 4. Unregister switchSlot 0x1b (bag-creature); skill and other 7 slots remain.
	unreg := reg("unreg-1b", 290, 0x1b, protocol.BuffSwitchSpaceNone, protocol.BuffSwitchInvSlotNone)
	if len(unreg) != 1 || !bytes.Equal(unreg[0].Payload, []byte{1}) {
		t.Fatalf("unreg ACK = %+v, want [1]", unreg)
	}
	st, _ = inventory.ReadBuffEnhancement(w.role.State)
	if len(st.Slots) != len(cases)-1 {
		t.Fatalf("expected %d slots after unregister, got %d", len(cases)-1, len(st.Slots))
	}

	// 5. Toggle skill off (0) and back on (290) without losing registered items.
	reg("skill-off", 0, protocol.BuffSwitchSlotNone, protocol.BuffSwitchSpaceNone, protocol.BuffSwitchInvSlotNone)
	st, _ = inventory.ReadBuffEnhancement(w.role.State)
	if st.SkillID != 0 || len(st.Slots) != len(cases)-1 {
		t.Fatalf("skill-off lost slots: %+v", st)
	}
	reg("skill-re-on", 290, protocol.BuffSwitchSlotNone, protocol.BuffSwitchSpaceNone, protocol.BuffSwitchInvSlotNone)

	// 6. Login restore emits NOTI 1361 with skill 290 and all 7 valid slots.
	restoredRole, noti1361 := buffEnhancementRestoreOnEntry(ctx, store, vaultSvc, w.role)
	w.role = restoredRole
	if len(noti1361) != 3+7*5 || binary.LittleEndian.Uint16(noti1361[0:2]) != 290 || noti1361[2] != 7 {
		t.Fatalf("NOTI 1361 bad header/len: len=%d skill=%d count=%d", len(noti1361), binary.LittleEndian.Uint16(noti1361[0:2]), noti1361[2])
	}

	// 7. CMD 19 move remap: swap Space 0 slot 9 <-> slot 12 in bag + sync emits NOTI 1360 (action=1).
	swapBag := func(a, b uint16) {
		t.Helper()
		cb, err := inventory.ReadBag(w.role.State)
		if err != nil {
			t.Fatal(err)
		}
		for i := range cb.Equipment {
			if cb.Equipment[i].Slot == a {
				cb.Equipment[i].Slot = b
			} else if cb.Equipment[i].Slot == b {
				cb.Equipment[i].Slot = a
			}
		}
		nextRaw, err := inventory.SaveBag(w.role.State, cb)
		if err != nil {
			t.Fatal(err)
		}
		swRole, _, err := store.CommitCharacterEvent(ctx, acctID, role.ID, checksum, "test-swap-9-12", "test", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			return nextRaw, json.RawMessage(`{}`), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		swRole.WireID = role.WireID
		w.role = swRole
	}
	swapBag(9, 12)
	moveSync := w.syncBuffEnhancementAfterMove(ctx, 0, 9, 0, 12)
	if len(moveSync) != 1 || moveSync[0].ID != protocol.NotiBuffEnhancementUpdate {
		t.Fatalf("expected NOTI 1360 after move, got %+v", moveSync)
	}
	if !bytes.Equal(moveSync[0].Payload, []byte{1, 1, 0x0c, 0, 12, 0}) {
		t.Fatalf("move NOTI 1360 = %x, want 01010c000c00", moveSync[0].Payload)
	}

	// 8. CMD 20 sort remap: simulate Space 0 sorting slot 12 -> slot 9.
	prevSortState := w.role.State
	curBag, _ := inventory.ReadBag(w.role.State)
	for i := range curBag.Equipment {
		if curBag.Equipment[i].Slot == 12 {
			curBag.Equipment[i].Slot = 9
		} else if curBag.Equipment[i].Slot == 9 {
			curBag.Equipment[i].Slot = 12
		}
	}
	sortedState, err := inventory.SaveBag(w.role.State, curBag)
	if err != nil {
		t.Fatal(err)
	}
	sortedRole, _, err := store.CommitCharacterEvent(ctx, acctID, role.ID, checksum, "test-sort-9-12", "test", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		return sortedState, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sortedRole.WireID = role.WireID
	w.role = sortedRole
	sortSync := w.syncBuffEnhancementAfterSort(ctx, prevSortState, nil, 0)
	if len(sortSync) != 1 || sortSync[0].ID != protocol.NotiBuffEnhancementUpdate {
		t.Fatalf("expected NOTI 1360 after sort, got %+v", sortSync)
	}
	if !bytes.Equal(sortSync[0].Payload, []byte{1, 1, 0x0c, 0, 9, 0}) {
		t.Fatalf("sort NOTI 1360 = %x, want 01010c000900", sortSync[0].Payload)
	}

	// 9. Inspect CMD 1492 -> ACK 1492 for self & Town AI (empty).
	inspectPkts, err := w.handleBuffEnhancementInspect(ctx, makeBuffInspectPayload(role.WireID))
	if err != nil || len(inspectPkts) != 1 || inspectPkts[0].ID != protocol.CmdBuffEnhancementInspect {
		t.Fatalf("ACK 1492 self failed: pkts=%+v err=%v", inspectPkts, err)
	}
	ack := inspectPkts[0].Payload
	if ack[0] != 1 || binary.LittleEndian.Uint16(ack[1:3]) != role.WireID ||
		binary.LittleEndian.Uint16(ack[3:5]) != 290 || ack[5] != 7 {
		t.Fatalf("ACK 1492 header mismatch: %x", ack[:6])
	}
	// Verify avatar emblem trailer (10300915) survived inside ACK 1492.
	var embBytes [4]byte
	binary.LittleEndian.PutUint32(embBytes[:], 10300915)
	if !bytes.Contains(ack, embBytes[:]) {
		t.Fatal("ACK 1492 missing avatar platinum emblem trailer 10300915")
	}
	aiInspect, err := w.handleBuffEnhancementInspect(ctx, makeBuffInspectPayload(25000))
	if err != nil || !bytes.Equal(aiInspect[0].Payload, []byte{1, 0xa8, 0x61, 0, 0, 0}) {
		t.Fatalf("ACK 1492 AI = %+v err=%v", aiInspect, err)
	}

	// 10. Peer NOTI 2 mode 1 includes switching block while local EntryAdditionStatsUS100 stays empty.
	localAdd, err := charSvc.EntryAdditionStatsUS100(w.role)
	if err != nil {
		t.Fatal(err)
	}
	peerAdd, ok := w.realUserAdditionPacket()
	if !ok {
		t.Fatal("expected peer addition packet")
	}
	swBlk := w.buildBuffEnhancementSwitchingBlock(ctx, w.role, vaultSvc)
	if len(peerAdd.Payload)-len(localAdd) != len(swBlk)-3 {
		t.Fatalf("peer NOTI 2 delta=%d want %d", len(peerAdd.Payload)-len(localAdd), len(swBlk)-3)
	}
	if !bytes.Contains(peerAdd.Payload, swBlk) {
		t.Fatal("peer NOTI 2 missing switching block")
	}

	// 11. Delete/prune: removing Space 0 slot 9 emits NOTI 1360 Action=0 clear for switchSlot 0x0c.
	curBag, _ = inventory.ReadBag(w.role.State)
	keptEq := curBag.Equipment[:0]
	for _, eq := range curBag.Equipment {
		if eq.Slot != 9 {
			keptEq = append(keptEq, eq)
		}
	}
	curBag.Equipment = keptEq
	afterDel, err := inventory.SaveBag(w.role.State, curBag)
	if err != nil {
		t.Fatal(err)
	}
	// Persist deletion via store so CommitCharacterEvent inside prune sees updated bag.
	delRole, _, err := store.CommitCharacterEvent(ctx, acctID, role.ID, checksum, "test-delete-slot9", "test", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		return afterDel, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	delRole.WireID = role.WireID
	w.role = delRole
	pruneSync := w.pruneBuffEnhancementAndNotify(ctx)
	if len(pruneSync) != 1 || !bytes.Equal(pruneSync[0].Payload, []byte{1, 0, 0x0c, protocol.BuffSwitchSpaceNone, 0xff, 0xff}) {
		t.Fatalf("prune NOTI 1360 = %+v, want clear switchSlot 0x0c", pruneSync)
	}
}
