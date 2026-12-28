package storage

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/db100"
)

const (
	friendsTable            = "us100_friends"
	blacklistTable          = "us100_blacklist"
	clubFriendsTable        = "us100_club_friends"
	clubFriendGroupsTable   = "us100_club_friend_groups"
	clubFriendRequestsTable = "us100_club_friend_requests"
	SocialListMaxEntries    = 100
)

var (
	ErrSocialDuplicate = errors.New("social entry already exists")
	ErrSocialFull      = errors.New("social list is full")
	ErrSocialNotFound  = errors.New("social entry not found")
)

type FriendEntry struct {
	CharID    int64  `json:"char_id,omitempty"`
	CharName  string `json:"char_name"`
	ServerID  byte   `json:"server_id"`
	Job       byte   `json:"job,omitempty"`
	GrowType  byte   `json:"grow_type,omitempty"`
	Level     byte   `json:"level,omitempty"`
	IsAI      bool   `json:"is_ai,omitempty"`
	AddedUnix int64  `json:"added_unix,omitempty"`
}

type BlacklistEntry struct {
	CharID    int64  `json:"char_id,omitempty"`
	CharName  string `json:"char_name"`
	ServerID  byte   `json:"server_id"`
	Job       byte   `json:"job,omitempty"`
	Level     byte   `json:"level,omitempty"`
	ClubName  string `json:"club_name,omitempty"`
	Memo      string `json:"memo,omitempty"`
	AddedUnix int64  `json:"added_unix,omitempty"`
}

type ClubFriendEntry struct {
	AccountID int64  `json:"account_id,omitempty"`
	CharID    int64  `json:"char_id,omitempty"`
	CharName  string `json:"char_name"`
	ClubName  string `json:"club_name,omitempty"`
	ServerID  byte   `json:"server_id"`
	Job       byte   `json:"job,omitempty"`
	GrowType  byte   `json:"grow_type,omitempty"`
	Level     byte   `json:"level,omitempty"`
	GroupID   byte   `json:"group_id,omitempty"`
	IsAI      bool   `json:"is_ai,omitempty"`
	Memo      string `json:"memo,omitempty"`
	AddedUnix int64  `json:"added_unix,omitempty"`
}

type ClubFriendGroupEntry struct {
	Order byte   `json:"order"`
	Name  string `json:"name,omitempty"`
}

type ClubFriendRequestEntry struct {
	Direction   byte   `json:"direction"` // 0=received, 1=sent
	AccountID   int64  `json:"account_id,omitempty"`
	CharID      int64  `json:"char_id,omitempty"`
	CharName    string `json:"char_name,omitempty"`
	ClubName    string `json:"club_name"`
	Message     string `json:"message,omitempty"`
	GroupID     byte   `json:"group_id,omitempty"`
	Memo        string `json:"memo,omitempty"`
	CreatedUnix int64  `json:"created_unix,omitempty"`
}

func socialKey(id int64) string { return strconv.FormatInt(id, 10) }

func (s *Store) ListFriends(ctx context.Context, charID int64) ([]FriendEntry, error) {
	if charID <= 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []FriendEntry
	if _, err := s.db.Get(friendsTable, socialKey(charID), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) AddFriend(ctx context.Context, charID int64, entry FriendEntry) ([]FriendEntry, error) {
	if charID <= 0 {
		return nil, ErrSocialNotFound
	}
	name := strings.TrimSpace(entry.CharName)
	if name == "" {
		return nil, ErrSocialNotFound
	}
	entry.CharName = name
	if entry.ServerID == 0 {
		entry.ServerID = 1
	}
	if entry.AddedUnix <= 0 {
		entry.AddedUnix = time.Now().Unix()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []FriendEntry
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(charID)
		var list []FriendEntry
		if _, err := tx.Get(friendsTable, key, &list); err != nil {
			return err
		}
		for _, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.CharName), name) {
				return ErrSocialDuplicate
			}
		}
		if len(list) >= SocialListMaxEntries {
			return ErrSocialFull
		}
		list = append(list, entry)
		if err := tx.Put(friendsTable, key, list); err != nil {
			return err
		}
		out = append([]FriendEntry(nil), list...)
		return nil
	})
	return out, err
}

