package storage

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
)

const (
	siroccoHardRuns       = "us224_sirocco_hard_runs"
	siroccoHardEncounters = "us224_sirocco_hard_encounters"
	siroccoHardReceipts   = "us224_sirocco_hard_clear_receipts"
	siroccoWeeklyOutbox   = "us224_sirocco_weekly_auction_outbox"
)

var (
	ErrSiroccoPolicy = errors.New("unverified Sirocco hard clear or weekly auction policy")
	ErrSiroccoMember = errors.New("not a member of this Sirocco raid or assigned party")
	ErrSiroccoPhase  = errors.New("Sirocco encounter does not match the active raid phase")
	ErrSiroccoReplay = errors.New("Sirocco receipt replay does not match the recorded event")
	ErrSiroccoPrize  = errors.New("weekly prize is not in the raid's frozen source catalog")
)

type SiroccoHardMember struct {
	Account   int64 `json:"account"`
	Character int64 `json:"character"`
	Party     byte  `json:"party"` // zero-based server-assigned party, not a client field
}

type SiroccoWeeklyNomination struct {
	Group    uint32 `json:"group"`
	Template uint32 `json:"template"`
}

type SiroccoWeeklyCandidate struct {
	Group uint32                `json:"group"`
	Item  catalog.RaidWeeklyLot `json:"item"`
}

// SiroccoHardSettlement is an outbox record for future auction creation,
// never an already opened auction, a paid receipt, or a grant to inventory.
type SiroccoHardSettlement struct {
	Run          string                  `json:"run"`
	Source       string                  `json:"source_sha256"`
	RaidScript   string                  `json:"raid_script_sha256"`
	WeeklyScript string                  `json:"weekly_script_sha256"`
	Roster       []SiroccoHardMember     `json:"roster"`
	FinalDungeon uint32                  `json:"final_dungeon"`
	FinalReceipt string                  `json:"final_receipt"`
	CommittedAt  string                  `json:"committed_at"`
	WeeklyLot    *SiroccoWeeklyCandidate `json:"weekly_lot,omitempty"`
}

// SiroccoHardResult describes the original result of one committed room
// receipt. NextPhase is 1 (gates), 2 (boss branch) or 3 (finished).
type SiroccoHardResult struct {
	NextPhase byte                   `json:"next_phase"`
	Final     *SiroccoHardSettlement `json:"final,omitempty"`
}

type siroccoHardRun struct {
	ID         string                        `json:"id"`
	Source     string                        `json:"source"`
	Hard       catalog.SiroccoHardClearRules `json:"clear_rules"`
	WeeklySHA  string                        `json:"weekly_sha"`
	Roster     []SiroccoHardMember           `json:"roster"`
	WeeklyPool []SiroccoWeeklyCandidate      `json:"weekly_pool"`
	Phase      byte                          `json:"phase"`
	Cleared    map[uint32]bool               `json:"cleared"`
}

// SiroccoHardEncounter is assigned by the future server raid coordinator. No
// packet handler may derive its run, party or dungeon from a player's fields.
type SiroccoHardEncounter struct {
	Run     string `json:"run"`
	ID      string `json:"id"`
	Dungeon uint32 `json:"dungeon"`
	Party   byte   `json:"party"`
}

type siroccoHardEncounterRow struct {
	Entry   SiroccoHardEncounter     `json:"entry"`
	Phase   byte                     `json:"phase"`
	Receipt string                   `json:"receipt,omitempty"`
	Prize   *SiroccoWeeklyNomination `json:"prize,omitempty"`
	Result  SiroccoHardResult        `json:"result"`
}

