package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const spacetimeQuestTable = "us224_spacetime_candidate_account_quest"

type SpacetimeQuestOp uint8

const (
	SpacetimeQuestRead SpacetimeQuestOp = iota
	SpacetimeQuestAccept
	SpacetimeQuestMeet
	SpacetimeQuestHandIn
	SpacetimeQuestAbandon
)

type SpacetimeQuestRequest struct {
	Op    SpacetimeQuestOp
	Quest uint16
	NPC   uint32 // trusted by caller only after checking the actor's NPC/map
	Stage uint8
}

func spacetimeQuestKey(account, character int64, season, version string) (string, error) {
	if _, err := spacetimeProgressKey(account, character, season); err != nil || len(version) != 64 {
		return "", fmt.Errorf("invalid Spacetime quest scope")
	}
	if _, err := hex.DecodeString(version); err != nil {
		return "", fmt.Errorf("invalid Spacetime quest source digest")
	}
	return fmt.Sprintf("%d/%s/%s", account, season, version), nil
}

func readSpacetimeQuestTx(tx *db100.Tx, account, character int64, season, version string) (events.SpacetimeQuestState, string, error) {
	var st events.SpacetimeQuestState
	key, err := spacetimeQuestKey(account, character, season, version)
	if err != nil {
		return st, "", err
	}
	_, err = tx.Get(spacetimeQuestTable, key, &st)
	if err == nil && (st.Intro > events.SpacetimeQuestCompleted || st.Finale > events.SpacetimeQuestCompleted || (st.AuraOpened && st.Finale != events.SpacetimeQuestCompleted) ||
		(st.Finale != events.SpacetimeQuestNotAccepted && st.Intro != events.SpacetimeQuestCompleted)) {
		err = fmt.Errorf("invalid persisted Spacetime quest stages")
	}
	return st, key, err
}

// OpenSpacetimeAuraBox consumes the season's finished account entitlement
// together with the real source box and the receiving character's avatar bag.
// Because the box is account-bound the same account may open it on an alt.
func (s *Store) OpenSpacetimeAuraBox(ctx context.Context, account, character int64, version, season string,
	open func(Character) (json.RawMessage, error),
) (role Character, err error) {
	if open == nil {
		return role, fmt.Errorf("Spacetime open callback missing")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, found, e := charRowTx(tx, account, character, true)
		if e != nil {
			return e
		}
		if !found || row.ConfigVersion != version {
			return fmt.Errorf("Spacetime box character/source mismatch")
		}
		q, key, e := readSpacetimeQuestTx(tx, account, character, season, version)
		if e != nil {
			return e
		}
		if q.Finale != events.SpacetimeQuestCompleted || q.AuraOpened {
			return fmt.Errorf("Spacetime finale box is not an unused reward for this account")
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		row.State, e = open(role)
		if e != nil {
			return e
		}
		if !json.Valid(row.State) {
			return fmt.Errorf("invalid Spacetime aura reward bag")
		}
		if e = tx.Put("characters", idKey(character), row); e != nil {
			return e
		}
		q.AuraOpened = true
		if e = tx.Put(spacetimeQuestTable, key, q); e != nil {
			return e
		}
		role.State = row.State
		return nil
	})
	if err != nil {
		return Character{}, err
	}
	return role, nil
}

// MutateSpacetimeQuest keeps shared quest stages separate from character
// story progress. Hand-in updates the stage and the claiming role's rewards
// in one durable mutation. Caller supplies the verified source award writer;
// it cannot mark ready or skip the paid final story receipt.
func (s *Store) MutateSpacetimeQuest(ctx context.Context, account, character int64, version, season string,
	rules catalog.LegacySpacetimeRules, op SpacetimeQuestRequest, grant func(Character, uint16) (json.RawMessage, error),
) (st events.SpacetimeQuestState, role Character, changed bool, err error) {
	progressKey, err := spacetimeProgressKey(account, character, season)
	if err != nil || op.Op > SpacetimeQuestAbandon || (op.Op != SpacetimeQuestRead &&
		(op.Quest != catalog.SpacetimeIntroQuestID && op.Quest != catalog.SpacetimeFinalQuestID || op.NPC != catalog.SpacetimeTravelerNPC)) {
		return st, role, false, fmt.Errorf("invalid Spacetime quest request")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, ok, e := charRowTx(tx, account, character, true)
		if e != nil {
			return e
		}
		if !ok || row.ConfigVersion != version {
			return fmt.Errorf("Spacetime quest character or source mismatch")
		}
		var key string
		st, key, e = readSpacetimeQuestTx(tx, account, character, season, version)
		if e != nil || op.Op == SpacetimeQuestRead {
			return e
		}
		switch op.Op {
		case SpacetimeQuestAccept:
			var p events.SpacetimeProgress
			if _, e = tx.Get(spacetimeCandidateProgress, progressKey, &p); e != nil {
				return e
			}
			changed, e = st.Accept(op.Quest, p, rules, op.Stage)
		case SpacetimeQuestMeet:
			changed, e = st.MeetTraveler(op.Quest, op.NPC)
		case SpacetimeQuestAbandon:
			if op.Quest != catalog.SpacetimeIntroQuestID || st.Intro != events.SpacetimeQuestActive && st.Intro != events.SpacetimeQuestReady ||
				st.Finale != events.SpacetimeQuestNotAccepted {
				return fmt.Errorf("Spacetime quest cannot be abandoned")
			}
			changed, st.Intro = true, events.SpacetimeQuestNotAccepted
		case SpacetimeQuestHandIn:
			if grant == nil {
				return fmt.Errorf("Spacetime quest reward writer unavailable")
			}
			if e = st.Finish(op.Quest); e != nil {
				return e
			}
			role, e = row.character()
			if e != nil {
				return e
			}
			row.State, e = grant(role, op.Quest)
			if e != nil {
				return e
			}
			if !json.Valid(row.State) {
				return fmt.Errorf("invalid Spacetime quest reward state")
			}
			if e = tx.Put("characters", idKey(character), row); e != nil {
				return e
			}
			role.State, changed = row.State, true
		}
		if e != nil || !changed {
			return e
		}
		return tx.Put(spacetimeQuestTable, key, st)
	})
	if err != nil {
		return events.SpacetimeQuestState{}, Character{}, false, err
	}
	return
}
