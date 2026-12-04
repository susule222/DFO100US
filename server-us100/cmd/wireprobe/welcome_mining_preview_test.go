package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestPairedWelcomeMiningKeepsAccountAndInventoryAtomic(t *testing.T) {
	root, bundle := os.Getenv("US100_TEST_WELCOME_MINING_BAG_PREVIEW"), os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if root == "" {
		root = os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW")
	}
	if root == "" || bundle == "" {
		t.Skip("needs the paired 512 client and source bundle")
	}
	rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rt.mining == nil || rt.miningMail != nil {
		t.Skip("profile has no paired direct-bag mode")
	}
	fixture := newPassFlowFixture(t, 516)
	data, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	slots := fixture.bag.Rules.Slots["[material]"]
	var full []inventory.BagItem
	for n := uint32(slots[0]); n <= uint32(slots[1]); n++ {
		full = append(full, inventory.BagItem{Slot: uint16(n), Template: catalog.SpacetimeTicketBound, Amount: 1})
	}
	s := fixture.store
	lc := &loot.Service{Store: s, Catalog: data, BagRules: fixture.bag.Rules}
	role := fixture.role(t, "MinerOwner", 1, 4, full...)
	peer := fixture.role(t, "MinePeer", 1, 4)
	ctx := context.Background()
	v, err := loadSpacetimeRuntime(bundle, role.ConfigVersion, 3)
	if err != nil {
		t.Fatal(err)
	}
	base := worldSession{account: role.AccountID, loot: lc, spacetime: v, wisdom: rt, legacyBatchPreview: true,
		characters: &character.Service{Store: s}, eventsPath: filepath.Join(t.TempDir(), "events.json")}
	policy := events.Neutral()
	policy.Extra.SeriaWelcomeEnabled = true
	b, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(base.eventsPath, b, 0600); err != nil {
		t.Fatal(err)
	}
	owner, other := base, base
	owner.role, other.role = role, peer
	stale := persistedEventUIState{StateVersion: eventUIStateVersion, Ev512Initialized: true,
		Ev512Pickaxes: 2, Ev512Stages: [4]uint32{1}, Ev388DungeonClear: 5}
	if err = owner.saveEventUIState(stale); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 4, 3, 0, 0, 0, time.UTC)
	cmd := makeEventCMD(512, 0, 1)
	before := s.Database().Revision()
	if p, err := owner.handleEventCommand(ctx, protocol.CmdEventAction, cmd, now); err == nil || len(p) != 0 ||
		s.Database().Revision() != before {
		t.Fatal("full material bag partially committed the account mining action")
	}
	if p, err := other.handleEventCommand(ctx, protocol.CmdEventAction, cmd, now); err != nil || len(p) != 3 ||
		p[0].ID != 14 || p[1].ID != protocol.NotiEv512DungeonMining || p[2].ID != protocol.NotiEv388MiningPing {
		t.Fatalf("paired mining did not emit its native updates: %+v %v", p, err)
	}
	after := s.Database().Revision()
	if err := owner.saveEventUIState(stale); err == nil || s.Database().Revision() != after {
		t.Fatal("an out-of-date account refresh overwrote a committed mining step")
	}
	if p, err := owner.handleEventCommand(ctx, protocol.CmdEventAction, cmd, now); err != nil || len(p) != 2 ||
		!bytes.Equal(p[0].Payload, protocol.EventActionRefused(2, 512)) || s.Database().Revision() != after {
		t.Fatal("the same account's other role could repeat the completed node")
	}
	var stored persistedEventUIState
	if _, err := s.Database().Get(eventUIStateTable, eventUIStateKey(owner.account), &stored); err != nil ||
		stored.Ev512Stages != [4]uint32{3} || stored.Ev512Pickaxes != 1 ||
		stored.Ev388DungeonClear != 5 || stored.Ev512MiningSerial != 1 {
		t.Fatalf("wrong account state after mining transaction: %+v %v", stored, err)
	}
	saved, err := s.LiveCharacter(owner.account, role.ID)
	if err != nil || !bytes.Equal(saved.State, role.State) {
		t.Fatalf("unexpected write to the untouched character: %v", err)
	}
	bag, err := inventory.ReadBag(other.role.State)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := other.spacetimeTicket(bag)
	if err != nil || ticket.Template != catalog.SpacetimeTicketAccount || ticket.Amount != 10 || ticket.Slot != slots[0] {
		t.Fatalf("committed wrong 513 source ticket: %+v %v", ticket, err)
	}
}

