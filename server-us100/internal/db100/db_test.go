package db100

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

type row struct {
	HP  int    `json:"hp"`
	Tag string `json:"tag"`
}

func TestPutGetDeleteReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "us100.db")

	db, err := Open(path)
	if err != nil {
		t.Fatalf("open fresh: %v", err)
	}
	if db.Revision() != 0 {
		t.Fatalf("fresh revision = %d", db.Revision())
	}
	if err := db.Put("characters", "11", row{HP: 31600, Tag: "live"}); err != nil {
		t.Fatalf("put: %v", err)
	}
	if db.Revision() != 1 {
		t.Fatalf("revision after put = %d", db.Revision())
	}

	var got row
	ok, err := db.Get("characters", "11", &got)
	if err != nil || !ok || got.HP != 31600 || got.Tag != "live" {
		t.Fatalf("get = %v,%v,%+v", ok, err, got)
	}

	// Close and reopen: the mutation must reload from disk, not from the
	// in-process shared instance.
	db.Close()
	db2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db2.Close()
	ok, err = db2.Get("characters", "11", &got)
	if err != nil || !ok || got.HP != 31600 {
		t.Fatalf("get after reopen = %v,%v,%+v", ok, err, got)
	}
	if db2.Revision() != 1 {
		t.Fatalf("revision after reopen = %d", db2.Revision())
	}

	if err := db2.Delete("characters", "11"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if ok, _ := db2.Get("characters", "11", nil); ok {
		t.Fatal("row still present after delete")
	}
	// Deleting a missing key is a no-op, not an error, and bumps nothing.
	if err := db2.Delete("characters", "11"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if db2.Revision() != 2 {
		t.Fatalf("revision after delete = %d", db2.Revision())
	}
}

func TestHeaderGuards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(path, []byte(`{"magic":"NOPE","version":1,"revision":0,"tables":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("wrong magic accepted")
	}
	if err := os.WriteFile(path, []byte(`not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestMutateTransaction(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "tx.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = db.Mutate(func(tx *Tx) error {
		if err := tx.Put("character_world", "1/2", row{HP: 1}); err != nil {
			return err
		}
		return tx.Put("character_world", "1/3", row{HP: 2})
	})
	if err != nil {
		t.Fatalf("mutate: %v", err)
	}
	if keys := db.Keys("character_world"); len(keys) != 2 || keys[0] != "1/2" {
		t.Fatalf("keys = %v", keys)
	}
	if db.Revision() != 1 {
		t.Fatalf("two-row tx revision = %d, want single bump", db.Revision())
	}

	// A failing transaction must not persist partial writes.
	failErr := os.ErrInvalid
	err = db.Mutate(func(tx *Tx) error {
		if err := tx.Put("character_world", "1/9", row{HP: 9}); err != nil {
			return err
		}
		return failErr
	})
	if err != failErr {
		t.Fatalf("mutate error = %v", err)
	}
	if ok, _ := db.Get("character_world", "1/9", nil); ok {
		t.Fatal("failed tx left a row")
	}
}

func TestEachOrder(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "each.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"c", "a", "b"} {
		if err := db.Put("t", k, row{Tag: k}); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	db.Each("t", func(key string, raw json.RawMessage) bool {
		seen = append(seen, key)
		return true
	})
	if len(seen) != 3 || seen[0] != "a" || seen[2] != "c" {
		t.Fatalf("Each order = %v", seen)
	}
	// Early stop.
	count := 0
	db.Each("t", func(string, json.RawMessage) bool { count++; return false })
	if count != 1 {
		t.Fatalf("Each early stop visited %d", count)
	}
}

func TestCrashConsistency(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crash.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Put("characters", "1", row{HP: 100}); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash that left a half-written temp file behind and a valid
	// main file: rename-based flush means the main file is either the old or
	// the new document, never a mix.
	if err := os.WriteFile(path+".tmp", []byte(`{"magic":"US100DB`), 0o644); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db2, err := Open(path)
	if err != nil {
		t.Fatalf("open after crash: %v", err)
	}
	defer db2.Close()
	var got row
	ok, err := db2.Get("characters", "1", &got)
	if err != nil || !ok || got.HP != 100 {
		t.Fatalf("post-crash row = %v,%v,%+v", ok, err, got)
	}
	// The next write must replace the stale tmp, not fail on it.
	if err := db2.Put("characters", "1", row{HP: 200}); err != nil {
		t.Fatalf("put over stale tmp: %v", err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("tmp file left behind: %v", err)
	}
}

func TestRegistrySharedInstance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("same path opened twice returned different instances")
	}
	if err := a.Put("t", "1", row{HP: 7}); err != nil {
		t.Fatal(err)
	}
	var got row
	ok, err := b.Get("t", "1", &got)
	if err != nil || !ok || got.HP != 7 {
		t.Fatalf("second handle did not see the write: %v %v %+v", ok, err, got)
	}
	// Two refs: closing one keeps the instance registered.
	a.Close()
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if c != b {
		t.Fatal("instance replaced while a reference was still open")
	}
	b.Close()
	c.Close()
	// All refs released: the next open must reload from disk.
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d == b {
		t.Fatal("closed instance was handed out again")
	}
	ok, err = d.Get("t", "1", &got)
	if err != nil || !ok || got.HP != 7 {
		t.Fatalf("reload lost the row: %v %v %+v", ok, err, got)
	}
}

