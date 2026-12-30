package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func setupMCTestSession(t *testing.T) (*worldSession, *catalog.MonsterCollectionCatalog, *storage.Store) {
	t.Helper()
	cat, err := catalog.LoadMonsterCollectionCatalog(filepath.Join("..", "..", "configs", "us100", "monster_collection.generated.json"))
	if err != nil {
		t.Fatalf("load mc catalog: %v", err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "mc.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	acct, err := store.DevelopmentAccount(ctx, "mc-test")
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatalf("load bag rules: %v", err)
	}
	cfgVer := bagRules.Source
	bag := inventory.Bag{Version: "ordinary-bag-v1", Items: []inventory.BagItem{}}
	baseState, err := json.Marshal(character.State{
		Level:      100,
		Awakening:  2,
		Attributes: map[string]float32{"hp_max": 5000},
	})
	if err != nil {
		t.Fatal(err)
	}
	stateRaw, err := inventory.SaveBag(baseState, bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acct,
		Name:          "MCHero",
		Profession:    0,
		Request:       []byte("req"),
		ConfigVersion: cfgVer,
		State:         stateRaw,
	}, 10)
	if err != nil {
		t.Fatalf("create character: %v", err)
	}
	lootCat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: cfgVer},
		Items:  map[uint32]catalog.LootItem{},
	}
	w := &worldSession{
		account:           acct,
		role:              role,
		level:             100,
		monsterCollection: cat,
		characters:        &character.Service{Store: store},
		loot:              &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
		mcRand:            func(n int) int { return 0 },
	}
	return w, cat, store
}

func makeConvPayload(mode byte, collNo, pieceNo, count uint32) []byte {
	b := make([]byte, 13)
	b[0] = mode
	binary.LittleEndian.PutUint32(b[1:5], collNo)
	binary.LittleEndian.PutUint32(b[5:9], pieceNo)
	binary.LittleEndian.PutUint32(b[9:13], count)
	return b
}

func makeUpgradePayload(collNo uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, collNo)
	return b
}

func makeGroupRewardPayload(groupNo, rewardIndex uint32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b[0:4], groupNo)
	binary.LittleEndian.PutUint32(b[4:8], rewardIndex)
	return b
}

func TestMonsterCollectionEntryAndUpgradeFlow(t *testing.T) {
	w, cat, store := setupMCTestSession(t)
	ctx := context.Background()

	// Empty entry sync produces valid NOTI 2207 & NOTI 2209.
	info, rewards, err := prepareMonsterCollectionEntry(store, cat, w.account)
	if err != nil {
		t.Fatalf("prepareMonsterCollectionEntry: %v", err)
	}
	if len(info) != 4 || binary.LittleEndian.Uint32(info) != 0 {
		t.Fatalf("expected empty NOTI 2207, got %x", info)
	}
	if len(rewards) != 4 || binary.LittleEndian.Uint32(rewards) != 0 {
		t.Fatalf("expected empty NOTI 2209, got %x", rewards)
	}

	// Upgrade collection 2 with no pieces fails cleanly.
	pkts, err := w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionUpgrade, makeUpgradePayload(2))
	if err != nil {
		t.Fatalf("upgrade without pieces: %v", err)
	}
	if len(pkts) != 1 || pkts[0].ID != protocol.CmdMonsterCollectionUpgrade || pkts[0].Payload[0] != 0 {
		t.Fatalf("expected fail ACK 2022, got %+v", pkts)
	}

	// Seed 10 pieces of piece #6 (collection #2, grade 1 -> upgrades 0 -> 1).
	_, err = store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		r.Pieces[6] = 10
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	pkts, err = w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionUpgrade, makeUpgradePayload(2))
	if err != nil {
		t.Fatalf("upgrade collection 2: %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.NotiMonsterCollectionUpdate || pkts[1].ID != protocol.CmdMonsterCollectionUpgrade {
		t.Fatalf("unexpected packets: %+v", pkts)
	}
	if pkts[1].Payload[0] != 1 {
		t.Fatalf("expected ACK 2022 ok=1, got %x", pkts[1].Payload)
	}
	if binary.LittleEndian.Uint32(pkts[0].Payload[0:4]) != 2 || binary.LittleEndian.Uint32(pkts[0].Payload[4:8]) != 1 {
		t.Fatalf("expected NOTI 2208 coll=2 grade=1, got %x", pkts[0].Payload)
	}

	rec, _ := store.LoadMonsterCollection(ctx, w.account)
	if rec.Grades[2] != 1 || rec.Pieces[6] != 0 {
		t.Fatalf("unexpected state after upgrade: grades=%v pieces=%v", rec.Grades, rec.Pieces)
	}

	// Non-empty entry sync includes collection #2.
	info, _, err = prepareMonsterCollectionEntry(store, cat, w.account)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(info[0:4]) != 1 || binary.LittleEndian.Uint32(info[4:8]) != 2 || binary.LittleEndian.Uint32(info[8:12]) != 1 {
		t.Fatalf("unexpected NOTI 2207 after upgrade: %x", info)
	}
}

