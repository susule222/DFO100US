package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func newLiveMailboxTestFixture(t *testing.T) (*storage.Store, *worldSession, *worldSession) {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "live_mailbox.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acc, err := store.DevelopmentAccount(ctx, "live-mailbox-test")
	if err != nil {
		t.Fatal(err)
	}
	mkRole := func(name string, gold uint32, items []inventory.BagItem, wireID uint16) storage.Character {
		st, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{
			Version: "ordinary-bag-v1",
			Gold:    gold,
			Items:   items,
		})
		if err != nil {
			t.Fatal(err)
		}
		role, err := store.CreateCharacter(ctx, storage.Character{
			AccountID:     acc,
			Name:          name,
			ConfigVersion: townAuctionCatalog,
			State:         st,
		}, 20)
		if err != nil {
			t.Fatal(err)
		}
		role.WireID = wireID
		return role
	}

	aliceRole := mkRole("AliceMail", 50000, []inventory.BagItem{{Slot: 121, Template: 3037, Amount: 10}}, 11)
	bobRole := mkRole("BobMail", 2000, nil, 12)
	alice := &worldSession{account: acc, role: aliceRole, characters: &character.Service{Store: store}}
	bob := &worldSession{account: acc, role: bobRole, characters: &character.Service{Store: store}}
	return store, alice, bob
}

func TestLiveMailboxAuctionProceedsAndStateChanges(t *testing.T) {
	ctx := context.Background()
	store, _, bob := newLiveMailboxTestFixture(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Queue a DMarket gold proceeds mail even with townAuctionEnabled == false and legacyMailboxEnabled == false.
	if err := store.DeliverDMarketGoldMail(ctx, bob.account, bob.role.ID, 123456); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.TownAuctionDeliveries(ctx, bob.account, bob.role.ID)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("expected 1 auction delivery, got %+v err=%v", deliveries, err)
	}
	aid := deliveries[0].ID

	// 1. Open mailbox via CMD 96 -> NOTI 97 (1 item) + ACK 96 (overflow=0).
	openPkts, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
	if err != nil || len(openPkts) != 2 || openPkts[0].ID != protocol.NotiMailboxList || openPkts[0].Payload[0] != 1 {
		t.Fatalf("CMD 96 open failed: %+v err=%v", openPkts, err)
	}
	if !bytes.Equal(openPkts[1].Payload, []byte{1, 0, 0}) {
		t.Fatalf("unexpected ACK 96: %x", openPkts[1].Payload)
	}

	// 2. Mark read via CMD 134 mode=2 -> ACK 134 state=2; must NOT collect gold or delete mail!
	stateReq := func(id uint64, mode uint16) []byte {
		b := make([]byte, 16)
		binary.LittleEndian.PutUint32(b[0:4], 1)
		binary.LittleEndian.PutUint64(b[4:12], id)
		binary.LittleEndian.PutUint16(b[12:14], mode)
		return b
	}
	readPkts, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxStateChange, stateReq(aid, protocol.MailStateRead), now)
	if err != nil || len(readPkts) != 1 || readPkts[0].ID != protocol.CmdMailboxStateChange {
		t.Fatalf("CMD 134 mark read failed: %+v err=%v", readPkts, err)
	}
	if gotState := binary.LittleEndian.Uint16(readPkts[0].Payload[13:15]); gotState != protocol.MailStateRead {
		t.Fatalf("ACK 134 state = %d, want 2", gotState)
	}
	afterRead, _ := store.TownAuctionDeliveries(ctx, bob.account, bob.role.ID)
	if len(afterRead) != 1 {
		t.Fatalf("mark read must NOT collect or delete auction delivery!")
	}

	// 3. Delete before collecting must be refused.
	if _, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxStateChange, stateReq(aid, protocol.MailStateDelete), now); err == nil {
		t.Fatalf("expected delete of uncollected auction delivery to fail")
	}

	// 4. Receive via CMD 95 -> NOTI 14 + ACK 95 + NOTI 99(0) clear.
	recvReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(recvReq[0:4], 1)
	binary.LittleEndian.PutUint64(recvReq[4:12], aid)
	recvPkts, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxReceive, recvReq, now)
	if err != nil || len(recvPkts) != 3 {
		t.Fatalf("CMD 95 receive failed: pkts=%+v err=%v", recvPkts, err)
	}
	if recvPkts[0].ID != 14 || recvPkts[1].ID != protocol.CmdMailboxReceive || recvPkts[2].ID != protocol.NotiNewMail {
		t.Fatalf("unexpected CMD 95 packet IDs: %+v", recvPkts)
	}
	if !bytes.Equal(recvPkts[2].Payload, []byte{0, 0}) {
		t.Fatalf("expected NOTI 99(0) clear, got %x", recvPkts[2].Payload)
	}
	bag, _ := inventory.ReadBag(bob.role.State)
	if bag.Gold != 2000+123456 {
		t.Fatalf("bob gold = %d, want 125456", bag.Gold)
	}

	// 5. Client's automatic post-CMD 95 cleanup (CMD 134 mode=0) succeeds idempotently.
	delPkts, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxStateChange, stateReq(aid, protocol.MailStateDelete), now)
	if err != nil || delPkts[0].ID != protocol.CmdMailboxStateChange || binary.LittleEndian.Uint16(delPkts[0].Payload[13:15]) != protocol.MailStateDelete {
		t.Fatalf("post-CMD 95 auto-delete failed: %+v err=%v", delPkts, err)
	}
}