func TestCharLockSerializes(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "lock.db"))
	if err != nil {
		t.Fatal(err)
	}
	l1 := db.CharLock("acct-1")
	l2 := db.CharLock("acct-1")
	if l1 != l2 {
		t.Fatal("CharLock returned different mutexes for one key")
	}
	l1.Lock()
	done := make(chan struct{})
	go func() { l2.Lock(); l2.Unlock(); close(done) }()
	select {
	case <-done:
		t.Fatal("second lock acquired while first held")
	default:
	}
	l1.Unlock()
	<-done
}

func TestImportSeed(t *testing.T) {
	dir := t.TempDir()
	seedPath := filepath.Join(dir, "seed.json")
	seed := map[string][]map[string]any{
		"characters": {
			{"id": float64(11), "account_id": float64(1), "hp": float64(31600)},
		},
		"character_world": {
			{"character_id": float64(11), "revision": float64(1)},
		},
		"character_quests": {
			{"character_id": float64(11), "quest_id": float64(3145), "status": "accepted"},
		},
	}
	raw, _ := json.Marshal(seed)
	if err := os.WriteFile(seedPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := Open(filepath.Join(dir, "seeded.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ImportSeed(seedPath); err != nil {
		t.Fatalf("import: %v", err)
	}
	if keys := db.Keys("characters"); len(keys) != 1 || keys[0] != "11" {
		t.Fatalf("seeded characters keys = %v", keys)
	}
	if keys := db.Keys("character_world"); len(keys) != 1 || keys[0] != "11" {
		t.Fatalf("seeded world keys = %v", keys)
	}
	if keys := db.Keys("character_quests"); len(keys) != 1 || keys[0] != "11/3145" {
		t.Fatalf("seeded quest keys = %v", keys)
	}
	// Existing rows win over seed rows.
	if err := db.Put("characters", "11", row{HP: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.ImportSeed(seedPath); err != nil {
		t.Fatal(err)
	}
	var got row
	if _, err := db.Get("characters", "11", &got); err != nil || got.HP != 1 {
		t.Fatalf("seed overwrote live row: %v %+v", err, got)
	}
	// Missing seed file is a no-op.
	if err := db.ImportSeed(filepath.Join(dir, "missing.json")); err != nil {
		t.Fatalf("missing seed: %v", err)
	}
}

func TestMutateUndoRollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "undo.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.Put("t1", "k1", row{HP: 10, Tag: "orig"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Put("t1", "k2", row{HP: 20, Tag: "keep"}); err != nil {
		t.Fatal(err)
	}

	failErr := os.ErrPermission
	err = db.Mutate(func(tx *Tx) error {
		if err := tx.Put("t1", "k1", row{HP: 999, Tag: "dirty"}); err != nil {
			return err
		}
		if err := tx.Put("t1", "k1", row{HP: 888, Tag: "dirty2"}); err != nil {
			return err
		}
		tx.Delete("t1", "k2")
		if err := tx.Put("t1", "k3", row{HP: 30, Tag: "new"}); err != nil {
			return err
		}
		if err := tx.Put("t2", "n1", row{HP: 40, Tag: "newtable"}); err != nil {
			return err
		}
		return failErr
	})
	if err != failErr {
		t.Fatalf("mutate err = %v, want %v", err, failErr)
	}

	var got row
	if ok, gerr := db.Get("t1", "k1", &got); gerr != nil || !ok || got.HP != 10 || got.Tag != "orig" {
		t.Fatalf("k1 after rollback = (%v, %v, %+v)", ok, gerr, got)
	}
	if ok, gerr := db.Get("t1", "k2", &got); gerr != nil || !ok || got.HP != 20 || got.Tag != "keep" {
		t.Fatalf("k2 after rollback = (%v, %v, %+v)", ok, gerr, got)
	}
	if ok, _ := db.Get("t1", "k3", nil); ok {
		t.Fatal("k3 should be deleted on rollback")
	}
	if keys := db.Keys("t2"); len(keys) != 0 {
		t.Fatalf("t2 keys = %v, want empty", keys)
	}
	if db.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", db.Revision())
	}
}

func TestTableRevision(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "tablerev.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.Put("a", "1", row{HP: 1}); err != nil {
		t.Fatal(err)
	}
	if db.TableRevision("a") != 1 || db.TableRevision("b") != 0 {
		t.Fatalf("unexpected table revs: a=%d b=%d", db.TableRevision("a"), db.TableRevision("b"))
	}
	if err := db.Put("b", "1", row{HP: 2}); err != nil {
		t.Fatal(err)
	}
	if db.TableRevision("a") != 1 || db.TableRevision("b") != 1 {
		t.Fatalf("writing b touched a: a=%d b=%d", db.TableRevision("a"), db.TableRevision("b"))
	}
	if err := db.Mutate(func(tx *Tx) error {
		if tx.TableRevision("a") != 1 {
			t.Fatalf("tx.TableRevision(a) = %d, want 1", tx.TableRevision("a"))
		}
		return tx.Put("a", "2", row{HP: 3})
	}); err != nil {
		t.Fatal(err)
	}
	if db.TableRevision("a") != 2 {
		t.Fatalf("a rev = %d, want 2", db.TableRevision("a"))
	}
}

