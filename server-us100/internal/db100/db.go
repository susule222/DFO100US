// Package db100 is the 100US server's own single-file database.
//
// It replaces the borrowed PostgreSQL/Redis stack with a dependency-free store
// that opens in milliseconds and survives crashes: one JSON document on disk,
// written atomically (temp file + fsync + rename) after every mutation, with a
// header magic, a format version and a monotonically increasing revision.
//
// Tables are string-keyed maps of JSON rows. Concurrency is a single writer
// (the server process) guarded by an in-process mutex, plus per-character
// locks that replace the old Redis advisory locks.
package db100

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	magic             = "US100DB1"
	version           = 1
	walAutoFlushBytes = 4 << 20 // force exclusive-writer snapshot if uncompacted WAL reaches 4 MiB
)

type document struct {
	Magic    string                                `json:"magic"`
	Version  int                                   `json:"version"`
	Revision uint64                                `json:"revision"`
	Tables   map[string]map[string]json.RawMessage `json:"tables"`
}

type walOp struct {
	Table string          `json:"t"`
	Key   string          `json:"k"`
	Val   json.RawMessage `json:"v,omitempty"`
	Del   bool            `json:"d,omitempty"`
}

type walEntry struct {
	Rev uint64  `json:"r"`
	Ops []walOp `json:"ops"`
}

type dbSnapshot struct {
	rev    uint64
	tables []string
	chunks [][]byte
}

// DB is an open database file.
type DB struct {
	path string
	abs  string
	refs int // guarded by registryMu

	compactMu sync.Mutex // lock order: compactMu -> writeMu -> mu
	writeMu   sync.Mutex
	mu        sync.RWMutex
	doc       document
	charMu    sync.Map // character lock key -> *sync.Mutex

	tableRev   map[string]uint64
	tableBytes map[string][]byte

	walEnabled  bool
	walPath     string
	walFile     *os.File
	walBytes    int64
	walDirty    bool
	walDebounce time.Duration
	walMaxWait  time.Duration
	walWake     chan struct{}
	walStop     chan struct{}
	walDone     chan struct{}
}

// Open databases by absolute path. One process holds one live snapshot per
// file: opening the same path twice returns the same instance (refcounted),
// so every Store in the process sees the same rows, exactly like connections
// to one PostgreSQL server did. A fresh process loads from disk.
var (
	registryMu sync.Mutex
	registry   = map[string]*DB{}
)

// Open loads path, creating an empty database when it does not exist. Callers
// pair it with Close, which releases the shared instance's reference.
func Open(path string) (*DB, error) {
	return openPath(path, true)
}

// OpenExisting loads path only if the database file already exists on disk.
// When path is missing it returns os.ErrNotExist without creating any file.
func OpenExisting(path string) (*DB, error) {
	return openPath(path, false)
}

func openPath(path string, createIfMissing bool) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if db, ok := registry[abs]; ok {
		db.refs++
		return db, nil
	}
	db := &DB{
		path:       path,
		abs:        abs,
		walPath:    path + "-wal",
		doc:        document{Magic: magic, Version: version, Tables: map[string]map[string]json.RawMessage{}},
		tableRev:   map[string]uint64{},
		tableBytes: map[string][]byte{},
	}
	raw, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		if !createIfMissing {
			return nil, fmt.Errorf("db100: database not found at %s (create an account first): %w", path, os.ErrNotExist)
		}
		if err := writeSnapshotFile(db.path, db.captureSnapshotLocked()); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(raw, &db.doc); err != nil {
			return nil, fmt.Errorf("db100: open %s: %w", path, err)
		}
		if db.doc.Magic != magic || db.doc.Version != version {
			return nil, fmt.Errorf("db100: %s: unsupported header %q v%d", path, db.doc.Magic, db.doc.Version)
		}
		if db.doc.Tables == nil {
			db.doc.Tables = map[string]map[string]json.RawMessage{}
		}
	}
	if err := db.replayWALOnOpen(); err != nil {
		return nil, err
	}
	db.refs = 1
	registry[abs] = db
	return db, nil
}

