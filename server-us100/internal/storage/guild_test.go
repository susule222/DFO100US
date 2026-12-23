package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestGuildStorageLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{DBPath: filepath.Join(dir, "test.db"), SkipSeed: true}
	ctx := context.Background()

	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.EnsureDefaultAIGuilds(ctx); err != nil {
		t.Fatalf("EnsureDefaultAIGuilds: %v", err)
	}
	if err := st.EnsureDefaultAIGuilds(ctx); err != nil {
		t.Fatalf("EnsureDefaultAIGuilds idempotent: %v", err)
	}
	guilds := st.ListGuilds(ctx)
	if len(guilds) != 4 {
		t.Fatalf("expected 4 AI guilds, got %d", len(guilds))
	}

	// Create custom guild & reject duplicate
	g, err := st.CreateGuild(ctx, GuildMember{CharID: 10, AccountID: 1, Name: "Hero", Level: 100}, "MyGuild", "Recruiting")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	if g.ID <= uint32(guildMinCustomID) {
		t.Fatalf("expected custom guild ID > %d, got %d", guildMinCustomID, g.ID)
	}
	if _, err := st.CreateGuild(ctx, GuildMember{CharID: 11, AccountID: 2, Name: "Alt", Level: 80}, "myguild", ""); !errors.Is(err, ErrGuildNameExists) {
		t.Fatalf("expected ErrGuildNameExists, got %v", err)
	}

	// Dungeon reward + auto level-up
	g, m, ok, err := st.AddGuildDungeonReward(ctx, 10, 100, 1250, 15)
	if err != nil || !ok || g.Level != 2 || m.Coins != 25 {
		t.Fatalf("AddGuildDungeonReward got lv=%d coins=%d ok=%v err=%v", g.Level, m.Coins, ok, err)
	}

	// Cargo push / move / upgrade / pop
	g, slot, err := st.GuildCargoPush(ctx, g.ID, "Hero", 3037, 25, 0)
	if err != nil || slot != 0 || len(g.Cargo) != 1 {
		t.Fatalf("GuildCargoPush: slot=%d len=%d err=%v", slot, len(g.Cargo), err)
	}
	g, err = st.GuildCargoMove(ctx, g.ID, "Hero", 0, 3)
	if err != nil || g.Cargo[0].Slot != 3 {
		t.Fatalf("GuildCargoMove: err=%v cargo=%+v", err, g.Cargo)
	}
	g, err = st.GuildCargoUpgrade(ctx, g.ID, "Hero")
	if err != nil || g.CargoCapacity != 16 {
		t.Fatalf("GuildCargoUpgrade: cap=%d err=%v", g.CargoCapacity, err)
	}
	g, popped, err := st.GuildCargoPop(ctx, g.ID, "Hero", 3, 10)
	if err != nil || popped.Amount != 10 || g.Cargo[0].Amount != 15 {
		t.Fatalf("GuildCargoPop: popped=%+v cargo=%+v err=%v", popped, g.Cargo, err)
	}

	// Reopen DB and verify persistence
	st.Close()
	st2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()
	got, gotM, ok, err := st2.GetGuildByChar(ctx, 10)
	if err != nil || !ok || got.Name != "MyGuild" || got.Level != 2 || got.CargoCapacity != 16 || gotM.Coins != 25 {
		t.Fatalf("reopened guild mismatch: ok=%v err=%v g=%+v m=%+v", ok, err, got, gotM)
	}

	// Leave guild -> empty non-AI guild deleted
	if _, _, deleted, err := st2.LeaveGuild(ctx, got.ID, 10); err != nil || !deleted {
		t.Fatalf("LeaveGuild expected delete=true err=%v deleted=%v", err, deleted)
	}
	if _, ok, _ := st2.GetGuild(ctx, got.ID); ok {
		t.Fatalf("expected custom guild deleted after last member left")
	}

	// Join AI guild, then leave -> AI guild remains intact
	if _, err := st2.JoinGuild(ctx, 1, GuildMember{CharID: 10, AccountID: 1, Name: "Hero", Level: 100}); err != nil {
		t.Fatalf("JoinGuild AI: %v", err)
	}
	if _, _, deleted, err := st2.LeaveGuild(ctx, 1, 10); err != nil || deleted {
		t.Fatalf("LeaveGuild AI: deleted=%v err=%v", deleted, err)
	}
}