func (s *Store) RemoveFriend(ctx context.Context, charID int64, targetName string) (FriendEntry, bool, error) {
	if charID <= 0 {
		return FriendEntry{}, false, nil
	}
	want := strings.TrimSpace(targetName)
	if want == "" {
		return FriendEntry{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return FriendEntry{}, false, err
	}
	var removed FriendEntry
	var found bool
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(charID)
		var list []FriendEntry
		if _, err := tx.Get(friendsTable, key, &list); err != nil {
			return err
		}
		idx := -1
		for i, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.CharName), want) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		removed = list[idx]
		found = true
		next := append(list[:idx], list[idx+1:]...)
		if len(next) == 0 {
			tx.Delete(friendsTable, key)
			return nil
		}
		return tx.Put(friendsTable, key, next)
	})
	return removed, found, err
}

// ListFriendOwnerCharIDs returns every character ID whose friend list contains targetName.
func (s *Store) ListFriendOwnerCharIDs(ctx context.Context, targetName string) ([]int64, error) {
	want := strings.TrimSpace(targetName)
	if want == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var owners []int64
	for _, k := range s.db.Keys(friendsTable) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var list []FriendEntry
		ok, err := s.db.Get(friendsTable, k, &list)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.CharName), want) {
				if id, perr := strconv.ParseInt(k, 10, 64); perr == nil && id > 0 {
					owners = append(owners, id)
				}
				break
			}
		}
	}
	return owners, nil
}

func (s *Store) ListBlacklist(ctx context.Context, charID int64) ([]BlacklistEntry, error) {
	if charID <= 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []BlacklistEntry
	if _, err := s.db.Get(blacklistTable, socialKey(charID), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) AddBlacklist(ctx context.Context, charID int64, entry BlacklistEntry) ([]BlacklistEntry, error) {
	if charID <= 0 {
		return nil, ErrSocialNotFound
	}
	name := strings.TrimSpace(entry.CharName)
	if name == "" {
		return nil, ErrSocialNotFound
	}
	entry.CharName = name
	if entry.ServerID == 0 {
		entry.ServerID = 1
	}
	if entry.AddedUnix <= 0 {
		entry.AddedUnix = time.Now().Unix()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []BlacklistEntry
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(charID)
		var list []BlacklistEntry
		if _, err := tx.Get(blacklistTable, key, &list); err != nil {
			return err
		}
		for i, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.CharName), name) {
				// Update existing memo/snapshot instead of duplicating.
				list[i].Memo = entry.Memo
				if entry.ClubName != "" {
					list[i].ClubName = entry.ClubName
				}
				if entry.Level > 0 {
					list[i].Level = entry.Level
				}
				if entry.Job > 0 {
					list[i].Job = entry.Job
				}
				if err := tx.Put(blacklistTable, key, list); err != nil {
					return err
				}
				out = append([]BlacklistEntry(nil), list...)
				return nil
			}
		}
		if len(list) >= SocialListMaxEntries {
			return ErrSocialFull
		}
		list = append(list, entry)
		if err := tx.Put(blacklistTable, key, list); err != nil {
			return err
		}
		out = append([]BlacklistEntry(nil), list...)
		return nil
	})
	return out, err
}

func (s *Store) RemoveBlacklist(ctx context.Context, charID int64, targetName string) (BlacklistEntry, bool, error) {
	if charID <= 0 {
		return BlacklistEntry{}, false, nil
	}
	want := strings.TrimSpace(targetName)
	if want == "" {
		return BlacklistEntry{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return BlacklistEntry{}, false, err
	}
	var removed BlacklistEntry
	var found bool
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(charID)
		var list []BlacklistEntry
		if _, err := tx.Get(blacklistTable, key, &list); err != nil {
			return err
		}
		idx := -1
		for i, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.CharName), want) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		removed = list[idx]
		found = true
		next := append(list[:idx], list[idx+1:]...)
		if len(next) == 0 {
			tx.Delete(blacklistTable, key)
			return nil
		}
		return tx.Put(blacklistTable, key, next)
	})
	return removed, found, err
}