func TestMonsterCollectionRefineAndDecomposeFlow(t *testing.T) {
	w, _, store := setupMCTestSession(t)
	ctx := context.Background()

	// Seed 6 pieces of #1 (collection 1, grade 1, refine cost=2 -> grade 2 piece #2).
	_, err := store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		r.Pieces[1] = 6
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Single refine (mode=1, count=1): consumes 2x #1, grants 1x #2.
	// With mcRand returning 0 (<20), also grants bonus refine box 10330664.
	pkts, err := w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionConversion, makeConvPayload(1, 1, 1, 1))
	if err != nil {
		t.Fatalf("refine single: %v", err)
	}
	if len(pkts) < 3 {
		t.Fatalf("expected at least 3 packets (2211, 2208, 2021), got %d: %+v", len(pkts), pkts)
	}
	// Verify CRITICAL send order: NOTI 2211 MUST precede NOTI 2208 and ACK 2021.
	if pkts[0].ID != protocol.NotiMonsterCollectionPieceUpdate || pkts[1].ID != protocol.NotiMonsterCollectionUpdate {
		t.Fatalf("wrong order: first=%d second=%d", pkts[0].ID, pkts[1].ID)
	}
	last := pkts[len(pkts)-1]
	if last.ID != protocol.CmdMonsterCollectionConversion || len(last.Payload) != 2 || last.Payload[0] != 1 || last.Payload[1] != protocol.MonsterConvResultBonus {
		t.Fatalf("unexpected conv ACK: id=%d payload=%x", last.ID, last.Payload)
	}
	// Verify NOTI 2211 reason=1, piece=#2, delta=1, trailing u32=1 (bonus box count, len = 4+15+4 = 23).
	p2211 := pkts[0].Payload
	if len(p2211) != 23 || binary.LittleEndian.Uint32(p2211[8:12]) != 2 || binary.LittleEndian.Uint32(p2211[12:16]) != 1 || p2211[16] != protocol.MonsterPieceReasonRefine || binary.LittleEndian.Uint32(p2211[19:23]) != 1 {
		t.Fatalf("unexpected NOTI 2211 payload: %x", p2211)
	}

	// Verify bonus box 10330664 triggered a bag update (NOTI 14).
	hasNoti14 := false
	for _, p := range pkts {
		if p.ID == 14 {
			hasNoti14 = true
		}
	}
	if !hasNoti14 {
		t.Fatalf("expected NOTI 14 bonus refine box packet, got %+v", pkts)
	}
	// Disable bonus for deterministic batch refine (count=2 -> consumes 4x #1, grants 2x #2).
	w.mcRand = func(n int) int { return n - 1 }
	pkts, err = w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionConversion, makeConvPayload(1, 1, 1, 2))
	if err != nil {
		t.Fatalf("refine batch: %v", err)
	}
	if len(pkts) != 3 || pkts[2].Payload[1] != protocol.MonsterConvResultMulti {
		t.Fatalf("unexpected batch refine pkts: %+v", pkts)
	}

	rec, _ := store.LoadMonsterCollection(ctx, w.account)
	if rec.Pieces[1] != 0 || rec.Pieces[2] != 3 {
		t.Fatalf("after refine expected #1=0 #2=3, got %v", rec.Pieces)
	}

	// Decompose grade 1 fails cleanly.
	pkts, err = w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionConversion, makeConvPayload(2, 1, 1, 1))
	if err != nil || len(pkts) != 1 || pkts[0].Payload[0] != 0 {
		t.Fatalf("expected grade 1 decompose to fail, got %+v err=%v", pkts, err)
	}

	// Decompose 2x #2 (grade 2, cost=1, return=100%) -> grants 2x #1.
	pkts, err = w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionConversion, makeConvPayload(2, 1, 2, 2))
	if err != nil {
		t.Fatalf("decompose: %v", err)
	}
	if len(pkts) != 3 || pkts[0].ID != protocol.NotiMonsterCollectionPieceUpdate || pkts[0].Payload[16] != protocol.MonsterPieceReasonDecompose {
		t.Fatalf("unexpected decompose packets: %+v", pkts)
	}
	rec, _ = store.LoadMonsterCollection(ctx, w.account)
	if rec.Pieces[1] != 2 || rec.Pieces[2] != 1 {
		t.Fatalf("after decompose expected #1=2 #2=1, got %v", rec.Pieces)
	}
}

