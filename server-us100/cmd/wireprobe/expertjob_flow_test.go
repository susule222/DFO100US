package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

func setupExpertJobTestWorld(t *testing.T, stateJSON string, bag inventory.Bag, mats map[uint32]uint32, completedQuests ...uint16) (*storage.Store, *inventory.WearService, *loot.Service, *worldSession) {
	t.Helper()
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "expertjob.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	ejCat, err := catalog.LoadExpertJobCatalog("../../configs/us100/expertjob.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := inventory.SaveBag(json.RawMessage(stateJSON), bag)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 41, "wire_id": 1, "name": "ProfTester",
			"profession": 0, "config_version": rules.Source, "state": raw,
		}); err != nil {
			return err
		}
		if len(mats) > 0 {
			if err := tx.Put("us224_account_materials", "41", mats); err != nil {
				return err
			}
		}
		for _, qid := range completedQuests {
			if err := tx.Put("character_quests", "48/"+strconv.Itoa(int(qid)), map[string]any{
				"character_id": 48, "quest_id": int(qid), "status": "completed", "completed_at": "2026-12-19T04:00:00Z",
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(41, 48)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1

	lc := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{
		2610042: {ID: 2610042, Kind: "stackable", StackableType: "[material expert job]"},
		2610024: {ID: 2610024, Kind: "stackable", StackableType: "[material expert job]"},
		3227:    {ID: 3227, Kind: "stackable", StackableType: "[material expert job]"},
	}}
	lc.Source.Checksum = rules.Source

	charSvc := &character.Service{Store: store}
	ls := &loot.Service{Store: store, Catalog: lc, BagRules: rules}
	ws := &worldSession{
		account:    41,
		role:       role,
		characters: charSvc,
		loot:       ls,
		expertJob:  ejCat,
	}
	wear := &inventory.WearService{Store: store, BagRules: rules, DisjointMeta: lookupDisjointMeta}
	return store, wear, ls, ws
}

func makeCmd44(slot uint16, tpl uint32) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:2], slot)
	p[2] = 0
	binary.LittleEndian.PutUint32(p[7:11], tpl)
	return p
}

func makeCmd238(recipeID uint32, count, cardSlot uint16) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint32(p[0:4], recipeID)
	binary.LittleEndian.PutUint16(p[4:6], count)
	binary.LittleEndian.PutUint16(p[6:8], cardSlot)
	return p
}

func makeCmd1929(cardSlot, targetSlot, count uint32) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint32(p[0:4], cardSlot)
	binary.LittleEndian.PutUint32(p[4:8], targetSlot)
	binary.LittleEndian.PutUint32(p[8:12], count)
	return p
}

func parseNoti205Recipes(t *testing.T, p []byte) (giveup, job byte, recipes []uint32, rarities []byte, shopLvl, shopEnd uint32) {
	t.Helper()
	if len(p) < 2 {
		t.Fatalf("short NOTI 205: %x", p)
	}
	giveup, job = p[0], p[1]
	off := 2
	switch job {
	case 3:
		shopLvl = binary.LittleEndian.Uint32(p[off : off+4])
		shopEnd = binary.LittleEndian.Uint32(p[off+4 : off+8])
	case 1, 2, 4:
		n := int(p[off])
		off++
		for i := 0; i < n; i++ {
			recipes = append(recipes, binary.LittleEndian.Uint32(p[off:off+4]))
			off += 4
		}
		if job == 1 {
			rn := int(p[off])
			off++
			rarities = append(rarities, p[off:off+rn]...)
			off += rn
			shopLvl = binary.LittleEndian.Uint32(p[off : off+4])
			shopEnd = binary.LittleEndian.Uint32(p[off+4 : off+8])
		}
	}
	return
}

func TestExpertJobObservedCommands(t *testing.T) {
	for _, cmd := range []uint16{236, 238, 239, 240, 408, 603, 1929} {
		if !observedGameRequest(cmd) {
			t.Fatalf("CMD %d missing from observedGameRequest", cmd)
		}
	}
}

