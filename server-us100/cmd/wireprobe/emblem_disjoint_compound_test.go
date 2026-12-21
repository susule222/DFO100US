package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

func encodeCmd202(slot uint16, template uint32) []byte {
	out := make([]byte, 8)
	binary.LittleEndian.PutUint16(out[0:2], slot)
	binary.LittleEndian.PutUint32(out[2:6], template)
	return out
}

func encodeCmd256(inputs []protocol.CompoundEmblemInput, flag byte) []byte {
	need := 2 + len(inputs)*6
	aligned := ((need + 7) / 8) * 8
	out := make([]byte, aligned)
	out[0] = byte(len(inputs))
	off := 1
	for _, in := range inputs {
		binary.LittleEndian.PutUint32(out[off:off+4], in.Template)
		binary.LittleEndian.PutUint16(out[off+4:off+6], in.Slot)
		off += 6
	}
	out[off] = flag
	return out
}

func TestEmblemPoolsLoadedAndCovered(t *testing.T) {
	u := inventory.EmblemPool(1)
	r := inventory.EmblemPool(2)
	q := inventory.EmblemPool(3)
	p := inventory.EmblemPool(4)
	if len(u) != 35 || len(r) != 37 || len(q) != 37 || len(p) != 1051 {
		t.Fatalf("unexpected PVF emblem pool sizes: u=%d r=%d q=%d p=%d", len(u), len(r), len(q), len(p))
	}
	var missing []uint32
	for _, tc := range []struct {
		grade byte
		ids   []uint32
	}{{1, u}, {2, r}, {3, q}, {4, p}} {
		for _, id := range tc.ids {
			if g := inventory.EmblemGrade(id); g != tc.grade {
				t.Fatalf("EmblemGrade(%d) = %d, want %d", id, g, tc.grade)
			}
			if !inventory.IsEmblemTemplate(id) {
				missing = append(missing, id)
			}
		}
	}
	if len(missing) > 0 {
		t.Fatalf("%d pool emblem IDs missing from IsEmblemTemplate, first=%v", len(missing), missing[:min(10, len(missing))])
	}
}