func TestMonsterCollectionGroupRewardFlow(t *testing.T) {
	w, cat, store := setupMCTestSession(t)
	ctx := context.Background()

	// Group 1 reward 1 requires 14 stars -> item 10325889 x36 (material).
	pkts, err := w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionGroupReward, makeGroupRewardPayload(1, 1))
	if err != nil || len(pkts) != 1 || pkts[0].Payload[0] != 0 {
		t.Fatalf("expected insufficient stars fail ACK, got %+v err=%v", pkts, err)
	}

	// Give Group 1 exactly 14 stars across its collections.
	g1, _ := cat.GroupByNo(1)
	_, err = store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		r.Grades[g1.CollectionNos[0]] = 5
		r.Grades[g1.CollectionNos[1]] = 5
		r.Grades[g1.CollectionNos[2]] = 4
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Check grantActivityReward directly if claim fails.
	pkts, err = w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionGroupReward, makeGroupRewardPayload(1, 1))
	if err != nil {
		t.Fatalf("claim reward 1: %v", err)
	}
	if len(pkts) == 1 && pkts[0].Payload[0] == 0 {
		_, gerr := w.grantActivityReward(ctx, "dbg_mc_test", "us100-mc-reward-v1", 0, 10325889, 36, 0, "", 0)
		t.Fatalf("claim reward 1 failed; grantActivityReward err=%v", gerr)
	}
	has2210 := false
	hasAckOK := false
	for _, p := range pkts {
		if p.ID == protocol.NotiMonsterCollectionGroupRewardUpdate {
			has2210 = true
			if binary.LittleEndian.Uint32(p.Payload[0:4]) != 1 || binary.LittleEndian.Uint16(p.Payload[4:6]) != 1 || binary.LittleEndian.Uint16(p.Payload[6:8]) != 1 {
				t.Fatalf("unexpected NOTI 2210: %x", p.Payload)
			}
		}
		if p.ID == protocol.CmdMonsterCollectionGroupReward && p.Payload[0] == 1 {
			hasAckOK = true
		}
	}
	if !has2210 || !hasAckOK {
		t.Fatalf("missing 2210 or ok ACK: %+v", pkts)
	}

	// Double-claim rejected.
	pkts, err = w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionGroupReward, makeGroupRewardPayload(1, 1))
	if err != nil || len(pkts) != 1 || pkts[0].Payload[0] != 0 {
		t.Fatalf("expected double-claim rejected, got %+v err=%v", pkts, err)
	}

	// Verify reward material 10325889 x36 landed in bag Material tab.
	reloadedRole, err := store.LiveCharacter(w.account, w.role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(reloadedRole.State)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range bag.Items {
		if it.Template == 10325889 && it.Amount == 36 {
			found = true
			if it.Slot < 121 || it.Slot > 176 {
				t.Fatalf("expected material 10325889 in Material tab (121..176), got slot %d", it.Slot)
			}
		}
	}
	if !found {
		t.Fatalf("reward material 10325889 x36 not found in bag: %+v", bag.Items)
	}
}

