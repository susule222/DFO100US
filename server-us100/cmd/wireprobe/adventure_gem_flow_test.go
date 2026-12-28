package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"encoding/binary"
	"testing"
	"time"
)

func TestAdventureShopBuyAdventureGemRoutesOnlyToSpace2AAndSummons(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 13, 10, 11, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)

	// Give the account 200 Adventure Coins so it can buy 1x Adventure Gem (10316361, cost 100).
	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.AdventureCoins = 200
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	// Buy 1x Adventure Gem (10316361) from Adventure Coin Shop (shopIdx=3).
	buyReq := make([]byte, 10)
	buyReq[0] = adventureCoinShopIdx
	binary.LittleEndian.PutUint32(buyReq[1:5], 10316361)
	binary.LittleEndian.PutUint32(buyReq[5:9], 1)
	plan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAdventureShopBuy, []byte("buy-adv-gem-10316361"), buyReq, now)
	if err != nil {
		t.Fatalf("buy Adventure Gem failed: %v", err)
	}

	bag, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatal(err)
	}
	acct2A, err := store.AccountSpace2A(acctID)
	if err != nil {
		t.Fatal(err)
	}
	if acct2A[10316361] != 1 {
		t.Fatalf("expected account Space2A[10316361]=1, got %+v", acct2A)
	}
	if bag.Space2A[10316361] != 0 {
		t.Fatalf("expected legacy per-character Space2A[10316361]=0, got %+v", bag.Space2A)
	}
	for _, it := range bag.Items {
		if it.Template == 10316361 {
			t.Fatalf("Adventure Gem 10316361 must not enter Space 0 bag tab: %+v", bag.Items)
		}
	}

	// Verify NOTI 14 Space 0x2a reports {Slot: 2, Template: 10316361, Amount: 1},
	// and NOTI 14 Space 0 contains no 10316361 row.
	var sawSpace2AGem bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			for _, row := range decodeUS224InventoryUpdateRows(t, p.Payload) {
				if binary.LittleEndian.Uint32(row[2:6]) == 10316361 {
					t.Fatalf("NOTI 14 Space 0 must not contain Adventure Gem 10316361")
				}
			}
		}
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == protocol.DanjiInventorySpace {
			rows := compatDecodeSpace2ARows(t, p.Payload)
			if r, ok := rows[2]; ok && r == [2]uint32{10316361, 1} {
				sawSpace2AGem = true
			}
		}
	}
	if !sawSpace2AGem {
		t.Fatalf("expected NOTI 14 Space 0x2a slot 2 = (10316361, 1)")
	}

	// Verify NOTI 13 Space 0x2a restore also reports {Slot: 2, Template: 10316361, Amount: 1}.
	restore2A, err := danjiSpaceRestorePayloadWithAccount(ws.role.State, acct2A)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := compatDecodeSpace2ARows(t, restore2A)[2]; !ok || r != [2]uint32{10316361, 1} {
		t.Fatalf("expected NOTI 13 Space 0x2a slot 2 = (10316361, 1), got ok=%v row=%+v", ok, r)
	}

	// Spend that 1x Adventure Gem on Ruby 1x Mercenary Summon (CMD 1801, summonType=0).
	summonReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(summonReq[0:4], protocol.AradMercSummonRuby1)
	summonPlan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("summon-adv-gem-1"), summonReq, now.Add(time.Second))
	if err != nil {
		t.Fatalf("Ruby 1x summon failed: %v", err)
	}
	bagAfter, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatal(err)
	}
	acct2AAfter, err := store.AccountSpace2A(acctID)
	if err != nil {
		t.Fatal(err)
	}
	if acct2AAfter[10316361] != 0 || bagAfter.Space2A[10316361] != 0 || bagTemplateTotal(bagAfter, 10316361) != 0 {
		t.Fatalf("expected Adventure Gem balance 0 after summon, got acct=%+v bag=%+v", acct2AAfter, bagAfter.Space2A)
	}
	var sawSpace2AClear bool
	for _, p := range summonPlan {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == protocol.DanjiInventorySpace {
			rows := compatDecodeSpace2ARows(t, p.Payload)
			if r, ok := rows[2]; ok && r == [2]uint32{0xffffffff, 0} {
				sawSpace2AClear = true
			}
		}
	}
	if !sawSpace2AClear {
		t.Fatalf("expected NOTI 14 Space 0x2a to clear slot 2 after spending last Adventure Gem")
	}
}