func TestExpertJobRecipeLearnAndPersist(t *testing.T) {
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    500000,
		Items: []inventory.BagItem{
			{Slot: 74, Template: 10015514, Amount: 1},
			{Slot: 75, Template: 2600147, Amount: 1},
			{Slot: 76, Template: 2600148, Amount: 1},
			{Slot: 77, Template: 2600146, Amount: 2},
		},
	}
	store, _, _, ws := setupExpertJobTestWorld(t, `{"level":100,"expert_job":4,"expert_job_exp":2}`, bag, nil)

	// Login NOTI 205 includes auto-learned Animator recipe 2600083.
	noti := prepareExpertJobEntry(ws.expertJob, ws.characters, ws.account, ws.role)
	_, job, rcps, _, _, _ := parseNoti205Recipes(t, noti)
	if job != 4 || !slices.Contains(rcps, 2600083) {
		t.Fatalf("expected auto-learn 2600083 for Animator on entry, got job=%d rcps=%v", job, rcps)
	}

	// Right-click all 4 recipes via CMD 44.
	for _, step := range []struct {
		slot uint16
		tpl  uint32
	}{
		{74, 10015514},
		{75, 2600147},
		{76, 2600148},
		{77, 2600146},
	} {
		plan, err := ws.useStackable(makeCmd44(step.slot, step.tpl), []byte("learn-"+strconv.Itoa(int(step.tpl))))
		if err != nil {
			t.Fatalf("learn recipe %d failed: %v", step.tpl, err)
		}
		if len(plan) != 3 || plan[0].ID != 44 || plan[1].ID != 14 || plan[2].ID != protocol.NotiExpertJobInfo {
			t.Fatalf("unexpected learn plan for %d: %+v", step.tpl, plan)
		}
		_, _, learned, _, _, _ := parseNoti205Recipes(t, plan[2].Payload)
		if !slices.Contains(learned, step.tpl) {
			t.Fatalf("NOTI 205 missing newly learned recipe %d: %v", step.tpl, learned)
		}
	}

	// Second copy of 2600146 must be refused WITHOUT consuming it.
	if _, err := ws.useStackable(makeCmd44(77, 2600146), []byte("learn-dup-2600146")); err == nil {
		t.Fatal("expected duplicate recipe learn to fail")
	}
	reloaded, err := store.LiveCharacter(41, 48)
	if err != nil {
		t.Fatal(err)
	}
	reloadedBag, _ := inventory.ReadBag(reloaded.State)
	if len(reloadedBag.Items) != 1 || reloadedBag.Items[0].Template != 2600146 || reloadedBag.Items[0].Amount != 1 {
		t.Fatalf("duplicate refusal should keep 1x 2600146 in bag, got %+v", reloadedBag.Items)
	}

	// Verify persistence across relog.
	noti2 := prepareExpertJobEntry(ws.expertJob, ws.characters, ws.account, reloaded)
	_, _, rcps2, _, _, _ := parseNoti205Recipes(t, noti2)
	for _, want := range []uint32{2600083, 2600146, 2600147, 2600148, 10015514} {
		if !slices.Contains(rcps2, want) {
			t.Fatalf("relog NOTI 205 missing recipe %d: %v", want, rcps2)
		}
	}
}