func TestMonsterCollectionStackableAndKillDrops(t *testing.T) {
	w, _, store := setupMCTestSession(t)
	ctx := context.Background()

	// Linked stackable item 10329653 grants piece #1 (collection #1, grade 1).
	pkts, ok := w.grantMonsterCollectionStackable(ctx, 10329653, true)
	if !ok || len(pkts) != 2 || pkts[0].ID != protocol.NotiMonsterCollectionPieceUpdate || pkts[1].ID != protocol.NotiMonsterCollectionUpdate {
		t.Fatalf("unexpected stackable grant: ok=%v pkts=%+v", ok, pkts)
	}
	if pkts[0].Payload[16] != protocol.MonsterPieceReasonAcquire {
		t.Fatalf("expected reason=3 (acquire), got %d", pkts[0].Payload[16])
	}

	// Simulate boss kill in a US100 dungeon -> guaranteed 2-piece drop.
	w.activeDungeon = &dungeon.Session{
		RunID:      "mc-run-1",
		Definition: catalog.DungeonDefinition{ID: 1, BasisLevel: 95},
		Room:       catalog.DungeonRoom{Map: 100, Boss: true},
		Monsters: []protocol.DungeonMonster{
			{Entity: 50, Template: 999999, Rank: 3},
		},
	}
	killPkts := w.onMonsterCollectionKill(ctx, 50, false)
	if len(killPkts) < 2 || killPkts[0].ID != protocol.NotiMonsterCollectionPieceUpdate {
		t.Fatalf("expected boss kill piece drop packets, got %+v", killPkts)
	}
	rec, _ := store.LoadMonsterCollection(ctx, w.account)
	totalPieces := uint32(0)
	for _, cnt := range rec.Pieces {
		totalPieces += cnt
	}
	if totalPieces != 3 { // 1 from stackable + 2 from boss
		t.Fatalf("expected totalPieces=3, got %d (%v)", totalPieces, rec.Pieces)
	}
}

