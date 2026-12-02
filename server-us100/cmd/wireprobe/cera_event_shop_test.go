package main

import (
	"bytes"
	"context"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"testing"
)

func eventCartRequest(product uint32) []byte {
	p := make([]byte, 24)
	p[2], p[4], p[5] = 1, 255, 255
	binary.LittleEndian.PutUint32(p[6:], product)
	return p
}

func seedEventShopBag(t *testing.T, s *storage.Store, role storage.Character, b inventory.Bag) storage.Character {
	t.Helper()
	c, _, err := s.CommitCharacterEvent(context.Background(), role.AccountID, role.ID, role.ConfigVersion, "event-shop-fixture", "fixture", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		state, err := inventory.SaveBag(c.State, b)
		return state, json.RawMessage("{}"), err
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func activityOpenRequest(slot, command uint16, category, choice uint32) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint16(p, slot)
	if command == 160 {
		binary.LittleEndian.PutUint32(p[2:], 1)
		binary.LittleEndian.PutUint16(p[6:], uint16(category))
		if choice != 0 {
			p = binary.LittleEndian.AppendUint32(p, choice)
			p = append(p, 0, 0, 0, 0)
		}
	}
	return p
}

func TestUS100VisibleActivityShopAllPurchasesAndOpening(t *testing.T) {
	if len(ceraEvent.Listings) != 18 || len(ceraEvent.Boxes) != 22 {
		t.Fatal("incomplete Activity page manifest")
	}
	ctx := context.Background()
	for _, row := range ceraEvent.Products {
		product, template, qty, gold := row[0], row[1], row[2], row[3]
		t.Run(fmt.Sprint(product), func(t *testing.T) {
			s, svc, role := setupBoosterTestStore(t, nil)
			role = seedEventShopBag(t, s, role, inventory.Bag{Version: "ordinary-bag-v1", Gold: gold})
			lines, e := premiumOrder(eventCartRequest(product))
			if e != nil || len(lines) != 1 || lines[0].Template != template || lines[0].Gold != gold || lines[0].Cera != 0 ||
				ceraShopListings[product] != lines[0] {
				t.Fatalf("client offer and checkout mismatch: %+v %v", lines, e)
			}
			delivery := premiumDelivery(svc.Catalog, svc.BagRules)
			order, applied, e := s.CompletePremiumCart(ctx, role.AccountID, role.ID, "buy", lines, delivery)
			if e != nil || !applied || len(order.Delivery) == 0 {
				t.Fatalf("purchase failed: %+v %v", order, e)
			}
			if _, applied, e = s.CompletePremiumCart(ctx, role.AccountID, role.ID, "buy", lines, delivery); e != nil || applied {
				t.Fatalf("checkout replay applied=%t: %v", applied, e)
			}
			role, _ = s.LiveCharacter(role.AccountID, role.ID)
			bag, _ := inventory.ReadBag(role.State)
			if bag.Gold != 0 || len(bag.Items) != 1 || bag.Items[0].Template != template || bag.Items[0].Amount != qty ||
				bag.Items[0].Slot < 65 || bag.Items[0].Slot > 120 {
				t.Fatalf("bad purchase bag: %+v", bag)
			}
			if !isCeraEventBox(template) { // Two tools, not boxes.
				return
			}
			for depth := 0; depth < 3; depth++ {
				bag, _ = inventory.ReadBag(role.State)
				var item inventory.BagItem
				for _, v := range bag.Items {
					if isCeraEventBox(v.Template) {
						item = v
						break
					}
				}
				if item.Template == 0 {
					return
				}
				box := ceraEvent.Boxes[item.Template]
				cmd := uint16(160)
				if box.Mode == "pkg" {
					cmd = 510
				}
				var category, choice uint32
				if box.Mode == "sel" {
					var keys []int
					for k := range box.Categories {
						keys = append(keys, int(k))
					}
					sort.Ints(keys)
					category = uint32(keys[len(keys)-1])
					if box.SelectNum > 0 {
						choice = box.Categories[category][0].Template
					}
				}
				p := activityOpenRequest(item.Slot, cmd, category, choice)
				key := []byte(fmt.Sprint(depth))
				zeros := func(uint32) uint32 { return 0 }
				saved, plan, rec, applied, handled, err := tryCeraEventOpen(ctx, s, nil, svc, role.AccountID, role, cmd, key, p, zeros)
				if err != nil || !handled || !applied || rec.Box != item.Template || len(rec.Awards) == 0 ||
					len(plan) <= 1 || plan[0].ID != cmd || plan[0].Kind != 1 || plan[0].Payload[0] != 1 {
					t.Fatalf("open at depth %d: %+v %v", depth, rec, err)
				}
				bag, _ = inventory.ReadBag(saved.State)
				for _, a := range rec.Awards {
					if term, ok := ceraEvent.Contracts[a.Template]; ok {
						ranks, e := s.NeoPremiumSeconds(role.AccountID)
						if e != nil || len(ranks) != 1 || ranks[0].Kind != byte(term[0]) ||
							ranks[0].Seconds > uint64(term[1]*86400) || ranks[0].Seconds+5 < uint64(term[1]*86400) {
							t.Fatalf("wrong contract outcome: %v %v", ranks, e)
						}
						continue
					}
					if a.Avatar {
						found := false
						for _, v := range bag.Avatars {
							found = found || v.Template == a.Template
						}
						if !found || plan[len(plan)-1].Payload[0] != 1 {
							t.Fatalf("avatar missing from space 1: %d", a.Template)
						}
						continue
					}
					meta := ceraEvent.Stacks[a.Template]
					lo, hi := uint16(65), uint16(120)
					if meta.Type == "[avatar emblem]" {
						lo, hi = 289, 360
					}
					var amount uint32
					for _, v := range bag.Items {
						if v.Template == a.Template && v.Slot >= lo && v.Slot <= hi {
							amount += v.Amount
						}
					}
					if amount < a.Quantity {
						t.Fatalf("grant/classification mismatch: %+v %s, have %d", a, meta.Type, amount)
					}
				}
				replay, packets, again, applied, handled, e := tryCeraEventOpen(ctx, s, nil, svc, role.AccountID, saved, cmd, key, p, func(uint32) uint32 { t.Fatalf("replay rerolled the box"); return 0 })
				if e != nil || applied || !handled || !bytes.Equal(replay.State, saved.State) || again.Box != rec.Box ||
					len(packets) == 0 || packets[0].Kind != 0 {
					t.Fatalf("opening replay changed receipt/state: %v %+v", e, again)
				}
				role = saved
				if box.Mode == "sel" || len(rec.Contracts) > 0 {
					return
				}
			}
			t.Fatal("unexpected nested activity box depth")
		})
	}
}

func TestUS100ActivityChoiceMatrixAndAtomicCapacity(t *testing.T) {
	for id, box := range ceraEvent.Boxes {
		if box.Mode != "sel" {
			continue
		}
		for category, pool := range box.Categories {
			for _, it := range pool {
				awards, e := activityBoxAwards(box, 1, category, []uint32{it.Template}, nil)
				n := max(box.SelectNum, 1)
				if box.SelectNum == 0 {
					n = len(pool)
				}
				if e != nil || len(awards) != n || (box.SelectNum == 1 && awards[0].Template != it.Template) {
					t.Fatalf("box %d category %d template %d: %+v %v", id, category, it.Template, awards, e)
				}
			}
			if _, e := activityBoxAwards(box, 1, category, []uint32{0xffffffff}, nil); e == nil {
				t.Fatalf("box %d accepted an undefined child", id)
			}
		}
	}
	ctx := context.Background()
	s, svc, role := setupBoosterTestStore(t, nil)
	const cloneChild = 590005081
	b := inventory.Bag{Version: "ordinary-bag-v1", Gold: 6000000}
	b.Items = []inventory.BagItem{{Slot: 65, Template: cloneChild, Amount: 1}}
	for i := uint16(66); i <= 120; i++ {
		b.Items = append(b.Items, inventory.BagItem{Slot: i, Template: 590005190, Amount: 1})
	}
	for i := uint16(0); i < inventory.AvatarBagCapacity; i++ {
		b.Avatars = append(b.Avatars, inventory.BagEquipment{Slot: i, Template: ceraEvent.Boxes[cloneChild].Categories[0][0].Template})
	}
	role = seedEventShopBag(t, s, role, b)
	lines, e := premiumOrder(eventCartRequest(3400037))
	if e != nil {
		t.Fatal(e)
	}
	if _, applied, e := s.CompletePremiumCart(ctx, role.AccountID, role.ID, "no-space", lines, premiumDelivery(svc.Catalog, svc.BagRules)); e == nil || applied {
		t.Fatal("full consumable bag charged a purchase or ignored native stack limit 1")
	}
	p := activityOpenRequest(65, 160, 0, 0)
	if _, _, _, applied, handled, e := tryCeraEventOpen(ctx, s, nil, svc, role.AccountID, role, 160, []byte("full-avatar"), p, nil); e == nil || applied || !handled {
		t.Fatal("full avatar bag took the source box")
	}
	final, e := s.LiveCharacter(role.AccountID, role.ID)
	if e != nil || !bytes.Equal(final.State, role.State) {
		t.Fatalf("a refused buy/open changed the saved inventory: %v", e)
	}
}

func TestUS100ActivityShopRejectedFundsAndMultiOpen(t *testing.T) {
	ctx := context.Background()
	s, svc, role := setupBoosterTestStore(t, nil)
	role = seedEventShopBag(t, s, role, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1, Items: []inventory.BagItem{
		{Slot: 68, Template: 590005813, Amount: 2},
		{Slot: 69, Template: 590005811, Amount: 999},
	}})
	lines, e := premiumOrder(eventCartRequest(3400150))
	if e != nil {
		t.Fatal(e)
	}
	if _, applied, e := s.CompletePremiumCart(ctx, role.AccountID, role.ID, "no-money", lines, premiumDelivery(svc.Catalog, svc.BagRules)); e == nil || applied {
		t.Fatal("purchase succeeded without enough gold")
	}
	same, e := s.LiveCharacter(role.AccountID, role.ID)
	if e != nil || !bytes.Equal(same.State, role.State) {
		t.Fatalf("insufficient-gold purchase changed the bag: %v", e)
	}
	req := activityOpenRequest(68, 160, 0, 0)
	binary.LittleEndian.PutUint32(req[2:], 2)
	saved, packets, box, award, qty, applied, e := openBoosterBox(ctx, s, nil, svc, role.AccountID, role, []byte("two-boxes"), req, nil)
	if e != nil || !applied || box != 590005813 || award != 590005811 || qty != 2 ||
		len(packets) == 0 || packets[0].ID != 160 {
		t.Fatalf("normal CMD160 path did not settle the batch: %d %d %d %v", box, award, qty, e)
	}
	got, e := inventory.ReadBag(saved.State)
	if e != nil || got.Gold != 1 || len(got.Items) != 2 {
		t.Fatalf("bad batch result: %+v %v", got, e)
	}
	var split []int
	for _, v := range got.Items {
		if v.Template != 590005811 {
			t.Fatalf("unexpected template %d", v.Template)
		}
		split = append(split, int(v.Amount))
	}
	sort.Ints(split)
	if split[0] != 1 || split[1] != 1000 {
		t.Fatalf("batch crossed native maximum stack size: %v", split)
	}
}