func TestExpertJobCraftNormalAndEnchanterCard(t *testing.T) {
	ctx := context.Background()
	t.Run("Animator craft recipe 2600146 (output not in loot.generated.json)", func(t *testing.T) {
		bag := inventory.Bag{
			Version: "ordinary-bag-v1",
			Items: []inventory.BagItem{
				{Slot: 233, Template: 2610042, Amount: 6},
				{Slot: 234, Template: 2610030, Amount: 2},
			},
		}
		_, _, _, ws := setupExpertJobTestWorld(t, `{"level":100,"expert_job":4,"expert_job_exp":0,"expert_job_recipes":[2600146]}`, bag, nil)
		plan, code, err := ws.handleExpertJobCraft(ctx, makeCmd238(2600146, 2, 0xffff), []byte("craft-2600146-x2"))
		if err != nil || code != 0 {
			t.Fatalf("craft 2600146 failed: code=%d err=%v", code, err)
		}
		if plan[0].ID != protocol.CmdExpertJobCraft || plan[0].Payload[0] != 1 || plan[0].Payload[1] != 1 {
			t.Fatalf("unexpected ACK 238: %+v", plan[0])
		}
		outTpl := binary.LittleEndian.Uint32(plan[0].Payload[2:6])
		perCraft := binary.LittleEndian.Uint32(plan[0].Payload[6:10])
		succ := binary.LittleEndian.Uint32(plan[0].Payload[10:14])
		if outTpl != 2610039 || perCraft != 1 || succ != 2 {
			t.Fatalf("unexpected craft output: tpl=%d perCraft=%d succ=%d", outTpl, perCraft, succ)
		}
		afterBag, _ := inventory.ReadBag(ws.role.State)
		if len(afterBag.Items) != 1 || afterBag.Items[0].Template != 2610039 || afterBag.Items[0].Amount != 2 {
			t.Fatalf("expected 2x 2610039 in bag, got %+v", afterBag.Items)
		}
		st, _ := readExpertJobState(ws.role.State)
		if st.ExpertJobExp == 0 {
			t.Fatal("expected expert_job_exp gain after crafting")
		}
	})

	t.Run("Enchanter card-to-bead via CMD 1929", func(t *testing.T) {
		bag := inventory.Bag{
			Version: "ordinary-bag-v1",
			Items: []inventory.BagItem{
				{Slot: 121, Template: 3166, Amount: 40},
				{Slot: 122, Template: 3619, Amount: 1}, // rarity 0 card -> bead 2600313
				{Slot: 233, Template: 3227, Amount: 10},
			},
		}
		_, _, _, ws := setupExpertJobTestWorld(t, `{"level":100,"expert_job":1,"expert_job_exp":0}`, bag, nil)
		plan, code, err := ws.handleExpertJobEnchantCraft(ctx, makeCmd1929(122, 0, 1), []byte("ench-1929-3619"))
		if err != nil || code != 0 {
			t.Fatalf("CMD 1929 failed: code=%d err=%v", code, err)
		}
		if plan[0].ID != protocol.CmdExpertJobEnchantCraft || plan[0].Payload[0] != 1 {
			t.Fatalf("unexpected ACK 1929: %+v", plan[0])
		}
		afterBag, _ := inventory.ReadBag(ws.role.State)
		foundBead := false
		for _, it := range afterBag.Items {
			if it.Template == 2600313 && it.Amount == 1 {
				foundBead = true
			}
		}
		if !foundBead {
			t.Fatalf("expected bead 2600313 in bag, got %+v", afterBag.Items)
		}
	})
}

func TestExpertJobMultiProfessionExtraction(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		job      byte
		toolTpl  uint32
		eqTpl    uint32
		wantTpl  uint32
		wantAcct bool
	}{
		{"Animator unique rarity 3 -> Spirit", 4, 2600474, 24023, 2610042, false},
		{"Animator high rarity -> Gold Cube", 4, 2600474, 100000, inventory.GoldCubeFragmentID, true},
		{"Alchemist -> Life Breath", 2, 2600463, 24066, 2610024, false},
		{"Enchanter -> Magic Product", 1, 2600482, 24066, 3227, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bag := inventory.Bag{
				Version: "ordinary-bag-v1",
				Items:   []inventory.BagItem{{Slot: 67, Template: tc.toolTpl, Amount: 1}},
				Equipment: []inventory.BagEquipment{
					{Slot: 13, Template: tc.eqTpl},
				},
			}
			state := `{"level":100,"expert_job":` + strconv.Itoa(int(tc.job)) + `}`
			store, wear, ls, ws := setupExpertJobTestWorld(t, state, bag, map[uint32]uint32{inventory.GoldCubeFragmentID: 10})
			req := []byte{tc.job, 67, 0, 0, 13, 0}
			var sess soulExtractionSession
			plan, err := sess.handle(ctx, wear, ls, ws, req, []byte("ext-"+tc.name))
			if err != nil {
				t.Fatalf("extraction failed: %v", err)
			}
			if plan[0].ID != protocol.CmdExpertExtraction || plan[0].Payload[0] != 1 {
				t.Fatalf("unexpected ACK 408: %+v", plan[0])
			}
			gotTpl := binary.LittleEndian.Uint32(plan[0].Payload[7:11])
			if gotTpl != tc.wantTpl {
				t.Fatalf("reward template=%d want %d", gotTpl, tc.wantTpl)
			}
			if tc.wantAcct {
				mats, _ := store.AccountMaterials(41)
				if mats[inventory.GoldCubeFragmentID] <= 10 {
					t.Fatalf("expected Gold Cube Fragment credit in account_materials, got %v", mats)
				}
			}
		})
	}
}