func TestMonsterCollectionRequestScopeDisguiseAndMPPeerKill(t *testing.T) {
	// 1. All Monster Collection CMDs (2021..2023) must always retain body past BodySampleLimit.
	for _, cmd := range []uint16{
		protocol.CmdMonsterCollectionConversion,
		protocol.CmdMonsterCollectionUpgrade,
		protocol.CmdMonsterCollectionGroupReward,
	} {
		if !observedGameRequest(cmd) {
			t.Fatalf("observedGameRequest(%d) = false, want true", cmd)
		}
	}

	// 2. Reusable Monster Collection disguise (CMD 44) requires bag ownership and does not consume.
	w, cat, store := setupMCTestSession(t)
	useReq := make([]byte, 16)
	binary.LittleEndian.PutUint16(useReq[0:2], 65)
	useReq[2] = 0
	binary.LittleEndian.PutUint32(useReq[7:11], 10332015)
	if _, err := w.useStackable(useReq, nil); err == nil {
		t.Fatal("expected unowned disguise use to fail")
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	bag.Items = append(bag.Items, inventory.BagItem{Slot: 65, Template: 10332015, Amount: 1})
	w.role.State, err = inventory.SaveBag(w.role.State, bag)
	if err != nil {
		t.Fatal(err)
	}
	disguisePkts, err := w.useStackable(useReq, nil)
	if err != nil || len(disguisePkts) != 1 || disguisePkts[0].ID != 44 || disguisePkts[0].Name != "mc_disguise_use_ack" {
		t.Fatalf("owned disguise use failed: pkts=%+v err=%v", disguisePkts, err)
	}
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(afterBag.Items) != 1 || afterBag.Items[0].Amount != 1 {
		t.Fatalf("reusable disguise must stay unconsumed, got %+v err=%v", afterBag.Items, err)
	}

	// 3. Multiplayer partyBroadcastMonsterDeath must also credit real human peer with MC pieces.
	ctx := context.Background()
	peerAcct, err := store.DevelopmentAccount(ctx, "mc-peer")
	if err != nil {
		t.Fatal(err)
	}
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 7101, 71, "MCLead", 38, 0, 100, 200)
	p2, p2Got, p2Mu := makeTestMPPlayer(hub, 7102, 72, "MCPeer", 38, 0, 100, 200)
	p1.account = w.account
	p2.account = peerAcct
	inviteAcceptMP(t, p1, p2)
	p1.characters = w.characters
	p2.characters = w.characters
	p1.monsterCollection = cat
	p2.monsterCollection = cat
	p1.mcRand = func(int) int { return 0 }
	p2.mcRand = func(int) int { return 0 }

	ds := &dungeon.Session{
		RunID:      "mp-mc-kill-1",
		Definition: catalog.DungeonDefinition{ID: 1, BasisLevel: 95},
		Room:       catalog.DungeonRoom{Map: 100, Boss: true},
		Loaded:     true,
		Dead:       map[uint16]bool{50: true},
		Monsters:   []protocol.DungeonMonster{{Entity: 50, Template: 999999, Rank: 3}},
	}
	p1.activeDungeon = ds
	p1.partyStartDungeonRun(ds, nil)
	drainCaptured(p2Got, p2Mu)

	p1.partyBroadcastMonsterDeath(50, protocol.MonsterDeathConfirmed(50), false, true)
	got := drainCaptured(p2Got, p2Mu)
	if _, ok := hasCapturedID(got, 0, protocol.NotiMonsterCollectionPieceUpdate); !ok {
		t.Fatalf("expected peer to receive NOTI 2211 on shared boss kill, got %+v", got)
	}
	peerRec, err := store.LoadMonsterCollection(ctx, peerAcct)
	if err != nil {
		t.Fatal(err)
	}
	peerTotal := uint32(0)
	for _, cnt := range peerRec.Pieces {
		peerTotal += cnt
	}
	if peerTotal != 2 {
		t.Fatalf("expected peer to earn 2 boss pieces, got %d (%v)", peerTotal, peerRec.Pieces)
	}
}