// replayWALOnOpen replays any uncompacted -wal journal on disk and compacts the
// main database snapshot before deleting the stale WAL file.
func (db *DB) replayWALOnOpen() error {
	f, err := os.Open(db.walPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	replayed := false
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, rerr := reader.ReadBytes('\n')
		if len(line) > 0 {
			// A trailing line without '\n' indicates a partial mid-line crash write; ignore it.
			if line[len(line)-1] != '\n' {
				break
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var entry walEntry
				if uerr := json.Unmarshal(trimmed, &entry); uerr != nil {
					// Ignore partial/corrupt tail line; fail only if followed by more valid lines?
					// Since every crash can only truncate the tail, stopping at first corrupt line is safe.
					break
				}
				if entry.Rev > db.doc.Revision {
					for _, op := range entry.Ops {
						if op.Del {
							if db.doc.Tables[op.Table] != nil {
								delete(db.doc.Tables[op.Table], op.Key)
							}
						} else {
							if db.doc.Tables[op.Table] == nil {
								db.doc.Tables[op.Table] = map[string]json.RawMessage{}
							}
							db.doc.Tables[op.Table][op.Key] = op.Val
						}
						db.tableRev[op.Table]++
						delete(db.tableBytes, op.Table)
					}
					db.doc.Revision = entry.Rev
					replayed = true
				}
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			_ = f.Close()
			return rerr
		}
	}
	_ = f.Close()
	if replayed {
		if err := writeSnapshotFile(db.path, db.captureSnapshotLocked()); err != nil {
			return err
		}
	}
	_ = os.Remove(db.walPath)
	return nil
}

// EnableWAL activates append-only WAL writes and background atomic compaction so
// individual Put/Delete/Mutate calls flush a tiny delta instead of marshaling
// and fsyncing the entire JSON snapshot synchronously.
func (db *DB) EnableWAL(debounce, maxWait time.Duration) error {
	if debounce <= 0 {
		debounce = 250 * time.Millisecond
	}
	if maxWait < debounce {
		maxWait = 2 * time.Second
	}
	db.compactMu.Lock()
	defer db.compactMu.Unlock()
	db.writeMu.Lock()
	defer db.writeMu.Unlock()
	db.mu.Lock()
	if db.walEnabled {
		db.mu.Unlock()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(db.walPath), 0o755); err != nil {
		db.mu.Unlock()
		return err
	}
	// Open without O_APPEND so Windows retains GENERIC_WRITE for Truncate(0) during
	// WAL compaction; every write is serialized by writeMu so Seek(0, io.SeekEnd) stays aligned.
	f, err := os.OpenFile(db.walPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		db.mu.Unlock()
		return err
	}
	walSize, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		_ = f.Close()
		db.mu.Unlock()
		return err
	}
	db.walFile = f
	db.walBytes = walSize
	db.walDirty = walSize > 0
	db.walDebounce = debounce
	db.walMaxWait = maxWait
	db.walWake = make(chan struct{}, 1)
	db.walStop = make(chan struct{})
	db.walDone = make(chan struct{})
	db.walEnabled = true
	wake := db.walWake
	stop := db.walStop
	done := db.walDone
	db.mu.Unlock()

	go db.walCompactorLoop(wake, stop, done, debounce, maxWait)
	return nil
}

func (db *DB) walCompactorLoop(wake <-chan struct{}, stop <-chan struct{}, done chan struct{}, debounce, maxWait time.Duration) {
	defer close(done)
	var debounceTimer *time.Timer
	var maxTimer *time.Timer
	var debounceCh <-chan time.Time
	var maxCh <-chan time.Time

	stopTimers := func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
			debounceTimer = nil
			debounceCh = nil
		}
		if maxTimer != nil {
			maxTimer.Stop()
			maxTimer = nil
			maxCh = nil
		}
	}

	for {
		select {
		case <-stop:
			stopTimers()
			return
		case <-wake:
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(debounce)
				debounceCh = debounceTimer.C
			} else {
				if !debounceTimer.Stop() {
					select {
					case <-debounceTimer.C:
					default:
					}
				}
				debounceTimer.Reset(debounce)
			}
			if maxTimer == nil {
				maxTimer = time.NewTimer(maxWait)
				maxCh = maxTimer.C
			}
		case <-debounceCh:
			stopTimers()
			_ = db.compactWAL(false)
		case <-maxCh:
			stopTimers()
			_ = db.compactWAL(false)
		}
	}
}

func (db *DB) signalWALCompactorLocked() {
	if db.walWake == nil {
		return
	}
	select {
	case db.walWake <- struct{}{}:
	default:
	}
}

