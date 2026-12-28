package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestSocialStorageCRUDAndGuards(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(ctx, Config{DBPath: filepath.Join(dir, "social.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	// Friends add / duplicate / owner scan / remove
	if _, err := store.AddFriend(ctx, 10, FriendEntry{CharID: 20, CharName: "剑魂小哥", ServerID: 1, Job: 0, Level: 100}); err != nil {
		t.Fatalf("AddFriend: %v", err)
	}
	if _, err := store.AddFriend(ctx, 11, FriendEntry{CharID: 20, CharName: "剑魂小哥", ServerID: 1}); err != nil {
		t.Fatalf("AddFriend 11: %v", err)
	}
	if _, err := store.AddFriend(ctx, 10, FriendEntry{CharName: "剑魂小哥"}); !errors.Is(err, ErrSocialDuplicate) {
		t.Fatalf("expected ErrSocialDuplicate, got %v", err)
	}
	owners, err := store.ListFriendOwnerCharIDs(ctx, "剑魂小哥")
	if err != nil || len(owners) != 2 {
		t.Fatalf("ListFriendOwnerCharIDs = %v err=%v", owners, err)
	}
	friends, err := store.ListFriends(ctx, 10)
	if err != nil || len(friends) != 1 || friends[0].CharName != "剑魂小哥" {
		t.Fatalf("ListFriends = %+v err=%v", friends, err)
	}
	rm, ok, err := store.RemoveFriend(ctx, 10, "剑魂小哥")
	if err != nil || !ok || rm.CharName != "剑魂小哥" {
		t.Fatalf("RemoveFriend = %+v ok=%v err=%v", rm, ok, err)
	}
	if left, _ := store.ListFriends(ctx, 10); len(left) != 0 {
		t.Fatalf("expected empty friends after remove, got %+v", left)
	}

	// Capacity guard
	for i := 0; i < SocialListMaxEntries; i++ {
		if _, err := store.AddFriend(ctx, 99, FriendEntry{CharName: fmt.Sprintf("F%03d", i)}); err != nil {
			t.Fatalf("AddFriend %d: %v", i, err)
		}
	}
	if _, err := store.AddFriend(ctx, 99, FriendEntry{CharName: "Overflow"}); !errors.Is(err, ErrSocialFull) {
		t.Fatalf("expected ErrSocialFull, got %v", err)
	}

	// Blacklist add / update memo / IsBlacklisted / remove
	if _, err := store.AddBlacklist(ctx, 10, BlacklistEntry{CharName: "Spammer", ClubName: "BadClub", Memo: "广告"}); err != nil {
		t.Fatalf("AddBlacklist: %v", err)
	}
	if !store.IsBlacklisted(ctx, 10, "spammer") {
		t.Fatal("expected case-insensitive IsBlacklisted true")
	}
	if _, err := store.AddBlacklist(ctx, 10, BlacklistEntry{CharName: "spammer", Memo: "重复刷屏"}); err != nil {
		t.Fatalf("AddBlacklist update memo: %v", err)
	}
	bl, err := store.ListBlacklist(ctx, 10)
	if err != nil || len(bl) != 1 || bl[0].Memo != "重复刷屏" || bl[0].ClubName != "BadClub" {
		t.Fatalf("ListBlacklist = %+v err=%v", bl, err)
	}
	if _, ok, err := store.RemoveBlacklist(ctx, 10, "SPAMMER"); err != nil || !ok {
		t.Fatalf("RemoveBlacklist ok=%v err=%v", ok, err)
	}
	if store.IsBlacklisted(ctx, 10, "Spammer") {
		t.Fatal("expected IsBlacklisted false after remove")
	}

	// Account-shared Club Friends
	if _, err := store.AddClubFriend(ctx, 7, ClubFriendEntry{CharID: 30, CharName: "团友A", ClubName: "测试团"}); err != nil {
		t.Fatalf("AddClubFriend: %v", err)
	}
	if _, err := store.AddClubFriend(ctx, 7, ClubFriendEntry{CharName: "团友A"}); !errors.Is(err, ErrSocialDuplicate) {
		t.Fatalf("expected ErrSocialDuplicate for club friend, got %v", err)
	}
	cf, err := store.ListClubFriends(ctx, 7)
	if err != nil || len(cf) != 1 || cf[0].ClubName != "测试团" {
		t.Fatalf("ListClubFriends = %+v err=%v", cf, err)
	}
	if ok, err := store.RemoveClubFriend(ctx, 7, "团友A"); err != nil || !ok {
		t.Fatalf("RemoveClubFriend ok=%v err=%v", ok, err)
	}
}
