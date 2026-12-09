package main

import (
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

func TestMailboxReceiveCMD95ViaUnifiedMailbox(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "mailbox95.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "mailbox-cmd95")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: account, Name: "MailReceiver", ConfigVersion: checksum, State: initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = uint16(role.ID)

	seasonClock := time.FixedZone("candidate season", 8*60*60)
	seasonStart := time.Date(2026, 12, 3, 6, 0, 0, 0, seasonClock)
	end := seasonStart.AddDate(0, 0, 56)
	pol := events.Neutral()
	pol.SummerAttendance = events.SummerAttendancePolicy{
		Enabled: true, StartsAt: seasonStart.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339),
	}
	evPath := filepath.Join(dir, "events.json")
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(evPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	lootCat := catalog.LootCatalog{}
	lootCat.Source.Checksum = checksum
	w := &worldSession{
		account: account, role: role, eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot: &loot.Service{
			Store: store, Catalog: lootCat,
			BagRules: inventory.BagRules{
				Source: checksum, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[etc]": "[throw]"},
			},
		},
		summerMailboxCandidate: true,
	}

	// Queue a summer attendance mail item via clear + online ticks + claim.
	if _, _, _, _, err := w.updateSummerAttendance(ctx, pol, seasonStart, "settled-run", nil); err != nil {
		t.Fatal(err)
	}
	for minute := 1; minute <= 29; minute++ {
		w.syncSummerAttendance(pol, seasonStart.Add(time.Duration(minute)*time.Minute), false)
	}
	now := seasonStart.Add(30 * time.Minute)
	claimPkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDSummerAttendance), 1), now)
	if err != nil || len(claimPkts) == 0 || claimPkts[0].Payload[0] != 1 {
		t.Fatalf("queue summer reward mail: pkts=%+v err=%v", claimPkts, err)
	}
	rows, err := store.ListSummerAttendanceMail(ctx, w.summerMailScope(seasonStart, end), now)
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected 1 queued mail, got %+v err=%v", rows, err)
	}

	openPkts, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
	if err != nil || len(openPkts) != 2 || openPkts[0].ID != protocol.NotiMailboxList || openPkts[0].Payload[0] != 1 {
		t.Fatalf("expected 1 mail on CMD 96 open, got %+v err=%v", openPkts, err)
	}

	// Send Blowfish-padded CMD 95 (16 bytes).
	req := make([]byte, 16)
	binary.LittleEndian.PutUint32(req[0:4], 1)
	binary.LittleEndian.PutUint64(req[4:12], rows[0].ID)

	pkts, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxReceive, req, now)
	if err != nil || len(pkts) != 2 || pkts[0].ID != 14 || pkts[1].ID != protocol.CmdMailboxReceive {
		t.Fatalf("expected NOTI 14 + ACK 95, got %+v err=%v", pkts, err)
	}
	ack := pkts[1].Payload
	if len(ack) != 1+4+20 || ack[0] != 1 || binary.LittleEndian.Uint32(ack[1:5]) != 1 {
		t.Fatalf("unexpected ACK 95 payload: len=%d bytes=%x", len(ack), ack)
	}
	if gotID := binary.LittleEndian.Uint64(ack[5:13]); gotID != rows[0].ID {
		t.Fatalf("ACK 95 letterID = %d, want %d", gotID, rows[0].ID)
	}

	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) == 0 || bag.Items[0].Template != events.SummerDailyBox {
		t.Fatalf("expected SummerDailyBox in bag, got %+v err=%v", bag.Items, err)
	}

	// Replay CMD 95 is idempotent and does not duplicate items.
	rev := store.Database().Revision()
	replayPkts, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxReceive, req, now)
	if err != nil || len(replayPkts) != 2 || store.Database().Revision() != rev {
		t.Fatalf("CMD 95 replay mutated state or failed: %+v err=%v", replayPkts, err)
	}

	// Re-open CMD 96 shows 0 remaining mails.
	afterOpen, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
	if err != nil || len(afterOpen) != 2 || afterOpen[0].Payload[0] != 0 {
		t.Fatalf("expected 0 remaining mails after CMD 95, got %+v err=%v", afterOpen, err)
	}

	for _, id := range []uint16{95, 96, 134} {
		if !observedGameRequest(id) {
			t.Fatalf("expected observedGameRequest(%d) == true", id)
		}
	}
}
