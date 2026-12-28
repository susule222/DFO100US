package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPlayerMailLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, Config{DBPath: filepath.Join(t.TempDir(), "mail.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acc, err := st.DevelopmentAccount(ctx, "mail-owner")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := st.CreateCharacter(ctx, Character{AccountID: acc, Name: "Alice", ConfigVersion: "test-cfg", State: json.RawMessage(`{"gold":10000}`)}, 16)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := st.CreateCharacter(ctx, Character{AccountID: acc, Name: "Bob", ConfigVersion: "test-cfg", State: json.RawMessage(`{"gold":500}`)}, 16)
	if err != nil {
		t.Fatal(err)
	}

	found, ok, err := st.LookupCharacterByName(ctx, "bob")
	if err != nil || !ok || found.ID != bob.ID {
		t.Fatalf("LookupCharacterByName failed: found=%+v ok=%v err=%v", found, ok, err)
	}

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	_, sent, err := st.SendPlayerMails(ctx, acc, alice.ID, acc, bob.ID, alice.Name, bob.Name, "Hi Bob!", 1000, 2500, []PlayerMailItem{
		{Template: 3037, Count: 5, ItemKind: "material"},
	}, now, func(c Character) (json.RawMessage, []PlayerMailItem, error) {
		return json.RawMessage(`{"gold":6500}`), nil, nil
	})
	if err != nil || len(sent) != 1 || !IsPlayerMailID(sent[0].ID) {
		t.Fatalf("SendPlayerMails failed: sent=%+v err=%v", sent, err)
	}
	mid := sent[0].ID

	// Deleting a mail with uncollected attachment must fail.
	if _, err := st.DeletePlayerMails(ctx, acc, bob.ID, []uint64{mid}); !errors.Is(err, ErrMailHasAttachment) {
		t.Fatalf("expected ErrMailHasAttachment, got %v", err)
	}

	// Mark read preserves attachment and sets State=2.
	if err := st.MarkMailsRead(ctx, acc, bob.ID, []uint64{mid, 0x4000000000000009}); err != nil {
		t.Fatalf("MarkMailsRead failed: %v", err)
	}
	list, err := st.ListPlayerMails(ctx, acc, bob.ID, now)
	if err != nil || len(list) != 1 || list[0].State != 2 || !list[0].HasUncollectedAttachment() {
		t.Fatalf("expected 1 read mail with attachment, got %+v err=%v", list, err)
	}
	readSet, err := st.ReadMailIDSet(ctx, bob.ID)
	if err != nil || !readSet[0x4000000000000009] {
		t.Fatalf("expected persisted read ID for auction mail, got %+v err=%v", readSet, err)
	}

	// Return mail sends it back to Alice and removes it from Bob.
	ret, err := st.ReturnPlayerMails(ctx, acc, bob.ID, []uint64{mid}, now.Add(time.Minute))
	if err != nil || len(ret) != 1 || ret[0].RecipientCharID != alice.ID || ret[0].Gold != 2500 {
		t.Fatalf("ReturnPlayerMails failed: ret=%+v err=%v", ret, err)
	}
	bobList, _ := st.ListPlayerMails(ctx, acc, bob.ID, now.Add(time.Minute))
	if len(bobList) != 0 {
		t.Fatalf("expected Bob inbox empty after return, got %+v", bobList)
	}

	// Alice collects the returned mail idempotently, then deletes it.
	grants := 0
	_, collected, err := st.CollectPlayerMails(ctx, acc, alice.ID, []uint64{ret[0].ID}, func(c Character, m PlayerMail) (json.RawMessage, error) {
		grants++
		return json.RawMessage(`{"gold":9000}`), nil
	})
	if err != nil || len(collected) != 1 || grants != 1 {
		t.Fatalf("CollectPlayerMails failed: col=%v grants=%d err=%v", collected, grants, err)
	}
	_, _, err = st.CollectPlayerMails(ctx, acc, alice.ID, []uint64{ret[0].ID}, func(c Character, m PlayerMail) (json.RawMessage, error) {
		grants++
		return c.State, nil
	})
	if err != nil || grants != 1 {
		t.Fatalf("CollectPlayerMails replay should be idempotent: grants=%d err=%v", grants, err)
	}
	if _, err := st.DeletePlayerMails(ctx, acc, alice.ID, []uint64{ret[0].ID}); err != nil {
		t.Fatalf("DeletePlayerMails after collect failed: %v", err)
	}
	aliceList, _ := st.ListPlayerMails(ctx, acc, alice.ID, now.Add(2*time.Minute))
	if len(aliceList) != 0 {
		t.Fatalf("expected Alice inbox empty after delete, got %+v", aliceList)
	}

	// System mail cannot be returned.
	sys, err := st.DeliverSystemMail(ctx, acc, bob.ID, "GM", "Notice", "Hello", 0, nil, now)
	if err != nil {
		t.Fatalf("DeliverSystemMail failed: %v", err)
	}
	if _, err := st.ReturnPlayerMails(ctx, acc, bob.ID, []uint64{sys.ID}, now); !errors.Is(err, ErrMailNotReturnable) {
		t.Fatalf("expected ErrMailNotReturnable for system mail, got %v", err)
	}
	if _, err := st.DeletePlayerMails(ctx, acc, bob.ID, []uint64{sys.ID}); err != nil {
		t.Fatalf("text-only system mail delete failed: %v", err)
	}
}