func TestMonsterCollectionPaddedFramesBonusAndConsume44(t *testing.T) {
	w, cat, store := setupMCTestSession(t)
	ctx := context.Background()

	// 1. Disguise stackable type resolves to PVF [disguise] (or [waste] fallback).
	if got := stackableSlotType(w.loot.Catalog, 10332015); got != "[disguise]" && got != "[waste]" {
		t.Fatalf("stackableSlotType(10332015) = %q, want [disguise] or [waste]", got)
	}

	// 2. Padded 16-byte CMD 2022 upgrades a 10/10 monster.
	coll, ok := cat.CollectionByNo(2)
	if !ok {
		t.Fatal("missing collection 2")
	}
	req0, ok := coll.GradeReq(0)
	if !ok {
		t.Fatal("missing grade 0 req for collection 2")
	}
	_, err := store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		r.Pieces[req0.PieceNo] = req0.RequiredCount + 100
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	pad2022 := make([]byte, 16)
	binary.LittleEndian.PutUint32(pad2022[0:4], 2)
	pkts, err := w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionUpgrade, pad2022)
	if err != nil {
		t.Fatalf("padded CMD 2022 failed: %v", err)
	}
	if len(pkts) != 2 || pkts[1].ID != protocol.CmdMonsterCollectionUpgrade || pkts[1].Payload[0] != 1 {
		t.Fatalf("unexpected padded CMD 2022 pkts: %+v", pkts)
	}

	// 3. Padded 16-byte CMD 2021 multi-refine reports bonusCount > 0 and convResult == 4 when bonus triggers.
	piece1, ok := cat.PieceByNo(req0.PieceNo)
	if !ok || piece1.RefineCost == 0 || len(piece1.RefineRewardItems) == 0 {
		t.Fatalf("unexpected piece1: %+v", piece1)
	}
	w.mcRand = func(int) int { return 0 } // always trigger 20% bonus
	pad2021 := make([]byte, 16)
	copy(pad2021, makeConvPayload(protocol.MonsterCollectionModeRefine, 2, piece1.No, 3))
	refPkts, err := w.handleMonsterCollectionCommand(ctx, protocol.CmdMonsterCollectionConversion, pad2021)
	if err != nil {
		t.Fatalf("padded CMD 2021 multi-refine failed: %v", err)
	}
	if refPkts[0].ID != protocol.NotiMonsterCollectionPieceUpdate {
		t.Fatalf("expected NOTI 2211 first, got %+v", refPkts[0])
	}
	body2211 := refPkts[0].Payload
	if gotBonus := binary.LittleEndian.Uint32(body2211[len(body2211)-4:]); gotBonus != 3 {
		t.Fatalf("NOTI 2211 bonusCount=%d want 3", gotBonus)
	}
	last := refPkts[len(refPkts)-1]
	if last.ID != protocol.CmdMonsterCollectionConversion || len(last.Payload) != 2 || last.Payload[0] != 1 || last.Payload[1] != protocol.MonsterConvResultBonus {
		t.Fatalf("expected ACK 2021 with bonus result 4, got %+v", last)
	}

	// 4. CMD 44 consuming a Monster Collection linked stackable (10329653) removes 1 and emits NOTI 2208.
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	bag.Items = append(bag.Items, inventory.BagItem{Slot: 66, Template: 10329653, Amount: 2})
	w.role.State, err = inventory.SaveBag(w.role.State, bag)
	if err != nil {
		t.Fatal(err)
	}
	// Persist updated bag to DB so CommitCharacterEvent sees slot 66.
	w.role, _, err = store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, "seed-mc-44", "test-v1", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		return w.role.State, json.RawMessage(`{"ok":true}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	useReq := make([]byte, 16)
	binary.LittleEndian.PutUint16(useReq[0:2], 66)
	useReq[2] = 0
	binary.LittleEndian.PutUint32(useReq[7:11], 10329653)
	usePkts, err := w.useStackable(useReq, []byte("mc-use-44-frame-1"))
	if err != nil {
		t.Fatalf("CMD 44 MC stackable use failed: %v", err)
	}
	has2208 := false
	for _, p := range usePkts {
		if p.ID == protocol.NotiMonsterCollectionUpdate {
			has2208 = true
		}
	}
	if !has2208 {
		t.Fatalf("expected NOTI 2208 after CMD 44 MC stackable use, got %+v", usePkts)
	}
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	foundSlot66 := false
	for _, it := range afterBag.Items {
		if it.Slot == 66 && it.Template == 10329653 && it.Amount == 1 {
			foundSlot66 = true
		}
	}
	if !foundSlot66 {
		t.Fatalf("expected remaining amount 1 for 10329653 at slot 66, got %+v", afterBag.Items)
	}
	foundBonus3 := false
	for _, it := range afterBag.Items {
		if it.Template == 10330664 && it.Amount == 3 {
			foundBonus3 = true
		}
	}
	if !foundBonus3 {
		t.Fatalf("expected 3 bonus refine boxes 10330664 in bag, got %+v", afterBag.Items)
	}
}