func (s *Store) IsBlacklisted(ctx context.Context, ownerCharID int64, senderName string) bool {
	if ownerCharID <= 0 {
		return false
	}
	want := strings.TrimSpace(senderName)
	if want == "" {
		return false
	}
	list, err := s.ListBlacklist(ctx, ownerCharID)
	if err != nil {
		return false
	}
	for _, e := range list {
		if strings.EqualFold(strings.TrimSpace(e.CharName), want) {
			return true
		}
	}
	return false
}

func (s *Store) ListClubFriends(ctx context.Context, accountID int64) ([]ClubFriendEntry, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []ClubFriendEntry
	if _, err := s.db.Get(clubFriendsTable, socialKey(accountID), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) AddClubFriend(ctx context.Context, accountID int64, entry ClubFriendEntry) ([]ClubFriendEntry, error) {
	if accountID <= 0 {
		return nil, ErrSocialNotFound
	}
	name := strings.TrimSpace(entry.CharName)
	clubName := strings.TrimSpace(entry.ClubName)
	if name == "" && clubName == "" {
		return nil, ErrSocialNotFound
	}
	entry.CharName = name
	entry.ClubName = clubName
	if entry.ServerID == 0 {
		entry.ServerID = 1
	}
	if entry.AddedUnix <= 0 {
		entry.AddedUnix = time.Now().Unix()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []ClubFriendEntry
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(accountID)
		var list []ClubFriendEntry
		if _, err := tx.Get(clubFriendsTable, key, &list); err != nil {
			return err
		}
		for _, e := range list {
			if (clubName != "" && e.ClubName != "" && strings.EqualFold(strings.TrimSpace(e.ClubName), clubName)) ||
				(name != "" && e.CharName != "" && strings.EqualFold(strings.TrimSpace(e.CharName), name)) {
				return ErrSocialDuplicate
			}
		}
		if len(list) >= SocialListMaxEntries {
			return ErrSocialFull
		}
		list = append(list, entry)
		if err := tx.Put(clubFriendsTable, key, list); err != nil {
			return err
		}
		out = append([]ClubFriendEntry(nil), list...)
		return nil
	})
	return out, err
}

func (s *Store) RemoveClubFriend(ctx context.Context, accountID int64, targetName string) (bool, error) {
	if accountID <= 0 {
		return false, nil
	}
	want := strings.TrimSpace(targetName)
	if want == "" {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var found bool
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(accountID)
		var list []ClubFriendEntry
		if _, err := tx.Get(clubFriendsTable, key, &list); err != nil {
			return err
		}
		idx := -1
		for i, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.ClubName), want) ||
				strings.EqualFold(strings.TrimSpace(e.CharName), want) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		found = true
		next := append(list[:idx], list[idx+1:]...)
		if len(next) == 0 {
			tx.Delete(clubFriendsTable, key)
			return nil
		}
		return tx.Put(clubFriendsTable, key, next)
	})
	return found, err
}

func (s *Store) UpdateClubFriend(ctx context.Context, accountID int64, clubName string, groupID byte, memo string) (ClubFriendEntry, bool, error) {
	if accountID <= 0 {
		return ClubFriendEntry{}, false, nil
	}
	want := strings.TrimSpace(clubName)
	if want == "" {
		return ClubFriendEntry{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return ClubFriendEntry{}, false, err
	}
	var updated ClubFriendEntry
	var found bool
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(accountID)
		var list []ClubFriendEntry
		if _, err := tx.Get(clubFriendsTable, key, &list); err != nil {
			return err
		}
		for i, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.ClubName), want) ||
				strings.EqualFold(strings.TrimSpace(e.CharName), want) {
				list[i].GroupID = groupID
				list[i].Memo = memo
				updated = list[i]
				found = true
				return tx.Put(clubFriendsTable, key, list)
			}
		}
		return nil
	})
	return updated, found, err
}

