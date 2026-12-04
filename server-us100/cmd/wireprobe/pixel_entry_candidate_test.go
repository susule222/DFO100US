package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func loadPixelEntryGear(t *testing.T) catalog.PixelStarterEquipment {
	t.Helper()
	root := os.Getenv("US100_TEST_PIXEL_STARTER_SOURCE")
	if root == "" {
		t.Skip("audited Pixel starter equipment source not supplied")
	}
	const prefix = "live/event/kor/2021/1021_legendofbits/evt/"
	read := func(stem, rel, want string) catalog.ScriptRecord {
		t.Helper()
		base := filepath.Join(root, stem)
		b, err := os.ReadFile(base + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != want {
			t.Fatalf("incorrect starter item source %s: %v", rel, err)
		}
		cells, err := os.ReadFile(base + ".tokens.json")
		out := catalog.ScriptRecord{Path: prefix + rel, SHA256: want}
		if err != nil || json.Unmarshal(cells, &out.Cells) != nil {
			t.Fatalf("incorrect starter item source cells %s: %v", rel, err)
		}
		return out
	}
	item := read("00-weapon_01.evt", "item/equipment/weapon_01.evt", "0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723")
	index := read("01-item.evt", "item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067")
	event := read("02-legendofbitsevent.evt", "legendofbitsevent.evt", "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6")
	gear, err := catalog.ParsePixelStarterEquipment(event, index, item)
	if err != nil {
		t.Fatal(err)
	}
	item.Cells = slices.Clone(item.Cells)
	for i := range item.Cells {
		if item.Cells[i].Text == "weapon" {
			item.Cells[i].Text = "armor"
		}
	}
	if _, err := catalog.ParsePixelStarterEquipment(event, index, item); err == nil {
		t.Fatal("equipment parser accepted another category")
	}
	return gear
}

func TestPixelFirstEntryCommitsSourceLoadoutOnlyOnce(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("audited Pixel activity rules not supplied")
	}
	var src struct {
		Pixel catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil || json.Unmarshal(raw, &src) != nil {
		t.Fatalf("invalid audited starter data: %v", err)
	}
	rules := loadPixelMedicineFixture(t)
	gear := loadPixelEntryGear(t)
	town, _ := loadPixelTownFixture(t)
	f := newPassFlowFixture(t, 516)
	db, role := f.store, f.role(t, "PixelFirstTown", 1, 4)
	otherRole := f.role(t, "PixelTownPeer", 1, 4)
	ctx := context.Background()
	who := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796169600"}
	const day = "2026-12-03"
	now, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatal(err)
	}
	base := bytes.Repeat([]byte{0x6d}, protocol.PixelSnapshotSize)
	base[0] = 1
	binary.LittleEndian.PutUint32(base[4:], 0)
	binary.LittleEndian.PutUint16(base[0x4c:], 0)
	binary.LittleEndian.PutUint16(base[0x4e:], 1)
	binary.LittleEndian.PutUint32(base[0x50:], 0)
	clear(base[0x58:0x60])
	binary.LittleEndian.PutUint16(base[0x6c:], 1)
	binary.LittleEndian.PutUint16(base[0x6e:], 3000)
	binary.LittleEndian.PutUint16(base[0x70:], 2)
	clear(base[0x72:0x76])
	base[0x08], base[0x710] = 0, 0
	clear(base[0x7a8:0x7aa])
	newReplay := func(body []byte) pixelActivityReplay {
		t.Helper()
		v, err := newPixelActivityReplay(who, src.Pixel, rules, body)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	rev := db.Database().Revision()
	actorBefore, err := db.LiveCharacter(who.Account, who.Role)
	if err != nil {
		t.Fatal(err)
	}
	badPadding := bytes.Clone(base)
	badPadding[0x73] = 1
	badInventory := bytes.Clone(base)
	binary.LittleEndian.PutUint16(badInventory[0x6e:], 1002)
	badEquip := bytes.Clone(base)
	binary.LittleEndian.PutUint16(badEquip[0x58:], 1002)
	badOtherSlot := bytes.Clone(base)
	binary.LittleEndian.PutUint16(badOtherSlot[0x5a:], 1001)
	badTemplate := bytes.Clone(base)
	binary.LittleEndian.PutUint16(badTemplate[0x4c:], 10)
	badTownRecords := bytes.Clone(base)
	badTownRecords[0x710] = 51
	zero := make([]byte, len(base))
	if _, err := newPixelActivityReplay(who, src.Pixel, rules, zero); err == nil {
		t.Fatal("all-zero NOTI was treated as an initializer")
	}
	for _, body := range [][]byte{badPadding, badInventory, badEquip, badOtherSlot, badTemplate, badTownRecords} {
		if _, _, err := newReplay(body).firstEntry(ctx, db, who, gear, town, day, now); err == nil {
			t.Fatal("bad first-entry wallet, equipment, or actor mutated the entitlement")
		}
	}
	v := newReplay(base)
	other := who
	other.Role = otherRole.ID
	if _, _, err := v.firstEntry(ctx, db, other, gear, town, day, now); err == nil {
		t.Fatal("wrong role consumed the first-entry entitlement")
	}
	if _, _, err := v.firstEntry(ctx, db, who, catalog.PixelStarterEquipment{}, town, day, now); err == nil {
		t.Fatal("unverified gear consumed the first-entry entitlement")
	}
	if _, _, err := v.firstEntry(ctx, db, who, gear, catalog.PixelTownBootstrap{}, day, now); err == nil {
		t.Fatal("absent town profile consumed the first-entry entitlement")
	}
	if db.Database().Revision() != rev {
		t.Fatal("rejected first entry persisted")
	}
	next, n, err := v.firstEntry(ctx, db, who, gear, town, day, now)
	if err != nil || n.ID != protocol.NotiPixelSnapshot || n.Kind != 0 {
		t.Fatalf("failed first-entry candidate: %d/%d %v", n.Kind, n.ID, err)
	}
	out, err := protocol.DecodePixelSnapshot(n.Payload)
	wantStack := []protocol.PixelSnapshotStack{{Item: 3000, Amount: 2}, {Item: 1001, Amount: 1}}
	if err != nil || out.Gold() != 500 || !slices.Equal(out.Stacks(), wantStack) || out.Equipment() != [4]uint16{1001} ||
		out.Progress() != (protocol.PixelSnapshotProgress{Level: 1, Fatigue: 156}) {
		t.Fatalf("incorrect starter wallet/stacks/gear/progress: %d %+v %+v %+v %v", out.Gold(), out.Stacks(), out.Equipment(), out.Progress(), err)
	}
	for i := range base {
		if (i >= 4 && i < 8) || (i >= 0x54 && i < 0x5a) || (i >= 0x6c && i < 0x6e) || (i >= 0x72 && i < 0x76) {
			continue
		}
		if base[i] != n.Payload[i] {
			t.Fatalf("unexpected change to opaque/untouched byte %#x", i)
		}
	}
	rev = db.Database().Revision()
	req := []byte{0x69, 2, 0, 0, 10, 0, 0, 0}
	packets, err := next.query(ctx, db, who, day, "", now, protocol.CmdEventQuery, req)
	if err != nil || len(packets) != 2 || !bytes.Equal(packets[0].Payload, n.Payload) {
		t.Fatalf("read-only reopen lost starter state: %v", err)
	}
	reopen := newReplay(n.Payload)
	spawn, prime, err := reopen.resumeFirstTown(ctx, db, who, town, day, now)
	if err != nil || spawn != (catalog.PixelTownSpawn{Avatar: 0, Area: 1000, X: 6870, Y: 4900}) ||
		prime.Kind != 0 || prime.ID != 2157 || !bytes.Equal(n.Payload, prime.Payload) {
		t.Fatalf("record or trusted active base lost first-town binding: %+v %v", spawn, err)
	}
	if _, err := db.ReadPixelFirstTown(ctx, other, town); err == nil {
		t.Fatal("same-account peer inherited the first-town actor")
	}
	newSeason := who
	newSeason.Season = "1796774400"
	if _, err := db.ReadPixelFirstTown(ctx, newSeason, town); err == nil {
		t.Fatal("a different season inherited the original town binding")
	}
	if _, _, err := newReplay(badTemplate).resumeFirstTown(ctx, db, who, town, day, now); err == nil {
		t.Fatal("reopen ignored wrong native template")
	}
	badTownRecords = bytes.Clone(n.Payload)
	binary.LittleEndian.PutUint16(badTownRecords[0x7a8:], 301)
	if _, _, err := newReplay(badTownRecords).resumeFirstTown(ctx, db, who, town, day, now); err == nil {
		t.Fatal("reopen accepted more purchase counters than the native array")
	}
	if _, _, err := v.firstEntry(ctx, db, who, gear, town, day, now); err == nil || db.Database().Revision() != rev {
		t.Fatal("first-entry entitlement was issued again")
	}
	actorAfter, err := db.LiveCharacter(who.Account, who.Role)
	if err != nil || !bytes.Equal(actorBefore.State, actorAfter.State) {
		t.Fatalf("first-entry candidate touched the ordinary role: %v", err)
	}
}