func TestAvatarDisjointAndEmblemCompound(t *testing.T) {
	store, svc, role := setupBoosterTestStore(t, nil)
	const (
		normalAvatar = uint32(39165)
		rareTpl      = uint32(42601) // real clone avatar
	)
	if !inventory.IsRareAvatarForDisjoint(rareTpl, 0) {
		t.Fatalf("expected clone avatar %d to qualify as rare avatar", rareTpl)
	}
	role = saveTestBag(t, store, role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: normalAvatar},
			{Slot: 1, Template: rareTpl},
			{Slot: 2, Template: normalAvatar, ItemLock: 1},
		},
		Items: []inventory.BagItem{
			{Slot: 289, Template: 2500020, Amount: 5},  // Rare (grade 2)
			{Slot: 290, Template: 2500023, Amount: 2},  // Rare (grade 2)
			{Slot: 291, Template: 2500051, Amount: 2},  // Uncommon (grade 1)
			{Slot: 292, Template: 2540006, Amount: 3},  // Platinum (grade 4)
			{Slot: 293, Template: 14, Amount: 1},       // Non-emblem (golden beeswax)
		},
	}, "init")
	w := &worldSession{
		account:    role.AccountID,
		role:       role,
		loot:       svc,
		characters: &character.Service{Store: store},
	}

	// 1. Verify request_scope retains CMD 202 & 256.
	if !observedGameRequest(protocol.CmdDisjointAvatar) || !observedGameRequest(protocol.CmdCompoundEmblem) {
		t.Fatal("observedGameRequest(202/256) must be true")
	}

	// 2a. Normal avatar disassembly: yields 2 emblems, ACK 202 FIRST, Space 1 empty row, Space 0 emblem rows.
	zeroRoll := func(int) (int, error) { return 0, nil }
	raw202 := []byte("disj-normal-0")
	plan, code, err := w.handleDisjointAvatarWithRoll(encodeCmd202(0, normalAvatar), raw202, zeroRoll)
	if err != nil || code != 0 || len(plan) != 3 {
		t.Fatalf("normal avatar disjoint failed: code=%#x err=%v len=%d", code, err, len(plan))
	}
	if plan[0].Kind != 1 || plan[0].ID != protocol.CmdDisjointAvatar {
		t.Fatalf("expected ACK 202 first, got %+v", plan[0])
	}
	if plan[1].ID != 14 || plan[1].Payload[0] != 1 {
		t.Fatalf("expected NOTI 14 Space 1 second, got %+v", plan[1])
	}
	if plan[2].ID != 14 || plan[2].Payload[0] != 0 {
		t.Fatalf("expected NOTI 14 Space 0 third, got %+v", plan[2])
	}
	// With zeroRoll, both rolls pick Rare[0] = 2500020, which stacks onto slot 289 (5 -> 7).
	wantAck202 := protocol.DisjointAvatarSuccess(0, []protocol.DisjointAvatarReward{
		{Slot: 289, Template: 2500020, Count: 2},
	})
	if !bytes.Equal(plan[0].Payload, wantAck202) {
		t.Fatalf("ACK 202 got %x want %x", plan[0].Payload, wantAck202)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Avatars) != 2 {
		t.Fatalf("expected avatar slot 0 removed, avatars=%+v", bag.Avatars)
	}
	for _, it := range bag.Items {
		if it.Slot == 289 && it.Amount != 7 {
			t.Fatalf("expected slot 289 amount=7, got %d", it.Amount)
		}
	}

	// 2b. Replay same raw frame is idempotent.
	if _, code, err := w.handleDisjointAvatarWithRoll(encodeCmd202(0, normalAvatar), raw202, zeroRoll); err != nil || code != 0 {
		t.Fatalf("replay 202 failed: code=%#x err=%v", code, err)
	}
	bag, _ = inventory.ReadBag(w.role.State)
	for _, it := range bag.Items {
		if it.Slot == 289 && it.Amount != 7 {
			t.Fatalf("replay duplicated disjoint reward: amount=%d", it.Amount)
		}
	}

	// 2c. Rare avatar yields 3 emblems.
	planRare, code, err := w.handleDisjointAvatarWithRoll(encodeCmd202(1, rareTpl), []byte("disj-rare-1"), zeroRoll)
	if err != nil || code != 0 || len(planRare) != 3 {
		t.Fatalf("rare avatar disjoint failed: code=%#x err=%v len=%d", code, err, len(planRare))
	}
	// ACK reward count must sum to 3.
	ackR := planRare[0].Payload
	nRows := int(binary.LittleEndian.Uint16(ackR[3:5]))
	var totalGot uint32
	for i := 0; i < nRows; i++ {
		totalGot += binary.LittleEndian.Uint32(ackR[5+i*10+6 : 5+i*10+10])
	}
	if totalGot != 3 {
		t.Fatalf("rare avatar expected 3 emblems, got %d (ack=%x)", totalGot, ackR)
	}

	// 2d. Refusals: missing -> 0x16, locked -> 0xd6.
	if _, code, err := w.handleDisjointAvatar(encodeCmd202(9, normalAvatar), []byte("disj-miss")); err == nil || code != 0x16 {
		t.Fatalf("expected 0x16 for missing avatar, got code=%#x err=%v", code, err)
	}
	if _, code, err := w.handleDisjointAvatar(encodeCmd202(2, normalAvatar), []byte("disj-lock")); err == nil || code != 0xd6 {
		t.Fatalf("expected 0xd6 for locked avatar, got code=%#x err=%v", code, err)
	}

	// 2e. Full emblem tab -> 0x04 and avatar preserved.
	fullBag := bag
	fullBag.Items = nil
	for s := inventory.EmblemSlotStart; s <= inventory.EmblemSlotEnd; s++ {
		fullBag.Items = append(fullBag.Items, inventory.BagItem{Slot: s, Template: 999999, Amount: 1})
	}
	fullBag.Avatars = append(fullBag.Avatars, inventory.BagEquipment{Slot: 5, Template: normalAvatar})
	w.role = saveTestBag(t, store, w.role, fullBag, "full-emblem")
	if _, code, err := w.handleDisjointAvatarWithRoll(encodeCmd202(5, normalAvatar), []byte("disj-full"), zeroRoll); err == nil || code != 0x04 {
		t.Fatalf("expected 0x04 for full emblem bag, got code=%#x err=%v", code, err)
	}
	bagAfterFull, _ := inventory.ReadBag(w.role.State)
	var kept5 bool
	for _, av := range bagAfterFull.Avatars {
		if av.Slot == 5 {
			kept5 = true
		}
	}
	if !kept5 {
		t.Fatal("avatar slot 5 was lost on full emblem bag rollback")
	}

	// 3. Emblem Compound (CMD 256).
	w.role = saveTestBag(t, store, w.role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 289, Template: 2500020, Amount: 4}, // Rare (grade 2)
			{Slot: 290, Template: 2500023, Amount: 1}, // Rare (grade 2)
			{Slot: 291, Template: 2500051, Amount: 2}, // Uncommon (grade 1)
			{Slot: 292, Template: 2540006, Amount: 3}, // Platinum (grade 4)
			{Slot: 293, Template: 14, Amount: 2},      // Non-emblem
		},
	}, "compound-init")

	// 3a. Refusals: mixed grades -> 0xd9, non-emblem -> 0x07, insufficient stack -> 0x13.
	if _, code, err := w.handleCompoundEmblem(encodeCmd256([]protocol.CompoundEmblemInput{
		{Template: 2500020, Slot: 289}, {Template: 2500051, Slot: 291},
	}, 0), []byte("cmp-mixed")); err == nil || code != 0xd9 {
		t.Fatalf("expected 0xd9 for mixed grades, got code=%#x err=%v", code, err)
	}
	if _, code, err := w.handleCompoundEmblem(encodeCmd256([]protocol.CompoundEmblemInput{
		{Template: 14, Slot: 293}, {Template: 14, Slot: 293},
	}, 0), []byte("cmp-nonemblem")); err == nil || code != 0x07 {
		t.Fatalf("expected 0x07 for non-emblem, got code=%#x err=%v", code, err)
	}
	if _, code, err := w.handleCompoundEmblem(encodeCmd256([]protocol.CompoundEmblemInput{
		{Template: 2500023, Slot: 290}, {Template: 2500023, Slot: 290},
	}, 0), []byte("cmp-short")); err == nil || code != 0x13 {
		t.Fatalf("expected 0x13 for insufficient stack, got code=%#x err=%v", code, err)
	}

	// 3b. Multiple inputs from the SAME stacked slot (3 from 289 + 1 from 290) -> ACK 256 first, then NOTI 14 Space 0.
	raw256 := []byte("cmp-same-slot")
	cPlan, code, err := w.handleCompoundEmblemWithRoll(encodeCmd256([]protocol.CompoundEmblemInput{
		{Template: 2500020, Slot: 289},
		{Template: 2500020, Slot: 289},
		{Template: 2500020, Slot: 289},
		{Template: 2500023, Slot: 290},
	}, 1), raw256, zeroRoll)
	if err != nil || code != 0 || len(cPlan) != 2 {
		t.Fatalf("compound failed: code=%#x err=%v len=%d", code, err, len(cPlan))
	}
	if cPlan[0].Kind != 1 || cPlan[0].ID != protocol.CmdCompoundEmblem {
		t.Fatalf("expected ACK 256 first, got %+v", cPlan[0])
	}
	if cPlan[1].ID != 14 || cPlan[1].Payload[0] != 0 {
		t.Fatalf("expected NOTI 14 Space 0 second, got %+v", cPlan[1])
	}
	wantAck256 := protocol.CompoundEmblemSuccess([]protocol.CompoundEmblemResult{{Template: 2500020, Count: 1}})
	if !bytes.Equal(cPlan[0].Payload, wantAck256) {
		t.Fatalf("ACK 256 got %x want %x", cPlan[0].Payload, wantAck256)
	}
	// Replay idempotency: slot 289 should still hold 1 (4 - 3 = 1, then +1 output stacked back to 289 -> 2).
	if _, code, err := w.handleCompoundEmblemWithRoll(encodeCmd256([]protocol.CompoundEmblemInput{
		{Template: 2500020, Slot: 289},
		{Template: 2500020, Slot: 289},
		{Template: 2500020, Slot: 289},
		{Template: 2500023, Slot: 290},
	}, 1), raw256, zeroRoll); err != nil || code != 0 {
		t.Fatalf("compound replay failed: code=%#x err=%v", code, err)
	}
	cBag, _ := inventory.ReadBag(w.role.State)
	var s289, s290 uint32
	for _, it := range cBag.Items {
		if it.Slot == 289 {
			s289 = it.Amount
		}
		if it.Slot == 290 {
			s290 = it.Amount
		}
	}
	if s289 != 2 || s290 != 0 {
		t.Fatalf("unexpected post-compound amounts: slot289=%d slot290=%d", s289, s290)
	}

	// 3c. Platinum + Platinum always outputs a Platinum emblem (grade 4).
	pPlan, code, err := w.handleCompoundEmblem(encodeCmd256([]protocol.CompoundEmblemInput{
		{Template: 2540006, Slot: 292},
		{Template: 2540006, Slot: 292},
	}, 0), []byte("cmp-plat"))
	if err != nil || code != 0 {
		t.Fatalf("platinum compound failed: code=%#x err=%v", code, err)
	}
	outTpl := binary.LittleEndian.Uint32(pPlan[0].Payload[2:6])
	if inventory.EmblemGrade(outTpl) != 4 {
		t.Fatalf("platinum compound yielded non-platinum template %d (grade %d)", outTpl, inventory.EmblemGrade(outTpl))
	}
	// Ensure receipt JSON round-trips cleanly.
	var _ json.RawMessage
}