func TestExpertJobGiveUpAndDisassemblerShop(t *testing.T) {
	ctx := context.Background()
	t.Run("GiveUp clears profession, recipes, quests, starter tool, and prevents resurrection", func(t *testing.T) {
		bag := inventory.Bag{
			Version: "ordinary-bag-v1",
			Gold:    50000,
			Items:   []inventory.BagItem{{Slot: 67, Template: 2600474, Amount: 1}},
		}
		store, _, _, ws := setupExpertJobTestWorld(t, `{"level":100,"expert_job":4,"expert_job_exp":15,"expert_job_recipes":[2600146]}`, bag, nil, 2712, 11016)
		plan, code, err := ws.handleExpertJobGiveUp(ctx, []byte("giveup-4"))
		if err != nil || code != 0 {
			t.Fatalf("give up failed: code=%d err=%v", code, err)
		}
		if plan[0].ID != protocol.CmdExpertJobGiveUp || !bytes.Equal(plan[0].Payload[:1], []byte{1}) {
			t.Fatalf("unexpected ACK 239: %+v", plan[0])
		}
		reloaded, _ := store.LiveCharacter(41, 48)
		st, _ := readExpertJobState(reloaded.State)
		if st.ExpertJob != 0 || st.ExpertJobGiveupCount != 1 || len(st.ExpertJobRecipes) != 0 {
			t.Fatalf("unexpected state after give up: %+v", st)
		}
		b, _ := inventory.ReadBag(reloaded.State)
		if b.Gold != 49000 || len(b.Items) != 0 {
			t.Fatalf("expected gold=49000 and starter tool deleted, got gold=%d items=%+v", b.Gold, b.Items)
		}
		// Relog profile must NOT resurrect Animator from legacy quest history.
		if job := resolveEffectiveExpertJob(st, ws.characters, 41, 48); job != 0 {
			t.Fatalf("give up resurrected old job %d", job)
		}
	})

	t.Run("Disassembler repair (CMD 236/603) and upgrade (CMD 240)", func(t *testing.T) {
		bag := inventory.Bag{Version: "ordinary-bag-v1", Gold: 200000}
		_, _, _, ws := setupExpertJobTestWorld(t, `{"level":100,"expert_job":3,"expert_job_exp":25,"expert_job_shop_level":1,"expert_job_shop_endurance":50}`, bag, nil)
		plan, code, err := ws.handleExpertJobRepair(ctx, []byte("repair-236"), false)
		if err != nil || code != 0 || plan[0].ID != protocol.CmdExpertJobRepair {
			t.Fatalf("repair 236 failed: code=%d err=%v", code, err)
		}
		st, _ := readExpertJobState(ws.role.State)
		if st.ExpertJobShopEndurance != 300 {
			t.Fatalf("expected endurance 300 after repair, got %d", st.ExpertJobShopEndurance)
		}
		plan, code, err = ws.handleExpertJobUpgrade(ctx, []byte("upgrade-240"))
		if err != nil || code != 0 || plan[0].ID != protocol.CmdExpertJobUpgrade {
			t.Fatalf("upgrade 240 failed: code=%d err=%v", code, err)
		}
		st, _ = readExpertJobState(ws.role.State)
		if st.ExpertJobShopLevel != 2 {
			t.Fatalf("expected shop level 2 after upgrade, got %d", st.ExpertJobShopLevel)
		}
		b, _ := inventory.ReadBag(ws.role.State)
		if b.Gold != 160000 { // 200000 - 10000 (repair Lv1) - 30000 (upgrade Lv2)
			t.Fatalf("expected gold 160000, got %d", b.Gold)
		}
		plan, code, err = ws.handleExpertJobRepair(ctx, []byte("repair-603"), true)
		if err != nil || code != 0 || plan[0].ID != protocol.CmdExpertJobRepairSelf {
			t.Fatalf("repair 603 failed: code=%d err=%v", code, err)
		}
	})
}
