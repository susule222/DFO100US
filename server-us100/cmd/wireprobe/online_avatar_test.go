package main

import (
	"context"
	"dfolan/internal/admin"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOnlineAvatarGrantPushAndEquip(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "avatar.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "avatar-gm-test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join("..", "..", "configs", "us100")
	items, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), items.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	wearRules, err := inventory.LoadWearRules(filepath.Join(cfg, "rules.wear.json"), items.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters(filepath.Join(cfg, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{AccountID: account, Name: "stylish", ConfigVersion: items.Source.Checksum, State: json.RawMessage(`{"level":1}`)}, 10)
	if err != nil {
		t.Fatal(err)
	}

	w := worldSession{role: role, loot: &loot.Service{Store: store, Catalog: items}}
	w.role.WireID = 91
	var hub gmSessions
	ch := make(chan struct{}, 1)
	hub.bind(ch, role.ID, hub.beforeSelect())

	svc := admin.Service{Store: store, Awarder: &inventory.Awarder{Catalog: items, Rules: rules, Equipment: gear}}
	if err = os.Mkdir(filepath.Join(dir, "pending"), 0700); err != nil {
		t.Fatal(err)
	}
	opBody, _ := json.Marshal(map[string]any{
		"action":       "avatar",
		"character_id": role.ID,
		"avatar_ids":   []uint32{114550006, 114500000, 106590227},
		"reason":       "时装试衣间发放",
	})
	if err = os.WriteFile(filepath.Join(dir, "pending", "11111111111111111111111111111111.json"), opBody, 0600); err != nil {
		t.Fatal(err)
	}
	if err = admin.DrainAndNotify(dir, &svc, account, hub.committed); err != nil {
		t.Fatal(err)
	}
	if len(ch) != 1 {
		t.Fatal("online session was not notified on avatar grant")
	}
	<-ch

	var packets [][]byte
	send := func(kind byte, id uint16, p []byte) error {
		if kind == 0 && id == 14 {
			packets = append(packets, append([]byte(nil), p...))
		}
		return nil
	}
	if err = w.syncGrantedBag(account, role.ID, send, func(map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	// Must have sent space 0 AND space 1 (Avatar Inventory) NOTI14 updates!
	var avatarPkt []byte
	for _, p := range packets {
		if len(p) > 0 && p[0] == 1 {
			avatarPkt = p
		}
	}
	if avatarPkt == nil {
		t.Fatalf("missing NOTI14 space 1 avatar push; got %d packets", len(packets))
	}
	if binary.LittleEndian.Uint16(avatarPkt[1:3]) != 3 || len(avatarPkt) != 3+3*(177+8+protocol.AvatarEmblemTrailerSize) {
		t.Fatalf("unexpected US224 NOTI14 space 1 layout: len=%d", len(avatarPkt))
	}

	// Verify NOTI13 login restore payload for space 1 (177 + 8 + 30 bytes per default-socketed avatar row)
	restore, err := inventory.AvatarPayload(w.role.State)
	if err != nil || restore[0] != 1 || binary.LittleEndian.Uint16(restore[1:3]) != inventory.AvatarBagCapacity || binary.LittleEndian.Uint16(restore[3:5]) != 3 || len(restore) != 5+3*(177+8+protocol.AvatarEmblemTrailerSize) {
		t.Fatalf("unexpected NOTI13 space 1 restore: err=%v len=%d", err, len(restore))
	}

	// Verify equipping avatar from space 1 slot 0 -> space 3 slot 0 (hat)
	wearSvc := &inventory.WearService{Store: store, Catalog: gear, Professions: chars, BagRules: rules, Rules: wearRules}
	saved, _, err := wearSvc.Move(ctx, w.role, "equip-avatar-1", protocol.ItemMoveRequest{
		SourceList:      1,
		SourceSlot:      0,
		SourceItem:      114550006,
		DestinationList: 3,
		DestinationSlot: 0,
		Count:           1,
		Selection:       0xffffffff,
	})
	if err != nil {
		t.Fatal("equip avatar failed:", err)
	}
	b, err := inventory.ReadBag(saved.State)
	if err != nil || len(b.Avatars) != 2 || len(b.WornAvatars) != 1 || b.WornAvatars[0].Template != 114550006 {
		t.Fatalf("unexpected bag after avatar equip: %+v err=%v", b, err)
	}
	w.role = saved
	var moves equipmentSession
	for i, step := range []struct {
		from, to byte
		src, dst uint16
		want     byte
	}{{3, 1, 0, 5, 0}, {1, 3, 5, 0, 1}} {
		p := make([]byte, 29)
		p[0], p[11] = step.from, step.to
		binary.LittleEndian.PutUint16(p[1:], step.src)
		binary.LittleEndian.PutUint16(p[12:], step.dst)
		binary.LittleEndian.PutUint32(p[3:], 114550006)
		binary.LittleEndian.PutUint32(p[7:], 1)
		binary.LittleEndian.PutUint32(p[22:], 0xffffffff)
		plan, err := moves.handle(wearSvc, &w, p, p)
		if err != nil || len(plan) != 5 || plan[0].ID != 19 || plan[1].ID != 14 || plan[2].ID != 14 || plan[3].Kind != 0 || plan[3].ID != protocol.AdventurerFameNotiID || plan[4].Kind != 0 || plan[4].ID != 2 || plan[4].Name != "town_appearance_updated" {
			t.Fatalf("step %d: plan=%v err=%v", i, plan, err)
		}
		latest, err := inventory.ReadBag(w.role.State)
		if err != nil || len(latest.WornAvatars) != int(step.want) {
			t.Fatalf("step %d: worn state %v / %v", i, latest.WornAvatars, err)
		}
		if step.want == 1 && latest.WornAvatars[0].Template != 114550006 {
			t.Fatal("wrong re-equipped hat")
		}
		gotActor := binary.LittleEndian.Uint16(plan[3].Payload[0:2])
		gotFame := binary.LittleEndian.Uint32(plan[3].Payload[4:8])
		wantFame := gear.BagAdventurerFame(latest)
		if gotActor != w.role.WireID || gotFame != wantFame || (step.want == 0 && gotFame != 0) || (step.want == 1 && gotFame == 0) {
			t.Fatalf("step %d: fame pkt actor=%d fame=%d want=%d", i, gotActor, gotFame, wantFame)
		}
		eqCountOffset := 138 + len(w.role.Name) + 5
		if gotCount := plan[4].Payload[eqCountOffset]; gotCount != step.want {
			t.Fatalf("step %d: mode-0 appearance count=%d want=%d", i, gotCount, step.want)
		}
	}
}

func TestCloneAvatarEquipInheritUnequipAndReloginAppearance(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "clone_avatar.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := store.DevelopmentAccount(ctx, "cloneuser")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join("..", "..", "configs", "us100")
	charCat, err := catalog.LoadCharacters(filepath.Join(cfg, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), charCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	wearRules, err := inventory.LoadWearRules(filepath.Join(cfg, "rules.wear.json"), charCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	charSvc := &character.Service{
		Store:     store,
		Catalog:   charCat,
		Rules:     character.Rules{MaxCharacters: 4, InitialLevel: 1},
		Equipment: gear,
		V224:      true,
	}
	wearSvc := &inventory.WearService{
		Store:       store,
		Catalog:     gear,
		Professions: charCat,
		BagRules:    bagRules,
		Rules:       wearRules,
	}
	prof := charCat.Professions[0]
	initState, err := json.Marshal(character.State{
		Level:         1,
		Attributes:    prof.InitialAttributes,
		InitialSkills: prof.InitialSkills,
		SourceSHA256:  prof.RawSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "CloneHero",
		Profession:    0,
		ConfigVersion: charCat.Source.Checksum,
		State:         initState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// Seed avatar bag with 1 regular waist avatar (101530876) and 2 clone waist avatars (42613, 42614).
	seedBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: 101530876},
			{Slot: 1, Template: 42613},
			{Slot: 2, Template: 42614},
		},
	}
	if role, _, err = store.CommitCharacterEvent(ctx, accID, role.ID, role.ConfigVersion, "seed-clone-avatars", "test-seed", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		raw, err := inventory.SaveBag(current.State, seedBag)
		return raw, json.RawMessage(`{}`), err
	}); err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	w := worldSession{
		role:       role,
		characters: charSvc,
		channelCtx: [2]byte{1, 10},
	}
	var moves equipmentSession

	sendMove := func(srcList byte, srcSlot uint16, srcItem uint32, dstList byte, dstSlot uint16, dstItem uint32) []outboundPacket {
		t.Helper()
		p := make([]byte, 29)
		p[0] = srcList
		binary.LittleEndian.PutUint16(p[1:], srcSlot)
		binary.LittleEndian.PutUint32(p[3:], srcItem)
		binary.LittleEndian.PutUint32(p[7:], 1)
		p[11] = dstList
		binary.LittleEndian.PutUint16(p[12:], dstSlot)
		binary.LittleEndian.PutUint32(p[14:], dstItem)
		binary.LittleEndian.PutUint32(p[22:], 0xffffffff)
		plan, err := moves.handle(wearSvc, &w, p, p)
		if err != nil {
			t.Fatalf("CMD19 (%d:%d[%d] -> %d:%d[%d]) failed: %v", srcList, srcSlot, srcItem, dstList, dstSlot, dstItem, err)
		}
		return plan
	}

	mode0SlotLook := func(payload []byte) (slot byte, item, look uint32) {
		t.Helper()
		eqCountOffset := 138 + len(w.role.Name) + 5
		if payload[eqCountOffset] != 1 {
			t.Fatalf("mode-0 appearance count=%d want=1", payload[eqCountOffset])
		}
		row := payload[eqCountOffset+1 : eqCountOffset+1+31]
		return row[0], binary.LittleEndian.Uint32(row[1:5]), binary.LittleEndian.Uint32(row[22:26])
	}

	// 1. Equip regular avatar 101530876 into worn slot 7.
	plan := sendMove(1, 0, 101530876, 3, 7, 0)
	if slot, item, look := mode0SlotLook(plan[4].Payload); slot != 7 || item != 101530876 || look != 0 {
		t.Fatalf("after regular equip: slot=%d item=%d look=%d", slot, item, look)
	}

	// 2. Equip clone avatar 42613 over worn regular avatar 101530876 -> clones 101530876!
	plan = sendMove(1, 1, 42613, 3, 7, 101530876)
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag.WornAvatars) != 1 || bag.WornAvatars[0].Template != 42613 || bag.WornAvatars[0].CloneTemplate != 101530876 {
		t.Fatalf("after clone equip: worn=%+v err=%v", bag.WornAvatars, err)
	}
	if slot, item, look := mode0SlotLook(plan[4].Payload); slot != 7 || item != 42613 || look != 101530876 {
		t.Fatalf("live NOTI 2 mode-0 after clone equip: slot=%d item=%d look=%d want=(7,42613,101530876)", slot, item, look)
	}

	// Verify re-login NOTI 2 mode-1 (EntryAdditionStatsUS100) carries CloneTemplate=101530876 at wornRow+24..28.
	addBody, err := charSvc.EntryAdditionStatsUS100(w.role)
	if err != nil {
		t.Fatal(err)
	}
	wornCountOff := 42 + 89 + 1
	if addBody[wornCountOff] != 1 {
		t.Fatalf("mode-1 worn count=%d want=1", addBody[wornCountOff])
	}
	mode1Row := addBody[wornCountOff+1 : wornCountOff+1+107]
	if mode1Row[0] != 7 || binary.LittleEndian.Uint32(mode1Row[1:5]) != 42613 || binary.LittleEndian.Uint32(mode1Row[24:28]) != 101530876 {
		t.Fatalf("mode-1 worn row mismatch: slot=%d tpl=%d clone=%d", mode1Row[0], binary.LittleEndian.Uint32(mode1Row[1:5]), binary.LittleEndian.Uint32(mode1Row[24:28]))
	}

	// Verify character select NOTI 2 mode-2 carries CloneItem=101530876.
	rosterBody, err := charSvc.List(ctx, accID)
	if err != nil {
		t.Fatal(err)
	}
	// Header(15) + slot(2) + nameLen(4) + name + 6B + 8B -> eqCount
	rosterEqCountOff := 15 + 2 + 4 + len(w.role.Name) + 6 + 8
	if rosterBody[rosterEqCountOff] != 1 {
		t.Fatalf("mode-2 roster appearance count=%d want=1", rosterBody[rosterEqCountOff])
	}
	rosterRow := rosterBody[rosterEqCountOff+1 : rosterEqCountOff+1+31]
	if rosterRow[0] != 7 || binary.LittleEndian.Uint32(rosterRow[1:5]) != 42613 || binary.LittleEndian.Uint32(rosterRow[22:26]) != 101530876 {
		t.Fatalf("mode-2 roster row mismatch: slot=%d tpl=%d clone=%d", rosterRow[0], binary.LittleEndian.Uint32(rosterRow[1:5]), binary.LittleEndian.Uint32(rosterRow[22:26]))
	}

	// 3. Equip second clone avatar 42614 over worn clone avatar 42613 -> inherits 101530876, clears 42613 in bag!
	plan = sendMove(1, 2, 42614, 3, 7, 42613)
	bag, err = inventory.ReadBag(w.role.State)
	if err != nil || bag.WornAvatars[0].Template != 42614 || bag.WornAvatars[0].CloneTemplate != 101530876 {
		t.Fatalf("after clone-over-clone swap: worn=%+v err=%v", bag.WornAvatars, err)
	}
	for _, av := range bag.Avatars {
		if av.Template == 42613 && av.CloneTemplate != 0 {
			t.Fatalf("replaced clone avatar in bag retained CloneTemplate=%d", av.CloneTemplate)
		}
	}
	if slot, item, look := mode0SlotLook(plan[4].Payload); slot != 7 || item != 42614 || look != 101530876 {
		t.Fatalf("live NOTI 2 mode-0 after clone-over-clone: slot=%d item=%d look=%d", slot, item, look)
	}

	// 4. Unequip worn clone avatar 42614 to empty bag slot 0 (drag 3 -> 1) -> clears CloneTemplate!
	plan = sendMove(3, 7, 42614, 1, 0, 0)
	bag, err = inventory.ReadBag(w.role.State)
	if err != nil || len(bag.WornAvatars) != 0 {
		t.Fatalf("after unequip clone: worn=%+v err=%v", bag.WornAvatars, err)
	}
	for _, av := range bag.Avatars {
		if av.CloneTemplate != 0 {
			t.Fatalf("bag avatar retained CloneTemplate: %+v", av)
		}
	}

	// 5. Re-equip clone avatar 42614 onto empty slot 7 -> transparent (CloneTemplate=0).
	plan = sendMove(1, 0, 42614, 3, 7, 0)
	if slot, item, look := mode0SlotLook(plan[4].Payload); slot != 7 || item != 42614 || look != 0 {
		t.Fatalf("clone onto empty slot should be transparent: slot=%d item=%d look=%d", slot, item, look)
	}
}