func TestWALDurabilityAcrossCrash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "walcrash.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Put("characters", "1", row{HP: 100, Tag: "base"}); err != nil {
		t.Fatal(err)
	}
	// Long debounce so background compaction does not run before we copy the uncompacted WAL.
	if err := db.EnableWAL(10*time.Second, 20*time.Second); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Put("characters", "1", row{HP: 250, Tag: "wal1"}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Mutate(func(tx *Tx) error {
		if err := tx.Put("characters", "2", row{HP: 300, Tag: "wal2"}); err != nil {
			return err
		}
		tx.Delete("characters", "1")
		return tx.Put("characters", "1", row{HP: 275, Tag: "wal3"})
	}); err != nil {
		db.Close()
		t.Fatal(err)
	}

	// Copy main DB + WAL to simulate an ungraceful process termination without Close().
	crashDir := t.TempDir()
	crashPath := filepath.Join(crashDir, "crashed.db")
	mainBytes, err := os.ReadFile(path)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	walBytes, err := os.ReadFile(path + "-wal")
	if err != nil || len(walBytes) == 0 {
		db.Close()
		t.Fatalf("expected non-empty WAL: err=%v len=%d", err, len(walBytes))
	}
	// Append a partial truncated trailing line without '\n' to simulate a mid-write crash.
	walBytes = append(walBytes, []byte(`{"r":999,"ops":[{"t":"characters","k":"3"`)...)
	if err := os.WriteFile(crashPath, mainBytes, 0o644); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := os.WriteFile(crashPath+"-wal", walBytes, 0o644); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	recovered, err := Open(crashPath)
	if err != nil {
		t.Fatalf("recover crashed WAL: %v", err)
	}
	defer recovered.Close()
	if _, err := os.Stat(crashPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("expected WAL file removed after replay compaction, stat err=%v", err)
	}
	var got row
	if ok, gerr := recovered.Get("characters", "1", &got); gerr != nil || !ok || got.HP != 275 || got.Tag != "wal3" {
		t.Fatalf("char 1 after recovery = (%v, %v, %+v)", ok, gerr, got)
	}
	if ok, gerr := recovered.Get("characters", "2", &got); gerr != nil || !ok || got.HP != 300 || got.Tag != "wal2" {
		t.Fatalf("char 2 after recovery = (%v, %v, %+v)", ok, gerr, got)
	}
	if ok, _ := recovered.Get("characters", "3", nil); ok {
		t.Fatal("partial trailing WAL line should not have been applied")
	}
}

func TestWALBackgroundCompaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "walbg.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnableWAL(30*time.Millisecond, 100*time.Millisecond); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Put("t", "k", row{HP: 555, Tag: "bg"}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	compacted := false
	for time.Now().Before(deadline) {
		st, serr := os.Stat(path + "-wal")
		if serr == nil && st.Size() == 0 {
			compacted = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	db.Close()
	if !compacted {
		t.Fatal("expected background WAL compaction to truncate -wal")
	}
	if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("expected Close to remove empty -wal: %v", err)
	}
	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var got row
	if ok, gerr := db2.Get("t", "k", &got); gerr != nil || !ok || got.HP != 555 {
		t.Fatalf("after bg compact + reopen = (%v, %v, %+v)", ok, gerr, got)
	}
}

func seedBenchmarkDB(b *testing.B, useWAL bool) *DB {
	b.Helper()
	path := filepath.Join(b.TempDir(), "bench.db")
	db, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	if err := db.Mutate(func(tx *Tx) error {
		for i := 0; i < 12000; i++ {
			if err := tx.Put("us224_town_auction_offers", strconv.Itoa(i+1), row{HP: i, Tag: "auction-offer-payload-sample"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		db.Close()
		b.Fatal(err)
	}
	if useWAL {
		if err := db.EnableWAL(250*time.Millisecond, 2*time.Second); err != nil {
			db.Close()
			b.Fatal(err)
		}
	}
	return db
}

func BenchmarkMutateLargeDB_SyncSnapshot(b *testing.B) {
	db := seedBenchmarkDB(b, false)
	defer db.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := db.Mutate(func(tx *Tx) error {
			return tx.Put("characters", "48", row{HP: i, Tag: "bench"})
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMutateLargeDB_WAL(b *testing.B) {
	db := seedBenchmarkDB(b, true)
	defer db.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := db.Mutate(func(tx *Tx) error {
			return tx.Put("characters", "48", row{HP: i, Tag: "bench"})
		}); err != nil {
			b.Fatal(err)
		}
	}
}