func TestPairedWelcomeMiningMailKeepsAttachmentWithFullBag(t *testing.T) {
	root, bundle := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW"), os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if root == "" || bundle == "" {
		t.Skip("needs the paired 512 mail and source bundle")
	}
	rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rt.miningMail == nil {
		t.Skip("profile has no paired 512 mail")
	}
	f := newPassFlowFixture(t, 516)
	src, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	rangeMat := f.bag.Rules.Slots["[material]"]
	var full []inventory.BagItem
	for n := uint32(rangeMat[0]); n <= uint32(rangeMat[1]); n++ {
		full = append(full, inventory.BagItem{Slot: uint16(n), Template: catalog.SpacetimeTicketBound, Amount: 1})
	}
	role := f.role(t, "MineFullBag", 1, 4, full...)
	spacetime, err := loadSpacetimeRuntime(bundle, f.flow.Source, 3)
	if err != nil {
		t.Fatal(err)
	}
	w := worldSession{account: f.account, role: role, wisdom: rt, spacetime: spacetime, legacyBatchPreview: true,
		characters: &character.Service{Store: f.store}, loot: &loot.Service{Store: f.store, Catalog: src, BagRules: f.bag.Rules},
		eventsPath: filepath.Join(t.TempDir(), "events.json")}
	eventPolicy := events.Neutral()
	setActive := func(on bool) {
		t.Helper()
		eventPolicy.Extra.SeriaWelcomeEnabled = on
		p, err := json.Marshal(eventPolicy)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(w.eventsPath, p, 0600); err != nil {
			t.Fatal(err)
		}
	}
	setActive(true)
	if err := w.saveEventUIState(persistedEventUIState{StateVersion: eventUIStateVersion, Ev512Initialized: true,
		Ev512Pickaxes: 2, Ev512Stages: [4]uint32{1}}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 4, 3, 0, 0, 0, time.UTC)
	ctx := context.Background()
	p, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(512, 0, 1), now)
	if err != nil || len(p) != 2 || p[0].ID != protocol.NotiEv512DungeonMining || !bytes.Equal(w.role.State, role.State) {
		t.Fatalf("full bag prevented enqueue or changed inventory prematurely: %+v %v", p, err)
	}
	setActive(false)
	scope := storage.LegacyPreviewMailbox{Account: w.account, Role: w.role.ID, Source: f.flow.Source, Mining: w.welcomeMiningMailScope()}
	list := func() []storage.LegacyPreviewMail {
		t.Helper()
		m, err := f.store.ListLegacyPreviewMailbox(ctx, scope, now)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	pending := list()
	if len(pending) != 1 || pending[0].Amount != 10 {
		t.Fatalf("expected queued ticket after closing mining earn policy: %+v", pending)
	}
	cmd := binary.LittleEndian.AppendUint32(nil, 1)
	cmd = binary.LittleEndian.AppendUint64(cmd, pending[0].ID)
	cmd = binary.LittleEndian.AppendUint16(cmd, 0)
	rev := f.store.Database().Revision()
	if p, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, cmd, now); err == nil ||
		len(p) != 0 || f.store.Database().Revision() != rev || len(list()) != 1 {
		t.Fatal("full bag consumed an owned attachment or wrote an inventory update")
	}
	const model = "test-free-one-material-slot"
	_, applied, err := f.store.CommitCharacterEvent(ctx, f.account, role.ID, f.flow.Source, model, model,
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			b, err := inventory.ReadBag(c.State)
			if err != nil {
				return nil, nil, err
			}
			b.Items = b.Items[1:]
			state, err := inventory.SaveBag(c.State, b)
			return state, json.RawMessage(`{}`), err
		})
	if err != nil || !applied {
		t.Fatal("test could not free a material slot", err)
	}
	if p, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, cmd, now); err != nil || len(p) != 2 ||
		p[0].ID != 14 || p[1].ID != protocol.CmdMailboxAttachments || len(list()) != 0 {
		t.Fatalf("retry did not deliver the original 512 attachment: %+v %v", p, err)
	}
	rev = f.store.Database().Revision()
	if _, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, cmd, now); err != nil ||
		f.store.Database().Revision() != rev {
		t.Fatal("replay wrote a second bag credit")
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var count uint32
	for _, it := range bag.Items {
		if it.Template == catalog.SpacetimeTicketAccount {
			count += it.Amount
		}
	}
	if count != 10 {
		t.Fatalf("collection did not retain the single original material grant: %d", count)
	}
}