// compactWAL writes an atomic main snapshot from cache and truncates the WAL.
// When forceExclusive is true (or WAL size >= walAutoFlushBytes), writeMu is
// held across snapshot writing so truncation is guaranteed in one pass while mu
// remains unlocked for readers.
func (db *DB) compactWAL(forceExclusive bool) error {
	db.compactMu.Lock()
	defer db.compactMu.Unlock()

	db.writeMu.Lock()
	db.mu.Lock()
	if !db.walEnabled || db.walFile == nil || !db.walDirty {
		db.mu.Unlock()
		db.writeMu.Unlock()
		return nil
	}
	snap := db.captureSnapshotLocked()
	holdWrite := forceExclusive || db.walBytes >= walAutoFlushBytes
	db.mu.Unlock()
	if !holdWrite {
		db.writeMu.Unlock()
	}

	err := writeSnapshotFile(db.path, snap)
	if err != nil {
		if holdWrite {
			db.writeMu.Unlock()
		}
		return err
	}

	if !holdWrite {
		db.writeMu.Lock()
	}
	db.mu.Lock()
	if db.walEnabled && db.walFile != nil && db.doc.Revision == snap.rev {
		if err := db.walFile.Truncate(0); err == nil {
			_, _ = db.walFile.Seek(0, io.SeekStart)
			db.walBytes = 0
			db.walDirty = false
		}
	}
	db.mu.Unlock()
	db.writeMu.Unlock()
	return nil
}

// Flush synchronously compacts any pending WAL writes into the main database file.
func (db *DB) Flush() error {
	return db.compactWAL(true)
}

// Close releases one reference. The instance leaves the registry when the
// last reference goes away, so a later Open re-reads the file from disk.
func (db *DB) Close() error {
	registryMu.Lock()
	db.refs--
	last := db.refs <= 0
	if last {
		delete(registry, db.abs)
	}
	registryMu.Unlock()
	if !last {
		return nil
	}

	db.mu.RLock()
	hasWAL := db.walEnabled
	stop := db.walStop
	done := db.walDone
	db.mu.RUnlock()
	if !hasWAL {
		return nil
	}
	if stop != nil {
		close(stop)
		if done != nil {
			<-done
		}
	}
	flushErr := db.compactWAL(true)
	db.compactMu.Lock()
	defer db.compactMu.Unlock()
	db.writeMu.Lock()
	defer db.writeMu.Unlock()
	db.mu.Lock()
	var closeErr error
	if db.walFile != nil {
		closeErr = db.walFile.Close()
		db.walFile = nil
	}
	cleanWAL := !db.walDirty
	db.walEnabled = false
	db.mu.Unlock()
	if flushErr == nil && cleanWAL {
		_ = os.Remove(db.walPath)
	}
	if flushErr != nil {
		return flushErr
	}
	return closeErr
}

// Path reports the file backing the database.
func (db *DB) Path() string { return db.path }

// Revision is the mutation counter, useful for tests and diagnostics.
func (db *DB) Revision() uint64 {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.doc.Revision
}

// TableRevision returns the per-table mutation counter.
func (db *DB) TableRevision(table string) uint64 {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.tableRev[table]
}

// Get decodes table[key] into out when present.
func (db *DB) Get(table, key string, out any) (bool, error) {
	db.mu.RLock()
	raw, ok := db.doc.Tables[table][key]
	db.mu.RUnlock()
	if !ok {
		return false, nil
	}
	if out == nil {
		return true, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return true, fmt.Errorf("db100: %s[%s]: %w", table, key, err)
	}
	return true, nil
}

// Raw returns the stored bytes for table[key] without decoding.
func (db *DB) Raw(table, key string) (json.RawMessage, bool) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	raw, ok := db.doc.Tables[table][key]
	return raw, ok
}

// Put marshals v and stores it at table[key], persisting the change.
func (db *DB) Put(table, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("db100: %s[%s]: %w", table, key, err)
	}
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	db.mu.Lock()
	tableExisted := db.doc.Tables[table] != nil
	if !tableExisted {
		db.doc.Tables[table] = map[string]json.RawMessage{}
	}
	prev, existed := db.doc.Tables[table][key]
	db.doc.Tables[table][key] = raw
	dirty := map[string]struct{}{table: {}}
	ops := []walOp{{Table: table, Key: key, Val: raw}}
	rollback := func() {
		if existed {
			db.doc.Tables[table][key] = prev
		} else {
			delete(db.doc.Tables[table], key)
			if !tableExisted && len(db.doc.Tables[table]) == 0 {
				delete(db.doc.Tables, table)
			}
		}
	}
	return db.commitWriteLocked(ops, dirty, rollback)
}