func TestLiveMailboxSendReturnAndCollect(t *testing.T) {
	ctx := context.Background()
	store, alice, bob := newLiveMailboxTestFixture(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Build CMD 94: Alice -> Bob, 3000 gold + 4x item 3037 from slot 121.
	addStr := func(b []byte, s string) []byte {
		var l [4]byte
		binary.LittleEndian.PutUint32(l[:], uint32(len(s)))
		return append(append(b, l[:]...), s...)
	}
	var p []byte
	p = addStr(p, "BobMail")
	p = binary.LittleEndian.AppendUint32(p, 3000)
	p = append(p, 0)                              // space 0
	p = binary.LittleEndian.AppendUint16(p, 121)  // slot
	p = binary.LittleEndian.AppendUint32(p, 3037) // itemID
	p = binary.LittleEndian.AppendUint32(p, 4)    // count
	p = addStr(p, "你好，这是测试邮件")
	p = binary.LittleEndian.AppendUint32(p, 0)
	p = append(p, 1)

	sendPkts, err := alice.handleLiveMailbox(ctx, protocol.CmdMailSendSingle, p, now)
	if err != nil || len(sendPkts) != 2 || sendPkts[1].ID != protocol.CmdMailSendSingle || sendPkts[1].Payload[0] != 1 {
		t.Fatalf("CMD 94 send failed: %+v err=%v", sendPkts, err)
	}
	aliceBag, _ := inventory.ReadBag(alice.role.State)
	if aliceBag.Gold != 50000-1000-3000 {
		t.Fatalf("alice gold = %d, want 46000", aliceBag.Gold)
	}
	if len(aliceBag.Items) != 1 || aliceBag.Items[0].Amount != 6 {
		t.Fatalf("alice remaining items = %+v, want 6x3037", aliceBag.Items)
	}

	// Verify Bob sees 1 unread mail with both gold and item.
	bobMails, err := store.ListPlayerMails(ctx, bob.account, bob.role.ID, now)
	if err != nil || len(bobMails) != 1 || bobMails[0].Gold != 3000 || bobMails[0].Item == nil || bobMails[0].Item.Count != 4 {
		t.Fatalf("bob mails mismatch: %+v err=%v", bobMails, err)
	}
	mid := bobMails[0].ID

	// Self-send refusal code 14.
	var selfReq []byte
	selfReq = addStr(selfReq, "AliceMail")
	selfReq = binary.LittleEndian.AppendUint32(selfReq, 0)
	selfReq = append(selfReq, 0)
	selfReq = binary.LittleEndian.AppendUint16(selfReq, 0)
	selfReq = binary.LittleEndian.AppendUint32(selfReq, 0)
	selfReq = binary.LittleEndian.AppendUint32(selfReq, 0)
	selfReq = addStr(selfReq, "self")
	selfReq = binary.LittleEndian.AppendUint32(selfReq, 0)
	selfReq = append(selfReq, 1)
	if _, err := alice.handleLiveMailbox(ctx, protocol.CmdMailSendSingle, selfReq, now); mailErrCode(err) != protocol.MailErrSelfSend {
		t.Fatalf("expected MailErrSelfSend (14), got %d (%v)", mailErrCode(err), err)
	}

	// Bob returns the mail to Alice (CMD 134 mode=3).
	retReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(retReq[0:4], 1)
	binary.LittleEndian.PutUint64(retReq[4:12], mid)
	binary.LittleEndian.PutUint16(retReq[12:14], protocol.MailStateReturn)
	if _, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxStateChange, retReq, now); err != nil {
		t.Fatalf("CMD 134 return failed: %v", err)
	}

	// Alice receives the returned mail and gets back gold + 4x3037.
	aliceMails, _ := store.ListPlayerMails(ctx, alice.account, alice.role.ID, now)
	if len(aliceMails) != 1 {
		t.Fatalf("expected 1 returned mail for Alice, got %+v", aliceMails)
	}
	recvReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(recvReq[0:4], 1)
	binary.LittleEndian.PutUint64(recvReq[4:12], aliceMails[0].ID)
	if _, err := alice.handleLiveMailbox(ctx, protocol.CmdMailboxReceive, recvReq, now); err != nil {
		t.Fatalf("Alice CMD 95 receive returned mail failed: %v", err)
	}
	aliceBagAfter, _ := inventory.ReadBag(alice.role.State)
	if aliceBagAfter.Gold != 49000 {
		t.Fatalf("alice gold after return = %d, want 49000", aliceBagAfter.Gold)
	}
	var total3037 uint32
	for _, it := range aliceBagAfter.Items {
		if it.Template == 3037 {
			total3037 += it.Amount
		}
	}
	if total3037 != 10 {
		t.Fatalf("alice 3037 count after return = %d, want 10", total3037)
	}

	for _, id := range []uint16{94, 95, 96, 134, 315} {
		if !observedGameRequest(id) {
			t.Fatalf("expected observedGameRequest(%d) == true", id)
		}
	}
}

