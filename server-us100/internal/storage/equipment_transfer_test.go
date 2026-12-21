package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestCommitCharacterTransfer(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, Config{DBPath: filepath.Join(t.TempDir(), "transfer.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acct, err := store.DevelopmentAccount(ctx, "transfer-test")
	if err != nil {
		t.Fatal(err)
	}
	const ver = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	a, err := store.CreateCharacter(ctx, Character{AccountID: acct, Name: "RoleA", ConfigVersion: ver, State: json.RawMessage(`{"items":[1]}`)}, 10)
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.CreateCharacter(ctx, Character{AccountID: acct, Name: "RoleB", ConfigVersion: ver, State: json.RawMessage(`{"items":[]}`)}, 10)
	if err != nil {
		t.Fatal(err)
	}

	// Self transfer rejected.
	if _, _, _, err := store.CommitCharacterTransfer(ctx, acct, a.ID, a.ID, ver, "self", "m", func(f, t Character) (json.RawMessage, json.RawMessage, json.RawMessage, error) {
		return f.State, t.State, json.RawMessage(`{}`), nil
	}); err == nil {
		t.Fatal("expected self-transfer error")
	}

	// Callback error rolls back both rows.
	wantErr := errors.New("boom")
	if _, _, applied, err := store.CommitCharacterTransfer(ctx, acct, a.ID, b.ID, ver, "fail-1", "m", func(f, t Character) (json.RawMessage, json.RawMessage, json.RawMessage, error) {
		return json.RawMessage(`{"items":[]}`), json.RawMessage(`{"items":[1]}`), json.RawMessage(`{}`), wantErr
	}); !errors.Is(err, wantErr) || applied {
		t.Fatalf("expected rollback, applied=%v err=%v", applied, err)
	}
	la, _ := store.LiveCharacter(acct, a.ID)
	lb, _ := store.LiveCharacter(acct, b.ID)
	if string(la.State) != `{"items":[1]}` || string(lb.State) != `{"items":[]}` {
		t.Fatalf("states mutated on rollback: a=%s b=%s", la.State, lb.State)
	}

	// Successful transfer commits both rows atomically.
	var calls int
	apply := func(f, t Character) (json.RawMessage, json.RawMessage, json.RawMessage, error) {
		calls++
		return json.RawMessage(`{"items":[]}`), json.RawMessage(`{"items":[1]}`), json.RawMessage(`{"ok":true}`), nil
	}
	fa, tb, applied, err := store.CommitCharacterTransfer(ctx, acct, a.ID, b.ID, ver, "tx-1", "m", apply)
	if err != nil || !applied || calls != 1 {
		t.Fatalf("commit failed: applied=%v calls=%d err=%v", applied, calls, err)
	}
	if string(fa.State) != `{"items":[]}` || string(tb.State) != `{"items":[1]}` {
		t.Fatalf("unexpected post-transfer states: a=%s b=%s", fa.State, tb.State)
	}

	// Replay with same key does not invoke apply again.
	fa2, tb2, applied2, err := store.CommitCharacterTransfer(ctx, acct, a.ID, b.ID, ver, "tx-1", "m", apply)
	if err != nil || applied2 || calls != 1 {
		t.Fatalf("replay failed: applied=%v calls=%d err=%v", applied2, calls, err)
	}
	if string(fa2.State) != `{"items":[]}` || string(tb2.State) != `{"items":[1]}` {
		t.Fatalf("unexpected replay states: a=%s b=%s", fa2.State, tb2.State)
	}
}