// Delete removes table[key], persisting the change. Missing keys are not errors.
func (db *DB) Delete(table, key string) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	db.mu.Lock()
	prev, ok := db.doc.Tables[table][key]
	if !ok {
		db.mu.Unlock()
		return nil
	}
	delete(db.doc.Tables[table], key)
	dirty := map[string]struct{}{table: {}}
	ops := []walOp{{Table: table, Key: key, Del: true}}
	rollback := func() {
		if db.doc.Tables[table] == nil {
			db.doc.Tables[table] = map[string]json.RawMessage{}
		}
		db.doc.Tables[table][key] = prev
	}
	return db.commitWriteLocked(ops, dirty, rollback)
}

// Keys returns the sorted keys of a table.
func (db *DB) Keys(table string) []string {
	db.mu.RLock()
	defer db.mu.RUnlock()
	rows := db.doc.Tables[table]
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Each decodes every row of a table in key order until fn returns false.
func (db *DB) Each(table string, fn func(key string, raw json.RawMessage) bool) {
	db.mu.RLock()
	rows := db.doc.Tables[table]
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	snapshot := make([]json.RawMessage, len(keys))
	for i, k := range keys {
		snapshot[i] = rows[k]
	}
	db.mu.RUnlock()
	for i, k := range keys {
		if !fn(k, snapshot[i]) {
			return
		}
	}
}

type txKey struct {
	table string
	key   string
}

type txUndo struct {
	table        string
	key          string
	prev         json.RawMessage
	existed      bool
	tableExisted bool
}

// Mutate runs fn under the write lock and persists once when fn reports a
// change. It is the transactional primitive the storage layer builds on.
func (db *DB) Mutate(fn func(tx *Tx) error) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	db.mu.Lock()
	tx := &Tx{db: db}
	if err := fn(tx); err != nil {
		// Roll back in O(touched keys): a failed transaction must not leave in-memory writes.
		tx.rollbackLocked()
		db.mu.Unlock()
		return err
	}
	if !tx.changed {
		db.mu.Unlock()
		return nil
	}
	return db.commitWriteLocked(tx.ops, tx.dirtyTables, tx.rollbackLocked)
}

// commitWriteLocked persists an already-applied in-memory mutation. Caller must hold
// both db.writeMu and db.mu; db.mu is released before returning.
func (db *DB) commitWriteLocked(ops []walOp, dirty map[string]struct{}, rollback func()) error {
	db.doc.Revision++
	for t := range dirty {
		db.tableRev[t]++
		delete(db.tableBytes, t)
	}
	if db.walEnabled && db.walFile != nil {
		entry := walEntry{Rev: db.doc.Revision, Ops: ops}
		line, err := json.Marshal(entry)
		if err != nil {
			rollback()
			db.revertRevisionsLocked(dirty)
			db.mu.Unlock()
			return err
		}
		line = append(line, '\n')
		if _, err := db.walFile.Write(line); err != nil {
			rollback()
			db.revertRevisionsLocked(dirty)
			db.mu.Unlock()
			return err
		}
		db.walBytes += int64(len(line))
		db.walDirty = true
		db.signalWALCompactorLocked()
		db.mu.Unlock()
		return nil
	}

	snap := db.captureSnapshotLocked()
	db.mu.Unlock()

	if err := writeSnapshotFile(db.path, snap); err != nil {
		db.mu.Lock()
		rollback()
		db.revertRevisionsLocked(dirty)
		db.mu.Unlock()
		return err
	}
	return nil
}

func (db *DB) revertRevisionsLocked(dirty map[string]struct{}) {
	db.doc.Revision--
	for t := range dirty {
		if db.tableRev[t] > 0 {
			db.tableRev[t]--
		}
		delete(db.tableBytes, t)
	}
}

// Tx is a write transaction over the in-memory document.
type Tx struct {
	db          *DB
	changed     bool
	undo        []txUndo
	undoSeen    map[txKey]struct{}
	dirtyTables map[string]struct{}
	ops         []walOp
}

