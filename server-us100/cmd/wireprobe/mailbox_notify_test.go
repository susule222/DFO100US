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

func TestMailboxNewMailNotifyLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "mailbox_notify.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "mailbox-notify")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"gold":50000}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role1, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: account, Name: "MailHero1", ConfigVersion: checksum, State: initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role1.WireID = uint16(role1.ID)

	role2, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: account, Name: "MailHero2", ConfigVersion: checksum, State: initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role2.WireID = uint16(role2.ID)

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
		account: account, role: role1, eventsPath: evPath,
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
		townAuctionEnabled:     true,
	}

	now := seasonStart.Add(30 * time.Minute)

	// 1. Empty mailbox on entry -> NOTI 99 with [0x00, 0x00].
	entry := w.mailEntryNotifyPackets(ctx, now)
	if len(entry) != 1 || entry[0].Kind != 0 || entry[0].ID != protocol.NotiNewMail || !bytes.Equal(entry[0].Payload, []byte{0x00, 0x00}) {
		t.Fatalf("empty entry notify = %+v, want single NOTI 99 [00 00]", entry)
	}

	// 2. Repeated poll with no new mail -> nil.
	if pkts := w.syncNewMailNotifyPackets(ctx, now); len(pkts) != 0 {
		t.Fatalf("expected no notify on unchanged empty mailbox, got %+v", pkts)
	}

	// 3. Deliver summer attendance mail + dmarket gold mail -> entry reports 2.
	if _, _, _, _, err := w.updateSummerAttendance(ctx, pol, seasonStart, "settled-run", nil); err != nil {
		t.Fatal(err)
	}
	for minute := 1; minute <= 29; minute++ {
		w.syncSummerAttendance(pol, seasonStart.Add(time.Duration(minute)*time.Minute), false)
	}
	claimPkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDSummerAttendance), 1), now)
	if err != nil || len(claimPkts) == 0 || claimPkts[0].Payload[0] != 1 {
		t.Fatalf("queue summer reward mail: pkts=%+v err=%v", claimPkts, err)
	}
	if err := store.DeliverDMarketGoldMail(ctx, account, role1.ID, 12345); err != nil {
		t.Fatal(err)
	}

	entry2 := w.mailEntryNotifyPackets(ctx, now)
	if len(entry2) != 1 || entry2[0].ID != protocol.NotiNewMail || !bytes.Equal(entry2[0].Payload, []byte{0x02, 0x00}) {
		t.Fatalf("entry with 2 mails = %+v, want NOTI 99 [02 00]", entry2)
	}

	// 4. Repeated poll does not spam for existing mail.
	if pkts := w.syncNewMailNotifyPackets(ctx, now); len(pkts) != 0 {
		t.Fatalf("expected no repeat notify for existing mails, got %+v", pkts)
	}

	// 5. Async new mail arrives -> sync notifies immediately with updated total 3.
	if err := store.DeliverDMarketGoldMail(ctx, account, role1.ID, 67890); err != nil {
		t.Fatal(err)
	}
	var pushed []outboundPacket
	if err := w.pushNewMailIfAny(now, func(kind byte, id uint16, payload []byte) error {
		pushed = append(pushed, outboundPacket{Kind: kind, ID: id, Payload: payload})
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if len(pushed) != 1 || pushed[0].Kind != 0 || pushed[0].ID != protocol.NotiNewMail || !bytes.Equal(pushed[0].Payload, []byte{0x03, 0x00}) {
		t.Fatalf("async new mail notify = %+v, want NOTI 99 [03 00]", pushed)
	}

	// 6. Open & collect all mails -> no notify on poll; then next new mail notifies with 1.
	summerRows, err := store.ListSummerAttendanceMail(ctx, w.summerMailScope(seasonStart, end), now)
	if err != nil || len(summerRows) != 1 {
		t.Fatalf("summer rows = %+v err=%v", summerRows, err)
	}
	auctionRows, err := store.TownAuctionDeliveries(ctx, account, role1.ID)
	if err != nil || len(auctionRows) != 2 {
		t.Fatalf("auction rows = %+v err=%v", auctionRows, err)
	}
	if _, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now); err != nil {
		t.Fatal(err)
	}
	collectReq := make([]byte, 4+3*8)
	binary.LittleEndian.PutUint32(collectReq[0:4], 3)
	binary.LittleEndian.PutUint64(collectReq[4:12], summerRows[0].ID)
	binary.LittleEndian.PutUint64(collectReq[12:20], auctionRows[0].ID)
	binary.LittleEndian.PutUint64(collectReq[20:28], auctionRows[1].ID)
	for len(collectReq)%8 != 0 {
		collectReq = append(collectReq, 0)
	}
	if _, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxReceive, collectReq, now); err != nil {
		t.Fatalf("collect all mails: %v", err)
	}
	if pkts := w.syncNewMailNotifyPackets(ctx, now); len(pkts) != 0 {
		t.Fatalf("expected no notify after collecting all mails, got %+v", pkts)
	}
	if err := store.DeliverDMarketGoldMail(ctx, account, role1.ID, 5555); err != nil {
		t.Fatal(err)
	}
	afterNew := w.syncNewMailNotifyPackets(ctx, now)
	if len(afterNew) != 1 || afterNew[0].ID != protocol.NotiNewMail || !bytes.Equal(afterNew[0].Payload, []byte{0x01, 0x00}) {
		t.Fatalf("new mail after clear = %+v, want NOTI 99 [01 00]", afterNew)
	}

	// 7. Switching character resets tracker via clearSelectedWorld.
	clearSelectedWorld(w)
	if w.mailTrackerInit || w.lastKnownMailIDs != nil {
		t.Fatalf("clearSelectedWorld did not reset mail tracker state")
	}
	if err := store.DeliverDMarketGoldMail(ctx, account, role2.ID, 8888); err != nil {
		t.Fatal(err)
	}
	w.role = role2
	role2Entry := w.mailEntryNotifyPackets(ctx, now)
	if len(role2Entry) != 1 || role2Entry[0].ID != protocol.NotiNewMail || !bytes.Equal(role2Entry[0].Payload, []byte{0x01, 0x00}) {
		t.Fatalf("role2 entry notify = %+v, want NOTI 99 [01 00]", role2Entry)
	}
}
