package character

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"dfolan/internal/storage"
)

func TestApplyExpBuffAndMultiplier(t *testing.T) {
	now := time.Unix(1700000000, 0)
	baseState := json.RawMessage(`{"level":100,"experience":0,"attributes":{"[hp max]":1000}}`)

	until := now.Add(30 * time.Minute).Unix()
	updated, err := ApplyExpBuff(baseState, 2.0, until)
	if err != nil {
		t.Fatalf("ApplyExpBuff failed: %v", err)
	}

	svc := &ProgressionService{}
	role := storage.Character{ID: 48, AccountID: 42, State: updated}

	if got := svc.expMultiplier(context.Background(), role, now.Add(10*time.Minute), true); got != 3.0 {
		t.Fatalf("active expMultiplier = %v, want 3.0", got)
	}
	if got := svc.expMultiplier(context.Background(), role, now.Add(31*time.Minute), true); got != 1.0 {
		t.Fatalf("expired expMultiplier = %v, want 1.0", got)
	}
}
