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
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func loadPixelMedicineFixture(t *testing.T) catalog.PixelMedicineRules {
	t.Helper()
	root := os.Getenv("US100_TEST_PIXEL_MEDICINE_SOURCE")
	if root == "" {
		t.Skip("original Pixel medicine event, index, and item captures required")
	}
	read := func(dir, filename, path, wantHash string) catalog.ScriptRecord {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, dir, filename+".bin"))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != wantHash {
			t.Fatalf("unverified original medicine script %s: %v", filename, err)
		}
		body, err := os.ReadFile(filepath.Join(root, dir, filename+".tokens.json"))
		out := catalog.ScriptRecord{Path: path, SHA256: wantHash}
		if err != nil || json.Unmarshal(body, &out.Cells) != nil {
			t.Fatalf("invalid medicine script cells %s: %v", filename, err)
		}
		return out
	}
	const lane = "live/event/kor/2021/1021_legendofbits/evt/"
	item := read("native-617-consume", "00-testconsume.evt", lane+"item/consume/testconsume.evt", "6b82d6d5d9fe2bad3a5e74e17b7705d64dbdf57aa6dbe411c1c90989a2ad9499")
	index := read("native-617-item", "00-item.evt", lane+"item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067")
	event := read("native-617-item", "01-legendofbitsevent.evt", lane+"legendofbitsevent.evt", "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6")
	rules, err := catalog.ParsePixelMedicineRules(event, index, item)
	if err != nil || !rules.MatchesStock() || rules.Heal[1] != 1000 || rules.RefillSeconds != 300 {
		t.Fatalf("wrong native medicine profile: %+v %v", rules, err)
	}
	return rules
}

