package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func loadPixelMaterialVendor(t *testing.T) catalog.PixelMaterialVendor {
	t.Helper()
	p := os.Getenv("US100_TEST_PIXEL_MATERIAL_SOURCE")
	if p == "" {
		t.Skip("pinned Pixel source vendor not supplied")
	}
	read := func(loc, rel, digest string) catalog.ScriptRecord {
		t.Helper()
		stem := filepath.Join(p, loc)
		raw, err := os.ReadFile(stem + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
			t.Fatalf("incorrect audited material source %s: %v", rel, err)
		}
		buf, err := os.ReadFile(stem + ".tokens.json")
		entry := catalog.ScriptRecord{Path: "live/event/kor/2021/1021_legendofbits/evt/" + rel, SHA256: digest}
		if err != nil || json.Unmarshal(buf, &entry.Cells) != nil {
			t.Fatalf("incorrect material source tokens %s: %v", rel, err)
		}
		return entry
	}
	src := catalog.PixelMaterialVendorSources{
		ShopIndex: read("source/00-shop.evt", "shop.evt", "df0b8e1de551b3b4206912f79f1b80ec253c7c7afe3daa2f3207c4430db91018"),
		NPCIndex:  read("source/02-npc.evt", "npc.evt", "aa4d896db244ee99e76844747e133a5bc9422660c123e8eeef7f4af54ba5861b"),
		ItemIndex: read("source/01-item.evt", "item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067"),
		NPC:       read("material/05-08_material_shop.evt", "npc/building/08_material_shop.evt", "00b9ea63f3c906ec9df6c301fbad145bc529c07d70bd4e30d62bfbf68a90a457"),
		Shop:      read("stock/02-08_material_shop_lv1.evt", "shop/08_material_shop_lv1.evt", "11c58e1c9ff3d452c9501cc622e966ed86c93ba967296d0fe8654e1209cb0100"),
		Map:       read("stock/04-map.evt", "map.evt", "977eb5211ad2d06010dae5b06545b4dc64ada5f31aabe73f15e2d1ebc96baff5"),
		Items: [4]catalog.ScriptRecord{
			read("material/00-01.evt", "item/material/01.evt", "aa441e2ab9ef54656edda88c41c7671bd13aac94d5700c59d38f61d89227d21d"),
			read("material/01-02.evt", "item/material/02.evt", "5b256db589a6d674f095dcf8c9096a727c3aedfa93bf148e36263a28babc962f"),
			read("material/02-03.evt", "item/material/03.evt", "28a1657e06036143d06fdf790efb7f4bd616367172d81d4e20cb4e6de9ee3812"),
			read("material/03-04.evt", "item/material/04.evt", "af46068a2796d8c6be9c4b673d1200db0eb64a84f49a074e6883e31174dcadc8"),
		},
	}
	c, err := catalog.ParsePixelMaterialVendor(src)
	if err != nil {
		t.Fatal(err)
	}
	for i, cell := range src.Items[0].Cells {
		if cell.Text == "[price]" {
			src.Items[0].Cells[i+1].Value = 124
		}
	}
	if _, err := catalog.ParsePixelMaterialVendor(src); err == nil {
		t.Fatal("tampered Pixel price qualified")
	}
	return c
}

