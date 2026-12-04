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

func TestPixelNativeWeaponSwitchOwnershipLevelAndReplay(t *testing.T) {
	dir := os.Getenv("US100_TEST_PIXEL_WEAPON_SOURCE")
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	rosterFile := os.Getenv("US100_TEST_PIXEL_ENCOUNTER_SOURCE")
	if dir == "" || bundle == "" || rosterFile == "" {
		t.Skip("pinned Pixel weapon, activity and encounter exports required")
	}
	decode := func(path string, out any) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	const lane = "live/event/kor/2021/1021_legendofbits/evt/"
	rec := func(stem, path, want string) catalog.ScriptRecord {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, stem+".bin"))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != want {
			t.Fatalf("unverified starter weapon source %s: %v", stem, err)
		}
		out := catalog.ScriptRecord{Path: lane + path, SHA256: want}
		decode(filepath.Join(dir, stem+".tokens.json"), &out.Cells)
		return out
	}
	index := rec("04-item.evt", "item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067")
	gear, err := catalog.ParsePixelWeaponReplay(index, [3]catalog.ScriptRecord{
		rec("00-weapon_01.evt", "item/equipment/weapon_01.evt", "0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723"),
		rec("01-weapon_02.evt", "item/equipment/weapon_02.evt", "8cc5fc07283c20c28e65e46ec279d38470599c7c7b2398ce89ad64b394105f77"),
		rec("02-weapon_03.evt", "item/equipment/weapon_03.evt", "8a1665f12dd9df76949a5634fee27c00312fdeaf345a098303b5f053adb8ac68"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var src struct {
		Pixel catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	decode(filepath.Join(bundle, "source-rules.json"), &src)
	var enc struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	decode(rosterFile, &enc)
	roster, err := catalog.ParsePixelEncounterCatalog(enc.Index, enc.Layout, enc.Scripts)
	if err != nil {
		t.Fatal(err)
	}
	mob := -1
	var highest uint32
	for i, spawn := range roster.Spawns {
		if exp := roster.Monsters[spawn.Monster].EXP; exp > highest {
			mob, highest = i, exp
		}
	}
	if mob < 0 {
		t.Fatal("missing exact source replay encounter")
	}
	f := newPassFlowFixture(t, 516)
	role := f.role(t, "PixelWeapon", 1, 4)
	other := f.role(t, "PixelGearPeer", 1, 4)
	who := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796169600"}
	peer := who
	peer.Role = other.ID
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	med := loadPixelMedicineFixture(t)
	base := make([]byte, protocol.PixelSnapshotSize)
	base[0] = 1
	binary.LittleEndian.PutUint16(base[0x4e:], 1)
	binary.LittleEndian.PutUint16(base[0x58:], 1001)
	binary.LittleEndian.PutUint16(base[0x5a:], 1040) // leave other roles' equipment fields alone
	stack := func(s []byte, ids ...uint16) {
		binary.LittleEndian.PutUint16(s[0x6c:], uint16(len(ids)))
		for i, id := range ids {
			binary.LittleEndian.PutUint16(s[0x6e+4*i:], id)
			binary.LittleEndian.PutUint16(s[0x70+4*i:], 1)
		}
	}
	stack(base, 1001, 1002, 1040, 3000)
	base[0x60], base[0xb00] = 0x37, 0xde
	view := func(who storage.PixelFatigueOwner, body []byte) pixelActivityReplay {
		t.Helper()
		v, err := newPixelActivityReplay(who, src.Pixel, med, body)
		if err != nil {
			t.Fatal(err)
		}
		return v.withWeaponReplay(gear)
	}
	v := view(who, base)
	word := func(slot, item uint32) []byte {
		p := binary.LittleEndian.AppendUint32(nil, 617)
		for _, w := range [...]uint32{2, slot, item} {
			p = binary.LittleEndian.AppendUint32(p, w)
		}
		return p
	}
	query := func(v pixelActivityReplay, actor storage.PixelFatigueOwner, op string, p []byte) ([]outboundPacket, error) {
		return v.query(ctx, f.store, actor, day, op, now, protocol.CmdEventQuery, p)
	}
	reject := func(v pixelActivityReplay, actor storage.PixelFatigueOwner, id string, p []byte) {
		t.Helper()
		before := f.store.Database().Revision()
		if plan, err := query(v, actor, id, p); err == nil || len(plan) != 0 || f.store.Database().Revision() != before {
			t.Fatalf("invalid weapon selection mutated storage or acknowledged: %v", err)
		}
	}
	const a, b = "000000000000000000000000000000a1", "000000000000000000000000000000b1"
	reject(v, who, a, word(0, 1001)) // no trusted seed
	if err := v.seedWeaponReplay(ctx, f.store, who, day); err != nil {
		t.Fatal(err)
	}
	if err := v.seedWeaponReplay(ctx, f.store, who, day); err == nil {
		t.Fatal("fresh snapshot overwrote a saved candidate inventory")
	}
	reject(v, who, a, word(0, 1002)) // ordinary character level does not qualify
	reject(v, who, a, word(1, 1002))
	reject(v, who, a, word(0, 0xffffffff))
	reject(v, who, a, word(0, 3000))
	reject(v, peer, a, word(0, 1001))
	reject(view(peer, base), peer, a, word(0, 1001)) // same account still owns a different loadout
	var expToLevel20 uint32
	for _, xp := range src.Pixel.LevelXP[:19] {
		expToLevel20 += xp
	}
	n := (expToLevel20 + highest - 1) / highest
	if n > src.Pixel.DailyRecovery/src.Pixel.Fatigue[0] {
		t.Fatalf("fixture cannot reach level 20 within the budget: %d kills", n)
	}
	for i := range n {
		if _, changed, err := f.store.SettlePixelEncounter(ctx, who, day, src.Pixel, roster, mob, fmt.Sprintf("%032x", i+1)); err != nil || !changed {
			t.Fatalf("trusted replay EXP failed: %v", err)
		}
	}
	before, err := v.prime(ctx, f.store, who, day, now)
	if err != nil {
		t.Fatal(err)
	}
	first, err := protocol.DecodePixelSnapshot(before.Payload)
	if err != nil || first.Progress().Level < 20 {
		t.Fatalf("replay did not reach source gate level: %+v %v", first.Progress(), err)
	}
	fake := slices.Clone(base)
	stack(fake, 1001, 1002, 1003, 1040, 3000)
	reject(view(who, fake), who, a, word(0, 1003)) // base alone cannot add ownership
	peerView := view(peer, fake)                   // a different trusted fixture really owns 1003
	if err := peerView.seedWeaponReplay(ctx, f.store, peer, day); err != nil {
		t.Fatal(err)
	}
	peerPlan, err := query(peerView, peer, a, word(0, 1003))
	if err != nil || len(peerPlan) != 2 || binary.LittleEndian.Uint16(peerPlan[0].Payload[0x58:]) != 1003 {
		t.Fatalf("eligible owner could not equip the third exact source weapon: %v", err)
	}
	mine, err := v.prime(ctx, f.store, who, day, now)
	if err != nil || !bytes.Equal(mine.Payload, before.Payload) {
		t.Fatal("same-account candidate weapon switch crossed role boundary")
	}
	stale := slices.Clone(base)
	stack(stale, 1001, 1040, 3000)
	reject(view(who, stale), who, a, word(0, 1002)) // encoder failure rolls back pending switch and receipt
	check := func(plan []outboundPacket, item uint16) protocol.PixelSnapshot {
		t.Helper()
		if len(plan) != 2 || plan[0].Kind != 0 || plan[0].ID != 2157 || plan[1].ID != 681 ||
			plan[1].Kind != 1 || !bytes.Equal(plan[1].Payload, protocol.PixelEquipmentACK()) {
			t.Fatalf("wrong weapon refresh and ACK: %+v", plan)
		}
		out, err := protocol.DecodePixelSnapshot(plan[0].Payload)
		if err != nil || out.Equipment() != [4]uint16{item, 1040} || !slices.Equal(out.Stacks(), first.Stacks()) || out.Progress() != first.Progress() {
			t.Fatalf("wrong equipped local gear or inventory/progress changed: %+v %v", out.Equipment(), err)
		}
		if !bytes.Equal(plan[0].Payload[:0x58], before.Payload[:0x58]) ||
			!bytes.Equal(plan[0].Payload[0x5a:], before.Payload[0x5a:]) {
			t.Fatal("weapon switch touched other packet fields")
		}
		return out
	}
	equip := func(op string, item uint16) {
		t.Helper()
		plan, err := query(v, who, op, word(0, uint32(item)))
		if err != nil {
			t.Fatal(err)
		}
		check(plan, item)
	}
	equip(a, 1002)
	fresh := view(who, base)
	p, err := fresh.prime(ctx, f.store, who, day, now)
	if err != nil || binary.LittleEndian.Uint16(p.Payload[0x58:]) != 1002 {
		t.Fatalf("reopen lost the saved weapon: %v", err)
	}
	reject(v, who, a, word(0, 1001)) // same receipt, different intent
	equip(b, 1001)
	rev := f.store.Database().Revision()
	plan, err := query(fresh, who, a, word(0, 1002))
	if err != nil || f.store.Database().Revision() != rev {
		t.Fatalf("retry rewrote the later loadout: %v", err)
	}
	check(plan, 1001)
	got, err := f.store.LiveCharacter(who.Account, who.Role)
	if err != nil || !bytes.Equal(got.State, role.State) {
		t.Fatalf("Pixel equip changed the ordinary character: %v", err)
	}
}