func (s *Store) ListClubFriendOwnerAccountIDs(ctx context.Context, clubName string) ([]int64, error) {
	want := strings.TrimSpace(clubName)
	if want == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var owners []int64
	for _, k := range s.db.Keys(clubFriendsTable) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var list []ClubFriendEntry
		ok, err := s.db.Get(clubFriendsTable, k, &list)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, e := range list {
			if strings.EqualFold(strings.TrimSpace(e.ClubName), want) {
				if id, perr := strconv.ParseInt(k, 10, 64); perr == nil && id > 0 {
					owners = append(owners, id)
				}
				break
			}
		}
	}
	return owners, nil
}

func defaultClubFriendGroups() [4]ClubFriendGroupEntry {
	return [4]ClubFriendGroupEntry{
		{Order: 0},
		{Order: 1},
		{Order: 2},
		{Order: 3},
	}
}

func (s *Store) GetClubFriendGroups(ctx context.Context, accountID int64) ([4]ClubFriendGroupEntry, error) {
	def := defaultClubFriendGroups()
	if accountID <= 0 {
		return def, nil
	}
	if err := ctx.Err(); err != nil {
		return def, err
	}
	var stored [4]ClubFriendGroupEntry
	ok, err := s.db.Get(clubFriendGroupsTable, socialKey(accountID), &stored)
	if err != nil {
		return def, err
	}
	if !ok {
		return def, nil
	}
	return stored, nil
}

func (s *Store) SaveClubFriendGroups(ctx context.Context, accountID int64, groups [4]ClubFriendGroupEntry) error {
	if accountID <= 0 {
		return ErrSocialNotFound
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		return tx.Put(clubFriendGroupsTable, socialKey(accountID), groups)
	})
}

func (s *Store) ListClubFriendRequests(ctx context.Context, accountID int64) ([]ClubFriendRequestEntry, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []ClubFriendRequestEntry
	if _, err := s.db.Get(clubFriendRequestsTable, socialKey(accountID), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) UpsertClubFriendRequest(ctx context.Context, accountID int64, req ClubFriendRequestEntry) error {
	if accountID <= 0 {
		return ErrSocialNotFound
	}
	clubName := strings.TrimSpace(req.ClubName)
	if clubName == "" {
		return ErrSocialNotFound
	}
	req.ClubName = clubName
	if req.CreatedUnix <= 0 {
		req.CreatedUnix = time.Now().Unix()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(accountID)
		var list []ClubFriendRequestEntry
		if _, err := tx.Get(clubFriendRequestsTable, key, &list); err != nil {
			return err
		}
		for i, e := range list {
			if e.Direction == req.Direction && strings.EqualFold(strings.TrimSpace(e.ClubName), clubName) {
				list[i] = req
				return tx.Put(clubFriendRequestsTable, key, list)
			}
		}
		if len(list) >= SocialListMaxEntries {
			return ErrSocialFull
		}
		list = append(list, req)
		return tx.Put(clubFriendRequestsTable, key, list)
	})
}

func (s *Store) RemoveClubFriendRequest(ctx context.Context, accountID int64, direction byte, clubName string) (ClubFriendRequestEntry, bool, error) {
	if accountID <= 0 {
		return ClubFriendRequestEntry{}, false, nil
	}
	want := strings.TrimSpace(clubName)
	if want == "" {
		return ClubFriendRequestEntry{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return ClubFriendRequestEntry{}, false, err
	}
	var removed ClubFriendRequestEntry
	var found bool
	err := s.db.Mutate(func(tx *db100.Tx) error {
		key := socialKey(accountID)
		var list []ClubFriendRequestEntry
		if _, err := tx.Get(clubFriendRequestsTable, key, &list); err != nil {
			return err
		}
		idx := -1
		for i, e := range list {
			if e.Direction == direction && strings.EqualFold(strings.TrimSpace(e.ClubName), want) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		removed = list[idx]
		found = true
		next := append(list[:idx], list[idx+1:]...)
		if len(next) == 0 {
			tx.Delete(clubFriendRequestsTable, key)
			return nil
		}
		return tx.Put(clubFriendRequestsTable, key, next)
	})
	return removed, found, err
}