func siroccoID(s string, n int) bool {
	if len(s) != n*2 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func prepareSiroccoRun(id string, audit catalog.RaidAuctionAudit, roster []SiroccoHardMember) (r siroccoHardRun, err error) {
	h, w := audit.SiroccoHard, audit.SirocoWeekly
	if !siroccoID(id, 16) || !siroccoID(audit.Source.Checksum, 32) ||
		h.Script.Path != "etc/raid/siroco/siroco.etc" || !siroccoID(h.Script.SHA256, 32) ||
		w.Script.Path != "etc/raid/siroco/sirocoweeklybidding.etc" || !siroccoID(w.Script.SHA256, 32) ||
		len(h.PhaseOneAll) != 3 || len(h.PhaseTwoAny) != 3 || h.MemberLimit == 0 || h.MemberLimit > 16 ||
		h.HardPartyLimit == 0 || h.HardPartyLimit > 4 ||
		len(w.Count) != 1 || w.Count[0].HardSelector != 0 || len(w.Groups) == 0 || len(w.Groups) > 32 {
		return r, ErrSiroccoPolicy
	}
	// Only 0/1 weekly lots are supported. Do not infer the week or who
	// qualifies, and do not apply the unverified base award rate table.
	hasCount := map[uint32]bool{}
	for _, pair := range w.Count[0].Pairs {
		if pair[0] > 1 || pair[1] == 0 || hasCount[pair[0]] {
			return r, ErrSiroccoPolicy
		}
		hasCount[pair[0]] = true
	}
	if !hasCount[0] || !hasCount[1] {
		return r, ErrSiroccoPolicy
	}
	seenStage := make(map[uint32]bool)
	for _, list := range [][]uint32{h.PhaseOneAll, h.PhaseTwoAny} {
		for _, dungeon := range list {
			if dungeon == 0 || seenStage[dungeon] {
				return r, ErrSiroccoPolicy
			}
			seenStage[dungeon] = true
		}
	}
	if len(roster) == 0 || len(roster) > int(h.MemberLimit) {
		return r, ErrSiroccoMember
	}
	roster = append([]SiroccoHardMember(nil), roster...)
	sort.Slice(roster, func(i, j int) bool { return roster[i].Character < roster[j].Character })
	for i, member := range roster {
		if member.Account <= 0 || member.Character <= 0 || uint32(member.Party) >= h.HardPartyLimit ||
			(i > 0 && roster[i-1].Character == member.Character) {
			return r, ErrSiroccoMember
		}
	}
	seenGroup := make(map[uint32]bool)
	seenLot := make(map[uint32]bool)
	for _, g := range w.Groups {
		if g.ID == 0 || len(g.Rows) == 0 || len(g.Rows) > 128 || seenGroup[g.ID] {
			return r, ErrSiroccoPolicy
		}
		seenGroup[g.ID] = true
		for _, lot := range g.Rows {
			if lot.ID == 0 || lot.Path == "" || seenLot[lot.ID] {
				return r, ErrSiroccoPolicy
			}
			seenLot[lot.ID] = true
			r.WeeklyPool = append(r.WeeklyPool, SiroccoWeeklyCandidate{Group: g.ID, Item: lot})
		}
	}
	h.PhaseOneAll = append([]uint32(nil), h.PhaseOneAll...)
	h.PhaseTwoAny = append([]uint32(nil), h.PhaseTwoAny...)
	r.ID, r.Source, r.Hard, r.WeeklySHA, r.Roster, r.Phase = id, audit.Source.Checksum, h, w.Script.SHA256, roster, 1
	return
}

func assertSiroccoLive(tx *db100.Tx, r siroccoHardRun, a, id int64, party int) error {
	for _, m := range r.Roster {
		if m.Account != a || m.Character != id || (party >= 0 && int(m.Party) != party) {
			continue
		}
		row, ok, err := charRowTx(tx, a, id, true)
		if err != nil {
			return err
		}
		if !ok || row.ConfigVersion != r.Source {
			return ErrSiroccoMember
		}
		return nil
	}
	return ErrSiroccoMember
}

// RegisterSiroccoHardRaid freezes the roster and source model at an
// authoritative raid start. This internal API is deliberately not a gateway
// route; there is no verified native lobby/start producer in this build.
func (s *Store) RegisterSiroccoHardRaid(ctx context.Context, id string, audit catalog.RaidAuctionAudit, roster []SiroccoHardMember) error {
	r, err := prepareSiroccoRun(id, audit, roster)
	if err != nil {
		return err
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var old siroccoHardRun
		if ok, err := tx.Get(siroccoHardRuns, id, &old); err != nil {
			return err
		} else if ok {
			if old.Source != r.Source || old.WeeklySHA != r.WeeklySHA || !reflect.DeepEqual(old.Hard, r.Hard) ||
				!reflect.DeepEqual(old.Roster, r.Roster) || !reflect.DeepEqual(old.WeeklyPool, r.WeeklyPool) {
				return ErrSiroccoReplay
			}
			return nil
		}
		for _, m := range r.Roster {
			if err := assertSiroccoLive(tx, r, m.Account, m.Character, int(m.Party)); err != nil {
				return err
			}
		}
		return tx.Put(siroccoHardRuns, id, r)
	})
}

func (r siroccoHardRun) permits(dungeon uint32) bool {
	var allowed []uint32
	switch r.Phase {
	case 1:
		if r.Cleared[dungeon] {
			return false
		}
		allowed = r.Hard.PhaseOneAll
	case 2:
		allowed = r.Hard.PhaseTwoAny
	}
	for _, id := range allowed {
		if id == dungeon {
			return true
		}
	}
	return false
}

func loadSiroccoRaid(tx *db100.Tx, id string) (r siroccoHardRun, err error) {
	found, err := tx.Get(siroccoHardRuns, id, &r)
	if err == nil && (!found || r.ID != id) {
		err = ErrSiroccoPhase
	}
	return
}

// RegisterSiroccoHardEncounter reserves the server-owned room run ID for a
// rostered party. The producer must enforce the source's other fight and room
// prerequisites before admission (for example shared HP and sealed rooms).
func (s *Store) RegisterSiroccoHardEncounter(ctx context.Context, entry SiroccoHardEncounter, account, character int64) error {
	if !siroccoID(entry.ID, 16) || !siroccoID(entry.Run, 16) {
		return ErrSiroccoPhase
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := loadSiroccoRaid(tx, entry.Run)
		if err != nil {
			return err
		}
		if err := assertSiroccoLive(tx, r, account, character, int(entry.Party)); err != nil {
			return err
		}
		var old siroccoHardEncounterRow
		if ok, err := tx.Get(siroccoHardEncounters, entry.ID, &old); err != nil {
			return err
		} else if ok {
			if old.Entry != entry {
				return ErrSiroccoReplay
			}
			return nil
		}
		if !r.permits(entry.Dungeon) {
			return ErrSiroccoPhase
		}
		return tx.Put(siroccoHardEncounters, entry.ID, siroccoHardEncounterRow{Entry: entry, Phase: r.Phase})
	})
}

