package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestAsyncEventLoggerConcurrentAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	l, err := newAsyncEventLogger(path)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				l.Log(map[string]any{"kind": "test", "g": id, "i": i})
			}
		}(g)
	}
	wg.Wait()
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Logging after Close must be a safe no-op.
	l.Log(map[string]any{"kind": "after_close"})
	if err := l.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	if len(lines) != 400 {
		t.Fatalf("line count = %d, want 400", len(lines))
	}
	for i, line := range lines {
		var row map[string]any
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i, err)
		}
		if row["time"] == "" || row["kind"] != "test" {
			t.Fatalf("line %d unexpected fields: %v", i, row)
		}
	}
}
