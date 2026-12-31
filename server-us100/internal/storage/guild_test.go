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
	// AI seed guild cannot be deleted
	if err := st2.DeleteGuild(ctx, 1); !errors.Is(err, ErrGuildProtected) {
		t.Fatalf("DeleteGuild AI expected ErrGuildProtected, got %v", err)
	}

	// Legacy English AI guild migration preserves real player members & mutable fund
	legacy, _, _ := st2.GetGuild(ctx, 1)
	legacy.Name = "AradVanguard"
	legacy.PromoteMsg = "Active PvE guild | Lv.25 | Auto-join open"
	legacy.Fund = 9999999
	legacy.CreateUnix = 0
	legacy.Members = append(legacy.Members, GuildMember{CharID: 77, AccountID: 7, Name: "RealPlayer", Level: 100, Grade: 3})
	if err := st2.SaveGuild(ctx, legacy); err != nil {
		t.Fatalf("SaveGuild legacy: %v", err)
	}
	if err := st2.EnsureDefaultAIGuilds(ctx); err != nil {
		t.Fatalf("EnsureDefaultAIGuilds migrate: %v", err)
	}
	migrated, ok, _ := st2.GetGuild(ctx, 1)
	if !ok || migrated.Name != "阿拉德先锋" || migrated.MasterName() != "先锋雷克斯" || migrated.Fund != 9999999 || migrated.CreateUnix == 0 {
		t.Fatalf("legacy AI guild migration mismatch: %+v", migrated)
	}
	if _, m := migrated.FindMember(77); m == nil || m.Name != "RealPlayer" {
		t.Fatalf("real player member lost during migration: %+v", migrated.Members)
	}

	// Equipment JSON preserved in cargo push/pop, Account guild details deduplicated, board posts persisted
	g2, err := st2.CreateGuild(ctx, GuildMember{CharID: 20, AccountID: 9, Name: "Smith", Level: 100}, "ForgeGuild", "")
	if err != nil {
		t.Fatalf("CreateGuild ForgeGuild: %v", err)
	}
	eqRaw := []byte(`{"slot":10,"template":100100,"upgrade":12,"durability":35}`)
	g2, eqSlot, err := st2.GuildCargoPushItem(ctx, g2.ID, "Smith", 100100, 1, 0, eqRaw)
	if err != nil || eqSlot != 0 {
		t.Fatalf("GuildCargoPushItem equip: slot=%d err=%v", eqSlot, err)
	}
	// Same template equipment must NOT stack into slot 0
	g2, eqSlot2, err := st2.GuildCargoPushItem(ctx, g2.ID, "Smith", 100100, 1, 0, eqRaw)
	if err != nil || eqSlot2 == eqSlot {
		t.Fatalf("GuildCargoPushItem equip must not stack: slot1=%d slot2=%d err=%v", eqSlot, eqSlot2, err)
	}
	_, poppedEq, err := st2.GuildCargoPop(ctx, g2.ID, "Smith", eqSlot, 1)
	if err != nil || string(poppedEq.EquipJSON) != string(eqRaw) {
		t.Fatalf("GuildCargoPop equip mismatch: got=%s err=%v", string(poppedEq.EquipJSON), err)
	}
	gs, cs := st2.ListAccountGuildDetails(ctx, 9)
	if len(gs) != 1 || len(cs) != 1 || cs[0].GuildID != g2.ID {
		t.Fatalf("ListAccountGuildDetails mismatch: gs=%d cs=%+v", len(gs), cs)
	}
	g2, post, err := st2.AddGuildBoardPost(ctx, g2.ID, "Smith", "Notice", "Hello")
	if err != nil || post.ID != 1 || len(g2.BoardPosts) != 1 {
		t.Fatalf("AddGuildBoardPost failed: post=%+v err=%v", post, err)
	}
	if _, delOK, err := st2.DeleteGuildBoardPost(ctx, g2.ID, post.ID, "Other", false); err == nil || delOK {
		t.Fatalf("DeleteGuildBoardPost non-author non-officer must fail")
	}
	g2, delOK, err := st2.DeleteGuildBoardPost(ctx, g2.ID, post.ID, "Smith", false)
	if err != nil || !delOK || len(g2.BoardPosts) != 0 {
		t.Fatalf("DeleteGuildBoardPost author failed: delOK=%v err=%v", delOK, err)
	}
}