// TableRevision returns the per-table mutation counter inside the active transaction.
func (tx *Tx) TableRevision(table string) uint64 {
	return tx.db.tableRev[table]
}

func (tx *Tx) recordUndoLocked(table, key string) {
	if tx.dirtyTables == nil {
		tx.dirtyTables = map[string]struct{}{}
	}
	tx.dirtyTables[table] = struct{}{}
	if tx.undoSeen == nil {
		tx.undoSeen = map[txKey]struct{}{}
	}
	tk := txKey{table: table, key: key}
	if _, seen := tx.undoSeen[tk]; seen {
		return
	}
	tx.undoSeen[tk] = struct{}{}
	rows := tx.db.doc.Tables[table]
	tableExisted := rows != nil
	var prev json.RawMessage
	var existed bool
	if tableExisted {
		prev, existed = rows[key]
	}
	tx.undo = append(tx.undo, txUndo{
		table:        table,
		key:          key,
		prev:         prev,
		existed:      existed,
		tableExisted: tableExisted,
	})
}

func (tx *Tx) rollbackLocked() {
	for i := len(tx.undo) - 1; i >= 0; i-- {
		u := tx.undo[i]
		if u.existed {
			if tx.db.doc.Tables[u.table] == nil {
				tx.db.doc.Tables[u.table] = map[string]json.RawMessage{}
			}
			tx.db.doc.Tables[u.table][u.key] = u.prev
		} else if tx.db.doc.Tables[u.table] != nil {
			delete(tx.db.doc.Tables[u.table], u.key)
			if !u.tableExisted && len(tx.db.doc.Tables[u.table]) == 0 {
				delete(tx.db.doc.Tables, u.table)
			}
		}
	}
}

// Get decodes table[key] inside the transaction.
func (tx *Tx) Get(table, key string, out any) (bool, error) {
	raw, ok := tx.db.doc.Tables[table][key]
	if !ok {
		return false, nil
	}
	if out == nil {
		return true, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return true, fmt.Errorf("db100: %s[%s]: %w", table, key, err)
	}
	return true, nil
}

// Raw returns stored bytes inside the transaction.
func (tx *Tx) Raw(table, key string) (json.RawMessage, bool) {
	raw, ok := tx.db.doc.Tables[table][key]
	return raw, ok
}

// Put stores v inside the transaction.
func (tx *Tx) Put(table, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("db100: %s[%s]: %w", table, key, err)
	}
	tx.recordUndoLocked(table, key)
	if tx.db.doc.Tables[table] == nil {
		tx.db.doc.Tables[table] = map[string]json.RawMessage{}
	}
	tx.db.doc.Tables[table][key] = raw
	tx.ops = append(tx.ops, walOp{Table: table, Key: key, Val: raw})
	tx.changed = true
	return nil
}

// Delete removes a row inside the transaction.
func (tx *Tx) Delete(table, key string) {
	if _, ok := tx.db.doc.Tables[table][key]; !ok {
		return
	}
	tx.recordUndoLocked(table, key)
	delete(tx.db.doc.Tables[table], key)
	tx.ops = append(tx.ops, walOp{Table: table, Key: key, Del: true})
	tx.changed = true
}