func TestPixelMaterialVendorCommitsStarterPurseAndInventory(t *testing.T) {
	profile := loadPixelMaterialVendor(t)
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("pinned Pixel activity rules not supplied")
	}
	var src struct {
		Pixel catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil || json.Unmarshal(raw, &src) != nil {
		t.Fatalf("invalid Pixel activity data: %v", err)
	}
	rules, gear := loadPixelMedicineFixture(t), loadPixelEntryGear(t)
	town, _ := loadPixelTownFixture(t)
	f := newPassFlowFixture(t, 516)
	role, peer := f.role(t, "PixelShop", 1, 4), f.role(t, "PixelShopPeer", 1, 4)
	who := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796342400"}
	ctx := context.Background()
	now := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	body := make([]byte, protocol.PixelSnapshotSize)
	body[0], body[0x4e], body[0x708] = 1, 1, 0xbc
	seed, err := newPixelActivityReplay(who, src.Pixel, rules, body)
	if err != nil {
		t.Fatal(err)
	}
	// Native panel startup copies the authored ID of the initiating NPC
	// into the last request word. Use the actual r59 source value, not the
	// arbitrary r58 fixture.
	const npc = 240
	scene := pixelMaterialScene{owner: who, area: 1000, npc: npc, shop: 41, x: 7710, y: 4230}
	r := pixelMaterialVendorReplay{activity: seed, profile: profile, town: town, scene: scene}
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	bodyFor := func(item, count uint32) []byte { return makeEventCMD(617, 7, item, count, 41, npc) }
	press := func(view pixelMaterialVendorReplay, active storage.PixelFatigueOwner, at pixelMaterialScene, panel pixelMaterialPanel,
		op string, cmd uint16, body []byte,
	) ([]outboundPacket, bool, error) {
		return view.buyFromPanel(ctx, f.store, active, at, panel, day, op, cmd, body, now)
	}
	rejectPanel := func(view pixelMaterialVendorReplay, active storage.PixelFatigueOwner, at pixelMaterialScene, panel pixelMaterialPanel,
		cmd uint16, body []byte,
	) {
		t.Helper()
		rev := f.store.Database().Revision()
		if frames, made, err := press(view, active, at, panel, id(1), cmd, body); err == nil || made ||
			len(frames) != 0 || f.store.Database().Revision() != rev {
			t.Fatalf("rejected panel request mutated wallet or sent a reply: %x %v", body, err)
		}
	}
	if panel, out, err := r.open(ctx, f.store, who, scene, day, now); err == nil ||
		panel != (pixelMaterialPanel{}) || len(out.Payload) != 0 {
		t.Fatal("material shop opened or emitted a frame without source first entry")
	}
	if _, made, err := r.purchase(ctx, f.store, who, scene, day, id(1), 2, 1, now); err == nil || made {
		t.Fatal("material shop drew on a counterfeit wallet")
	}
	rejectPanel(r, who, scene, pixelMaterialPanel{}, protocol.CmdEventQuery, bodyFor(2, 2))
	r.activity, _, err = seed.firstEntry(ctx, f.store, who, gear, town, day, now)
	if err != nil {
		t.Fatal(err)
	}
	check := func(out outboundPacket, gold uint32, more ...protocol.PixelSnapshotStack) {
		t.Helper()
		s, err := protocol.DecodePixelSnapshot(out.Payload)
		want := append([]protocol.PixelSnapshotStack{{Item: 1001, Amount: 1}}, more...)
		if out.ID != 2157 || out.Kind != 0 || err != nil || s.Gold() != gold ||
			!slices.Equal(s.Stacks(), want) || s.Equipment() != [4]uint16{1001} || out.Payload[0x708] != 0xbc {
			t.Fatalf("wrong Pixel wallet or inventory: gold=%d stacks=%+v %v", s.Gold(), s.Stacks(), err)
		}
		if counters, err := s.PurchaseCounters(); err != nil || len(counters) != 0 {
			t.Fatal("uncapped materials changed shop limit rows")
		}
	}
	checkPanel := func(frames []outboundPacket, gold uint32, stacks ...protocol.PixelSnapshotStack) {
		t.Helper()
		if len(frames) != 2 || frames[0].ID != 2157 ||
			frames[1].ID != protocol.CmdEventQuery || frames[1].Kind != 1 ||
			!bytes.Equal(frames[1].Payload, protocol.PixelNormalShopACK()) {
			t.Fatalf("panel did not get committed wallet before ACK681: %+v", frames)
		}
		check(frames[0], gold, stacks...)
	}
	panel, opened, err := r.open(ctx, f.store, who, scene, day, now)
	if err != nil {
		t.Fatal(err)
	}
	if panel != (pixelMaterialPanel{scene: scene, day: day, window: 4}) {
		t.Fatalf("wrong source dialogue panel: %+v", panel)
	}
	check(opened, 500)
	reject := func(view pixelMaterialVendorReplay, active storage.PixelFatigueOwner, at pixelMaterialScene, item, count uint16) {
		t.Helper()
		rev := f.store.Database().Revision()
		if p, made, err := view.purchase(ctx, f.store, active, at, day, id(1), item, count, now); err == nil || made ||
			len(p.Payload) != 0 || f.store.Database().Revision() != rev {
			t.Fatalf("invalid Pixel purchase wrote state or emitted a frame: %v", err)
		}
	}
	reject(r, who, scene, 1002, 1)
	reject(r, who, scene, 2, 0)
	reject(r, who, scene, 2, 5)
	other := who
	other.Role = peer.ID
	reject(r, other, scene, 2, 1)
	wrong := scene
	wrong.shop = 42
	reject(r, who, wrong, 2, 1)
	wrong = scene
	wrong.x--
	reject(r, who, wrong, 2, 1)
	wrong = scene
	wrong.endingDiscount = true
	reject(r, who, wrong, 2, 1)
	bad := bytes.Clone(opened.Payload)
	bad[0x72] = 0xbe // the first unused stack row contains an opaque sentinel
	badBase, err := newPixelActivityReplay(who, src.Pixel, rules, bad)
	if err != nil {
		t.Fatal(err)
	}
	badVendor := r
	badVendor.activity = badBase
	reject(badVendor, who, scene, 2, 2)
	rejectPanel(badVendor, who, scene, panel, protocol.CmdEventQuery, bodyFor(2, 2))
	t.Run("dialogue_open_scopes_panel_to_role_town_vendor_day", func(t *testing.T) {
		cases := []pixelMaterialScene{scene, scene, scene, scene, scene, scene, scene}
		cases[0].owner = other
		cases[1].npc++
		cases[2].shop++
		cases[3].area++
		cases[4].y++
		cases[5].grade++
		cases[6].endingDiscount = true
		for _, at := range cases {
			view := r
			view.scene = at // the archived source profile remains trusted
			rev := f.store.Database().Revision()
			if p, out, e := view.open(ctx, f.store, who, at, day, now); e == nil ||
				p != (pixelMaterialPanel{}) || len(out.Payload) != 0 || f.store.Database().Revision() != rev {
				t.Fatalf("wrong scene opened a panel or wrote state: %+v", at)
			}
		}
		rejectPanel(r, who, scene, pixelMaterialPanel{}, protocol.CmdEventQuery, bodyFor(2, 2))
		wrongType := panel
		wrongType.window = 5
		rejectPanel(r, who, scene, wrongType, protocol.CmdEventQuery, bodyFor(2, 2))
		wrongOwner := panel
		wrongOwner.scene.owner = other
		rejectPanel(r, who, scene, wrongOwner, protocol.CmdEventQuery, bodyFor(2, 2))
		wrongDay := panel
		wrongDay.day = now.AddDate(0, 0, -1).Format(time.DateOnly)
		rejectPanel(r, who, scene, wrongDay, protocol.CmdEventQuery, bodyFor(2, 2))
	})
	t.Run("panel_rejects_unbound_or_wrong_request", func(t *testing.T) {
		for _, body := range [][]byte{
			bodyFor(0x10002, 2), bodyFor(1002, 2), bodyFor(2, 0), bodyFor(2, 5),
			makeEventCMD(617, 7, 2, 2, 42, npc),
			makeEventCMD(617, 7, 2, 2, 0x10029, npc), // must not narrow to shop 41
			makeEventCMD(617, 7, 2, 2, 41, npc+1),
			makeEventCMD(617, 7, 2, 2, 41, 0x100f0), // must not narrow to NPC 240
			makeEventCMD(617, 7, 2, 2, 41, 90240),   // old arbitrary r58 origin
			makeEventCMD(617, 7, 2, 2, 41, 0xffffffff),
			makeEventCMD(617, 6, 2, 2, 41),
			bodyFor(2, 2)[:23], append(bodyFor(2, 2), 0),
		} {
			rejectPanel(r, who, scene, panel, protocol.CmdEventQuery, body)
		}
		rejectPanel(r, who, scene, panel, protocol.CmdEventAction, bodyFor(2, 2))
		rejectPanel(r, other, scene, panel, protocol.CmdEventQuery, bodyFor(2, 2))
		higher := r
		higher.scene.grade++
		rejectPanel(higher, who, higher.scene, panel, protocol.CmdEventQuery, bodyFor(2, 2))
	})
	var wg sync.WaitGroup
	type reply struct {
		frames  []outboundPacket
		applied bool
		err     error
	}
	results := make(chan reply, 6)
	for range 6 {
		wg.Go(func() {
			frames, made, err := press(r, who, scene, panel, id(1), protocol.CmdEventQuery, bodyFor(2, 2))
			results <- reply{frames, made, err}
		})
	}
	wg.Wait()
	close(results)
	n := 0
	for got := range results {
		if got.err != nil {
			t.Fatalf("could not retry valid purchase: %v", got.err)
		}
		checkPanel(got.frames, 250, protocol.PixelSnapshotStack{Item: 2, Amount: 2})
		if got.applied {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("one purchase receipt debited %d times", n)
	}
	reject(r, who, scene, 2, 1) // conflicting retry, same receipt
	rejectPanel(r, who, scene, panel, protocol.CmdEventQuery, bodyFor(2, 1))
	last, made, err := press(r, who, scene, panel, id(2), protocol.CmdEventQuery, bodyFor(5, 2))
	if err != nil || !made {
		t.Fatalf("second valid purchase failed: %v", err)
	}
	want := []protocol.PixelSnapshotStack{{Item: 2, Amount: 2}, {Item: 5, Amount: 2}}
	checkPanel(last, 0, want...)
	rev := f.store.Database().Revision()
	if _, made, err := r.purchase(ctx, f.store, who, scene, day, id(3), 3, 1, now); err == nil || made {
		t.Fatal("zero balance bought another material")
	}
	if frames, reused, err := press(r, who, scene, panel, id(1), protocol.CmdEventQuery, bodyFor(2, 2)); err != nil || reused {
		t.Fatal("retry after another purchase returned a stale balance or repeated credit")
	} else {
		checkPanel(frames, 0, want...)
	}
	fresh, err := newPixelActivityReplay(who, src.Pixel, rules, opened.Payload)
	if err != nil {
		t.Fatal(err)
	}
	r.activity = fresh
	tomorrow := now.AddDate(0, 0, 1)
	tomorrowDay := tomorrow.Format(time.DateOnly)
	nextPanel, reopened, err := r.open(ctx, f.store, who, scene, tomorrowDay, tomorrow)
	if err != nil {
		t.Fatal(err)
	}
	check(reopened, 0, want...)
	for _, p := range []pixelMaterialPanel{panel, nextPanel} {
		reply, made, err := r.buyFromPanel(ctx, f.store, who, scene, p, tomorrowDay, id(1), protocol.CmdEventQuery, bodyFor(2, 2), tomorrow)
		if p == panel {
			if err == nil || made || len(reply) != 0 {
				t.Fatal("prior-day panel used the reopened scene")
			}
		} else {
			if err != nil || made {
				t.Fatalf("new panel could not read the old receipt without a debit: %v", err)
			}
			checkPanel(reply, 0, want...)
		}
	}
	saved, err := f.store.LiveCharacter(role.AccountID, role.ID)
	if err != nil || !bytes.Equal(saved.State, role.State) || f.store.Database().Revision() != rev {
		t.Fatal("material shop replay/reset changed the ordinary character or persisted extra mutations")
	}
}
