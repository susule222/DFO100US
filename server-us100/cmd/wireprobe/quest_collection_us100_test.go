package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

const (
	animatorTutorialCollection = 11017
	animatorTutorialNext       = 11018
	commonAdventurerSoul       = 2610042
	animatorTutorialRecipe     = 2610031
)

func expectCollectionProgress(t *testing.T, packets []outboundPacket, id uint16, progress uint32) {
	t.Helper()
	for _, p := range packets {
		if p.Kind != 0 || p.ID != 291 || len(p.Payload) < 2 {
			continue
		}
		b := p.Payload
		count := int(binary.LittleEndian.Uint16(b))
		if count*6+2+8 != len(b) {
			t.Fatalf("malformed quest trigger payload: %x", b)
		}
		for off := 2; off < 2+count*6; off += 6 {
			if binary.LittleEndian.Uint16(b[off:]) == id && binary.LittleEndian.Uint32(b[off+2:]) == progress {
				return
			}
		}
	}
	t.Fatalf("no NOTI 291 for quest %d with progress %d", id, progress)
}

func TestUS100AnimatorCollectionCheckAndTurnIn(t *testing.T) {
	const dir = "../../configs/us100/"
	prog, err := catalog.LoadProgression(dir + "progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules(dir + "rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(dir + "rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	items, err := catalog.LoadLoot(dir + "loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	newFixture := func(t *testing.T, quantity uint32) (*worldSession, context.Context, *inventory.WearService) {
		t.Helper()
		w, ctx := setupScenarioTestWorld(t, 32, []uint16{2712, 11016}, animatorTutorialCollection)
		w.quests.Inventory = &inventory.Awarder{Catalog: items, Rules: bagRules}
		w.quests.Progression = &character.ProgressionService{Store: w.quests.Store, Catalog: prog, Rules: progRules, Professions: w.quests.Professions}
		w.loot = &loot.Service{Store: w.quests.Store, Catalog: items, BagRules: bagRules}
		bag := inventory.Bag{Version: "ordinary-bag-v1", Items: []inventory.BagItem{{Slot: 67, Template: 2600474, Amount: 1}},
			Equipment: []inventory.BagEquipment{{Slot: 13, Template: 24066}}}
		if quantity > 0 {
			bag.Items = append(bag.Items, inventory.BagItem{Slot: 233, Template: commonAdventurerSoul, Amount: quantity})
		}
		saved, _, err := w.quests.Store.CommitCharacterEvent(ctx, w.role.AccountID, w.role.ID,
			w.role.ConfigVersion, "initial-profession-fixture", "test-profession-fixture",
			func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
				var st character.State
				if err := json.Unmarshal(current.State, &st); err != nil {
					return nil, nil, err
				}
				st.Experience = prog.Thresholds[int(st.Level)-2]
				st.ExpertJob = 4
				raw, err := json.Marshal(st)
				if err != nil {
					return nil, nil, err
				}
				state, err := inventory.SaveBag(raw, bag)
				return state, json.RawMessage(`{}`), err
			})
		if err != nil {
			t.Fatal(err)
		}
		saved.WireID = w.role.WireID
		w.role = saved
		return w, ctx, &inventory.WearService{Store: w.quests.Store, BagRules: bagRules, DisjointMeta: lookupDisjointMeta}
	}
	bagCount := func(t *testing.T, w *worldSession, id uint32) uint32 {
		t.Helper()
		role, err := w.quests.Store.LiveCharacter(w.role.AccountID, w.role.ID)
		if err != nil {
			t.Fatal(err)
		}
		bag, err := inventory.ReadBag(role.State)
		if err != nil {
			t.Fatal(err)
		}
		var n uint32
		for _, it := range bag.Items {
			if it.Template == id {
				n += it.Amount
			}
		}
		return n
	}
	t.Run("existing two souls, normal check and submit", func(t *testing.T) {
		w, ctx, _ := newFixture(t, 2)
		submit := protocol.QuestSubmitRequest{ID: animatorTutorialCollection, Option: 1, RewardSelection: 65535}
		if _, err := w.finishQuest(submit); err == nil {
			t.Fatal("pending quest accepted a finish before the readiness check")
		}
		for i := 0; i < 2; i++ {
			p, err := w.questInteraction(makeCmd33Check(animatorTutorialCollection))
			if err != nil {
				t.Fatal(err)
			}
			expectCollectionProgress(t, p, animatorTutorialCollection, 0)
		}
		if bagCount(t, w, commonAdventurerSoul) != 2 || bagCount(t, w, animatorTutorialRecipe) != 0 {
			t.Fatal("quest check consumed materials or granted the reward")
		}
		plan, err := w.finishQuest(submit)
		if err != nil || len(plan) == 0 || plan[0].Kind != 1 || plan[0].ID != 34 {
			t.Fatalf("valid quest turn-in did not ACK: count=%d err=%v", len(plan), err)
		}
		done, err := w.quests.Completed(ctx, w.role)
		if err != nil || !slices.Contains(done, uint32(animatorTutorialCollection)) {
			t.Fatalf("quest completion not recorded: %v err=%v", done, err)
		}
		available, err := w.quests.Available(ctx, w.role)
		if err != nil || !slices.Contains(available, uint32(animatorTutorialNext)) {
			t.Fatalf("next training step not offered; err=%v", err)
		}
		if replay, err := w.finishQuest(submit); err != nil || (len(replay) > 0 && replay[0].Kind == 1 && replay[0].ID == 34) {
			t.Fatalf("quest reward retry repeated the success ACK: err=%v", err)
		}
		if bagCount(t, w, commonAdventurerSoul) != 2 || bagCount(t, w, animatorTutorialRecipe) != 1 {
			t.Fatal("turn-in should consume one soul and reward one soul plus exactly one recipe")
		}
	})
	t.Run("zero souls refuses then real extraction signals ready", func(t *testing.T) {
		w, ctx, wear := newFixture(t, 0)
		if p, err := w.questInteraction(makeCmd33Check(animatorTutorialCollection)); err != nil || len(p) != 0 {
			t.Fatalf("collection without material should remain pending: %v, %v", p, err)
		}
		var session soulExtractionSession
		req := []byte{4, 67, 0, 0, 13, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		p, err := session.handle(ctx, wear, w.loot, w, req, []byte("fixture extraction frame"))
		if err != nil || len(p) < 2 || p[0].ID != protocol.CmdExpertExtraction || p[1].ID != 14 {
			t.Fatalf("extraction did not ACK and update bag before triggers: len=%d err=%v", len(p), err)
		}
		expectCollectionProgress(t, p, animatorTutorialCollection, 0)
		if bagCount(t, w, commonAdventurerSoul) != 1 || bagCount(t, w, animatorTutorialRecipe) != 0 {
			t.Fatal("unexpected extraction or quest reward state")
		}
	})
	t.Run("entry ledger repairs already owned materials", func(t *testing.T) {
		w, ctx, _ := newFixture(t, 2)
		updated, err := w.quests.RefreshLedger(ctx, w.role)
		if err != nil || !slices.Equal(updated, []uint16{animatorTutorialCollection}) {
			t.Fatalf("reconnect ledger did not reconcile existing items: %v err=%v", updated, err)
		}
		active, err := w.quests.Active(ctx, w.role)
		if err != nil || len(active) != 1 || active[0].ID != animatorTutorialCollection || active[0].Progress != 0 {
			t.Fatalf("reconnect would restore wrong progress: %+v err=%v", active, err)
		}
		if bagCount(t, w, commonAdventurerSoul) != 2 || bagCount(t, w, animatorTutorialRecipe) != 0 {
			t.Fatal("reconnect paid or consumed items without turn-in")
		}
	})
}

func TestUS100AllExpertJobPromotionCollectionChecks(t *testing.T) {
	// Original US100 promotion quests for Enchanter, Alchemist, Disassembler
	// and Animator. Each character chooses one path; do not bypass collisions.
	for _, id := range []uint16{2702, 2708, 2710, 2712} {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			w, ctx := setupScenarioTestWorld(t, 20, nil, id)
			check := makeCmd33Check(id)
			if p, err := w.questInteraction(check); err != nil || len(p) != 0 {
				t.Fatalf("empty bag must not satisfy the promotion: len=%d err=%v", len(p), err)
			}
			saved, _, err := w.quests.Store.CommitCharacterEvent(ctx, w.role.AccountID, w.role.ID,
				w.role.ConfigVersion, "promotion-material-fixture", "test-profession-fixture",
				func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
					bag, err := inventory.ReadBag(current.State)
					if err != nil {
						return nil, nil, err
					}
					bag.Items = append(bag.Items, inventory.BagItem{Slot: 233, Template: 3037, Amount: 100})
					state, err := inventory.SaveBag(current.State, bag)
					return state, json.RawMessage(`{}`), err
				})
			if err != nil {
				t.Fatal(err)
			}
			w.role = saved
			p, err := w.questInteraction(check)
			if err != nil {
				t.Fatal(err)
			}
			expectCollectionProgress(t, p, id, 0)
			done, err := w.quests.Completed(ctx, w.role)
			if err != nil || len(done) != 0 {
				t.Fatalf("readiness must not finish the promotion: %v err=%v", done, err)
			}
		})
	}
}