func TestLiveMailboxUpgradeBlacklistAndSpecializedSpaces(t *testing.T) {
	ctx := context.Background()
	store, alice, bob := newLiveMailboxTestFixture(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Give Alice an upgraded stackable (e.g. Monster Card / Bead with Upgrade=2) in slot 122.
	aliceBag, err := inventory.ReadBag(alice.role.State)
	if err != nil {
		t.Fatal(err)
	}
	aliceBag.Items = append(aliceBag.Items, inventory.BagItem{Slot: 122, Template: 3037, Amount: 1, Upgrade: 2})
	st, err := inventory.SaveBag(alice.role.State, aliceBag)
	if err != nil {
		t.Fatal(err)
	}
	alice.role, _, err = store.CommitCharacterEvent(ctx, alice.account, alice.role.ID, alice.role.ConfigVersion,
		"test_seed_upgrade", "test-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
			return st, json.RawMessage(`{}`), nil
		})
	if err != nil {
		t.Fatal(err)
	}

	buildSend94 := func(recipient string, slot uint16, tmpl, count uint32) []byte {
		addStr := func(b []byte, s string) []byte {
			var l [4]byte
			binary.LittleEndian.PutUint32(l[:], uint32(len(s)))
			return append(append(b, l[:]...), s...)
		}
		var p []byte
		p = addStr(p, recipient)
		p = binary.LittleEndian.AppendUint32(p, 0)
		p = append(p, 0)
		p = binary.LittleEndian.AppendUint16(p, slot)
		p = binary.LittleEndian.AppendUint32(p, tmpl)
		p = binary.LittleEndian.AppendUint32(p, count)
		p = addStr(p, "card")
		p = binary.LittleEndian.AppendUint32(p, 0)
		p = append(p, 1)
		return p
	}

	// 1. Upgraded stackable round-trip: Alice sends Upgrade=2 card -> Bob sees Upgrade=2 in NOTI 97 and collects Upgrade=2.
	if _, err := alice.handleLiveMailbox(ctx, protocol.CmdMailSendSingle, buildSend94("BobMail", 122, 3037, 1), now); err != nil {
		t.Fatalf("send upgraded stackable failed: %v", err)
	}
	openPkts, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
	if err != nil || len(openPkts) != 2 || openPkts[0].ID != protocol.NotiMailboxList {
		t.Fatalf("bob CMD 96 failed: %+v err=%v", openPkts, err)
	}
	// Attachment row layout: [count, flag] + id(8) + len(4)+label + gold(4)+tmpl(4)+u8(1)+amt(4)+rsv(11) + itemRecord(0xb1)
	rawList := openPkts[0].Payload
	labelLen := int(binary.LittleEndian.Uint32(rawList[10:14]))
	itemRecOff := 14 + labelLen + 24
	if len(rawList) < itemRecOff+protocol.CurrentItemRecordSize {
		t.Fatalf("truncated NOTI 97 attachment record: len=%d off=%d", len(rawList), itemRecOff)
	}
	if gotUpg := rawList[itemRecOff+protocol.EnchantUpgradeRowOffset]; gotUpg != 2 {
		t.Fatalf("NOTI 97 item record upgrade byte = %d, want 2", gotUpg)
	}

	bobMails, err := store.ListPlayerMails(ctx, bob.account, bob.role.ID, now)
	if err != nil || len(bobMails) != 1 || bobMails[0].Item == nil || bobMails[0].Item.Upgrade != 2 {
		t.Fatalf("persisted mail item upgrade mismatch: %+v err=%v", bobMails, err)
	}
	recvReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(recvReq[0:4], 1)
	binary.LittleEndian.PutUint64(recvReq[4:12], bobMails[0].ID)
	if _, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxReceive, recvReq, now); err != nil {
		t.Fatalf("bob CMD 95 receive upgraded card failed: %v", err)
	}
	bobBag, _ := inventory.ReadBag(bob.role.State)
	if len(bobBag.Items) != 1 || bobBag.Items[0].Template != 3037 || bobBag.Items[0].Upgrade != 2 {
		t.Fatalf("bob collected bag = %+v, want 3037 upgrade=2", bobBag.Items)
	}

	// 2. Blacklist protection: Bob blacklists Alice -> Alice's CMD 94 must fail without deducting gold/items.
	if _, err := store.AddBlacklist(ctx, bob.role.ID, storage.BlacklistEntry{CharName: "AliceMail"}); err != nil {
		t.Fatal(err)
	}
	aliceGoldBefore, _ := inventory.ReadBag(alice.role.State)
	if _, err := alice.handleLiveMailbox(ctx, protocol.CmdMailSendSingle, buildSend94("BobMail", 121, 3037, 1), now); err == nil {
		t.Fatalf("expected mail send to blacklisting recipient to fail")
	} else if mailErrCode(err) != protocol.MailErrGeneric {
		t.Fatalf("expected MailErrGeneric (%d), got %d (%v)", protocol.MailErrGeneric, mailErrCode(err), err)
	}
	aliceGoldAfter, _ := inventory.ReadBag(alice.role.State)
	if aliceGoldAfter.Gold != aliceGoldBefore.Gold {
		t.Fatalf("sender gold changed on blacklisted refusal: before=%d after=%d", aliceGoldBefore.Gold, aliceGoldAfter.Gold)
	}

	// 3. Non-Space-0 mail attachment (Rune -> Space 0x2b, Avatar -> Space 1) must emit specialized Space NOTI 14.
	runeMail, err := store.DeliverSystemMail(ctx, bob.account, bob.role.ID, "System", "Rune Reward", "Attached", 0,
		&storage.PlayerMailItem{Template: 10321814, Count: 1, ItemKind: "material"}, now)
	if err != nil {
		t.Fatal(err)
	}
	avatarMail, err := store.DeliverSystemMail(ctx, bob.account, bob.role.ID, "System", "Avatar Reward", "Attached", 0,
		&storage.PlayerMailItem{Template: 29201, Count: 1, ItemKind: "material"}, now)
	if err != nil {
		t.Fatal(err)
	}
	multiRecv := make([]byte, 24)
	binary.LittleEndian.PutUint32(multiRecv[0:4], 2)
	binary.LittleEndian.PutUint64(multiRecv[4:12], runeMail.ID)
	binary.LittleEndian.PutUint64(multiRecv[12:20], avatarMail.ID)
	pkts, err := bob.handleLiveMailbox(ctx, protocol.CmdMailboxReceive, multiRecv, now)
	if err != nil {
		t.Fatalf("CMD 95 specialized spaces failed: %v", err)
	}
	var sawSpace0, sawAvatarSpace, sawTalismanSpace bool
	for _, pkt := range pkts {
		if pkt.ID == 14 && len(pkt.Payload) > 0 {
			switch pkt.Payload[0] {
			case 0:
				sawSpace0 = true
			case 1:
				sawAvatarSpace = true
			case 0x2b:
				sawTalismanSpace = true
			}
		}
	}
	if !sawSpace0 || !sawAvatarSpace || !sawTalismanSpace {
		t.Fatalf("expected Space 0, 1, 0x2b NOTI 14 packets; got space0=%v avatar=%v talisman=%v", sawSpace0, sawAvatarSpace, sawTalismanSpace)
	}
}