func TestPixelNativeMedicineIntentsWithSourceTimingAndHP(t *testing.T) {
	rules := loadPixelMedicineFixture(t)
	s, _, role := setupBoosterTestStore(t, nil)
	ctx := context.Background()
	who := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796169600"}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	packet := func(a uint32, args ...uint32) []byte {
		p := binary.LittleEndian.AppendUint32(nil, 617)
		p = binary.LittleEndian.AppendUint32(p, a)
		for _, n := range args {
			p = binary.LittleEndian.AppendUint32(p, n)
		}
		return p
	}
	use := packet(11, 3000, 1)
	refill := packet(0)
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 1), 681, use, at); err == nil || ok {
		t.Fatal("unseeded minigame actor used a medicine")
	}
	if err := s.SeedPixelBattleMedicine(ctx, who, rules, 1, 200, 1500, 1, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedPixelBattleMedicine(ctx, who, rules, 1, 200, 1500, 4, at); err == nil {
		t.Fatal("second open replaced existing medicine state")
	}
	ownerBefore, err := s.LiveCharacter(who.Account, who.Role)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{packet(11, 10325600, 1), packet(11, 3000, 2), packet(11, 236, 1), packet(3), packet(4, 3000), packet(10)} {
		if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 1), 681, bad, at); err == nil || ok {
			t.Fatalf("wrong item/action became a medicine grant: %x", bad)
		}
	}
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 1), 680, use, at); err == nil || ok {
		t.Fatal("wrong command family credited a medicine")
	}
	apply := func(p []byte, op int, when time.Time) (hp uint32, stock uint16, changed bool) {
		t.Helper()
		st, applied, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", op), protocol.CmdEventQuery, p, when)
		if err != nil {
			t.Fatal(err)
		}
		return st.HP, st.Stock, applied
	}
	if hp, stock, applied := apply(use, 1, at); hp != 1200 || stock != 0 || !applied {
		t.Fatalf("wrong tier 1 heal: %d/%d/%t", hp, stock, applied)
	}
	if hp, stock, applied := apply(use, 1, at); hp != 1200 || stock != 0 || applied {
		t.Fatal("replay did not recover the committed stock/HP")
	}
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 1), 681, refill, at.Add(time.Hour)); err == nil || ok {
		t.Fatal("a single receipt accepted two different operations")
	}
	day300 := at.Add(300 * time.Second)
	rev := s.Database().Revision()
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 2), 681, refill, day300.Add(-time.Millisecond)); err == nil || ok ||
		rev != s.Database().Revision() {
		t.Fatal("failed refill persisted state or used the operation receipt")
	}
	if hp, stock, applied := apply(refill, 2, day300); hp != 1200 || stock != 1 || !applied {
		t.Fatal("refill did not commit exactly one local medicine")
	}
	committed, changed, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 2), 681, refill, day300)
	base := bytes.Repeat([]byte{0xef}, protocol.PixelSnapshotSize)
	base[0] = 1
	binary.LittleEndian.PutUint16(base[0x6c:], 1)
	binary.LittleEndian.PutUint16(base[0x6e:], rules.LocalItem)
	out, e := projectPixelMedicineCandidate(base, rules, committed, day300.Add(time.Millisecond))
	if err != nil || changed || e != nil || binary.LittleEndian.Uint32(out[0x68:]) != 300 ||
		binary.LittleEndian.Uint16(out[0x70:]) != 1 ||
		!bytes.Equal(out[:0x68], base[:0x68]) || !bytes.Equal(out[0x6c:0x70], base[0x6c:0x70]) ||
		!bytes.Equal(out[0x72:], base[0x72:]) {
		t.Fatalf("invalid native readback of the committed local refill: %v %v", err, e)
	}
	out, e = projectPixelMedicineCandidate(base, rules, committed, day300.Add(5*time.Minute-time.Millisecond))
	if e != nil || binary.LittleEndian.Uint32(out[0x68:]) != 1 {
		t.Fatal("rounded the refill countdown to zero too early")
	}
	binary.LittleEndian.PutUint16(base[0x6c:], 0)
	if _, err := projectPixelMedicineCandidate(base, rules, committed, day300); err == nil {
		t.Fatal("fabricated a medicine stack in the native snapshot")
	}
	binary.LittleEndian.PutUint16(base[0x6c:], 2)
	binary.LittleEndian.PutUint16(base[0x72:], rules.LocalItem)
	if _, err := projectPixelMedicineCandidate(base, rules, committed, day300); err == nil {
		t.Fatal("projected a native refresh with two competing medicine stacks")
	}
	if hp, stock, applied := apply(use, 3, day300); hp != 1500 || stock != 0 || !applied {
		t.Fatal("medicine did not cap HP or debit stock")
	}
	if hp, stock, applied := apply(refill, 4, at.Add(time.Hour)); hp != 1500 || stock != 1 || !applied {
		t.Fatal("refill incorrectly caught up multiple missed ticks")
	}
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 5), 681, use, at.Add(time.Hour)); err == nil || ok {
		t.Fatal("full health consumed a potion")
	}
	for i := 2; i <= 4; i++ {
		if hp, stock, applied := apply(refill, 4+i, at.Add(time.Hour+time.Duration(i-1)*5*time.Minute)); hp != 1500 || stock != uint16(i) || !applied {
			t.Fatal("wrong capacity for source profile")
		}
	}
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, who, rules, fmt.Sprintf("%032x", 5), 681, refill, at.Add(2*time.Hour)); err == nil || ok {
		t.Fatal("refill exceeded tier limit")
	}
	whoWrong := who
	whoWrong.Account++
	if _, ok, err := applyPixelMedicineCandidate(ctx, s, whoWrong, rules, fmt.Sprintf("%032x", 5), 681, refill, at.Add(2*time.Hour)); err == nil || ok {
		t.Fatal("foreign account could mutate Pixel vitals")
	}
	actual, err := s.LiveCharacter(who.Account, who.Role)
	if err != nil || !bytes.Equal(actual.State, ownerBefore.State) {
		t.Fatal("minigame medicine changed the ordinary character")
	}
}