// Keys lists a table's keys inside the transaction.
func (tx *Tx) Keys(table string) []string {
	rows := tx.db.doc.Tables[table]
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// CharLock returns the per-character mutex, replacing the Redis advisory lock.
func (db *DB) CharLock(key string) *sync.Mutex {
	v, _ := db.charMu.LoadOrStore(key, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func appendJSONString(dst []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			b, _ := json.Marshal(s)
			return append(dst, b...)
		}
	}
	dst = append(dst, '"')
	dst = append(dst, s...)
	return append(dst, '"')
}

func encodeTableBytes(rows map[string]json.RawMessage) []byte {
	if len(rows) == 0 {
		return []byte("{}")
	}
	keys := make([]string, 0, len(rows))
	est := 2 + len(rows)*4
	for k, v := range rows {
		keys = append(keys, k)
		est += len(k) + len(v)
	}
	sort.Strings(keys)
	buf := make([]byte, 0, est)
	buf = append(buf, '{')
	for i, k := range keys {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = appendJSONString(buf, k)
		buf = append(buf, ':')
		raw := bytes.TrimSpace(rows[k])
		if len(raw) == 0 {
			buf = append(buf, "null"...)
		} else {
			buf = append(buf, raw...)
		}
	}
	buf = append(buf, '}')
	return buf
}

// captureSnapshotLocked returns an immutable snapshot of all tables. Caller holds db.mu.
func (db *DB) captureSnapshotLocked() dbSnapshot {
	tables := make([]string, 0, len(db.doc.Tables))
	for t := range db.doc.Tables {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	chunks := make([][]byte, len(tables))
	for i, t := range tables {
		chunk, ok := db.tableBytes[t]
		if !ok {
			chunk = encodeTableBytes(db.doc.Tables[t])
			db.tableBytes[t] = chunk
		}
		chunks[i] = chunk
	}
	return dbSnapshot{rev: db.doc.Revision, tables: tables, chunks: chunks}
}

func writeSnapshotFile(path string, snap dbSnapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 256*1024)
	var header [128]byte
	hb := header[:0]
	hb = append(hb, `{"magic":"US100DB1","version":1,"revision":`...)
	hb = strconv.AppendUint(hb, snap.rev, 10)
	hb = append(hb, `,"tables":{`...)
	if _, err := bw.Write(hb); err != nil {
		f.Close()
		return err
	}
	var keyBuf [128]byte
	for i, t := range snap.tables {
		if i > 0 {
			if err := bw.WriteByte(','); err != nil {
				f.Close()
				return err
			}
		}
		kb := appendJSONString(keyBuf[:0], t)
		kb = append(kb, ':')
		if _, err := bw.Write(kb); err != nil {
			f.Close()
			return err
		}
		if _, err := bw.Write(snap.chunks[i]); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := bw.WriteString("}}"); err != nil {
		f.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 10; attempt++ {
		renameErr = os.Rename(tmp, path)
		if renameErr == nil {
			return nil
		}
		time.Sleep(15 * time.Millisecond)
	}
	return renameErr
}

// ImportSeed loads a seed document (tables of row lists) produced by
// tools/export_pg_seed.py. Existing rows win; the seed only fills gaps.
func (db *DB) ImportSeed(seedPath string) error {
	raw, err := os.ReadFile(seedPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var seed map[string][]map[string]any
	if err := json.Unmarshal(raw, &seed); err != nil {
		return fmt.Errorf("db100: seed %s: %w", seedPath, err)
	}
	if err := db.Mutate(func(tx *Tx) error {
		for table, rows := range seed {
			for _, row := range rows {
				key, ok := seedKey(table, row)
				if !ok {
					continue
				}
				if _, exists := tx.Raw(table, key); exists {
					continue
				}
				if err := tx.Put(table, key, row); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return db.Flush()
}

// seedKey picks the primary key column per table. The keys it builds are
// byte-identical to the ones the storage layer writes at runtime, so seeded
// rows and live rows share one namespace.
func seedKey(table string, row map[string]any) (string, bool) {
	var cols []string
	switch table {
	case "accounts", "characters":
		cols = []string{"id"}
	case "account_currency":
		cols = []string{"account_id"}
	case "admin_grants":
		cols = []string{"grant_id"}
	case "character_world", "character_birth", "character_vaults", "character_fatigue":
		cols = []string{"character_id"}
	case "character_fatigue_rooms", "character_map_clears":
		cols = []string{"character_id", "run_id", "map_id"}
	case "character_quests", "character_quest_rewards":
		cols = []string{"character_id", "quest_id"}
	case "character_quest_repairs":
		cols = []string{"character_id", "quest_id", "reason"}
	case "character_tutorial_flags":
		cols = []string{"character_id", "flag"}
	case "character_events":
		cols = []string{"character_id", "event_key"}
	default:
		return "", false
	}
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		v, ok := row[c]
		if !ok {
			return "", false
		}
		switch t := v.(type) {
		case float64:
			// JSON numbers decode as float64; keep them integral-looking so
			// the key matches strconv's int64 formatting at runtime.
			parts = append(parts, strconv.FormatFloat(t, 'f', -1, 64))
		default:
			parts = append(parts, fmt.Sprint(v))
		}
	}
	key := parts[0]
	for _, p := range parts[1:] {
		key += "/" + p
	}
	return key, true
}