// CommitSiroccoHardClear consumes one already-authoritative combat clear
// identified by a server receipt. This validates canonical binding,
// roster/source/phase and replay invariants, not combat itself. Never call it
// directly from CMD16/34/117/1901, an activity counter, or a raw client flag.
// A nil nomination is an explicit no-weekly-lot final outcome.
func (s *Store) CommitSiroccoHardClear(ctx context.Context, entry SiroccoHardEncounter, account, character int64, receipt string, weekly *SiroccoWeeklyNomination) (result SiroccoHardResult, err error) {
	if !siroccoID(entry.ID, 16) || !siroccoID(entry.Run, 16) || !siroccoID(receipt, 16) {
		return result, ErrSiroccoPhase
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := loadSiroccoRaid(tx, entry.Run)
		if err != nil {
			return err
		}
		if err := assertSiroccoLive(tx, r, account, character, int(entry.Party)); err != nil {
			return err
		}
		var e siroccoHardEncounterRow
		if ok, err := tx.Get(siroccoHardEncounters, entry.ID, &e); err != nil {
			return err
		} else if !ok || e.Entry != entry {
			return ErrSiroccoPhase
		} else if e.Receipt != "" {
			if e.Receipt != receipt || !reflect.DeepEqual(e.Prize, weekly) {
				return ErrSiroccoReplay
			}
			result = e.Result
			return nil
		}
		if exists, err := tx.Get(siroccoHardReceipts, receipt, nil); err != nil {
			return err
		} else if exists {
			return ErrSiroccoReplay
		}
		if e.Phase != r.Phase || !r.permits(entry.Dungeon) {
			return ErrSiroccoPhase
		}
		if r.Phase == 1 {
			if weekly != nil {
				return ErrSiroccoPrize
			}
			if r.Cleared == nil {
				r.Cleared = make(map[uint32]bool)
			}
			r.Cleared[entry.Dungeon] = true
			if len(r.Cleared) == len(r.Hard.PhaseOneAll) {
				r.Phase = 2
			}
		} else {
			// Recheck roster ownership and source before the terminal event
			// is published. Never produce an unclaimable nominee.
			for _, m := range r.Roster {
				if err := assertSiroccoLive(tx, r, m.Account, m.Character, int(m.Party)); err != nil {
					return err
				}
			}
			final := &SiroccoHardSettlement{Run: r.ID, Source: r.Source, RaidScript: r.Hard.Script.SHA256,
				WeeklyScript: r.WeeklySHA, Roster: r.Roster, FinalDungeon: entry.Dungeon,
				FinalReceipt: receipt, CommittedAt: nowStamp()}
			if weekly != nil {
				for _, c := range r.WeeklyPool {
					if c.Group == weekly.Group && c.Item.ID == weekly.Template {
						candidate := c
						final.WeeklyLot = &candidate
						break
					}
				}
				if final.WeeklyLot == nil {
					return ErrSiroccoPrize
				}
			}
			if exists, err := tx.Get(siroccoWeeklyOutbox, r.ID, nil); err != nil {
				return err
			} else if exists {
				return ErrSiroccoReplay
			}
			if err := tx.Put(siroccoWeeklyOutbox, r.ID, final); err != nil {
				return err
			}
			r.Phase = 3
			result.Final = final
		}
		result.NextPhase = r.Phase
		e.Result, e.Receipt, e.Prize = result, receipt, weekly
		if err := tx.Put(siroccoHardRuns, r.ID, r); err != nil {
			return err
		}
		if err := tx.Put(siroccoHardEncounters, e.Entry.ID, e); err != nil {
			return err
		}
		return tx.Put(siroccoHardReceipts, receipt, entry.ID)
	})
	if err != nil {
		return SiroccoHardResult{}, err
	}
	return result, nil
}

// SiroccoHardSettlementFor returns the participant-scoped durable handoff.
// Absent before the proof-of-clear transaction finishes (including after a
// rolled-back nomination). It does not authorize bidding by itself.
func (s *Store) SiroccoHardSettlementFor(ctx context.Context, id string, account, character int64) (out SiroccoHardSettlement, err error) {
	if !siroccoID(id, 16) {
		return out, ErrSiroccoPhase
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := loadSiroccoRaid(tx, id)
		if err != nil {
			return err
		}
		if err := assertSiroccoLive(tx, r, account, character, -1); err != nil {
			return err
		}
		if r.Phase != 3 {
			return ErrNoRows
		}
		if ok, err := tx.Get(siroccoWeeklyOutbox, id, &out); err != nil {
			return err
		} else if !ok || out.Run != id {
			return fmt.Errorf("missing Sirocco hard outbox: %w", ErrNoRows)
		}
		return nil
	})
	return
}
