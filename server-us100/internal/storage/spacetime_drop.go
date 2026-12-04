package storage

import (
	"context"
	"encoding/hex"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const spacetimeTerminalDropTable = "us224_spacetime_candidate_terminal_drops"

type SpacetimeTerminalDrop struct {
	DungeonID, Room, Fixture uint32
	Stage                    uint8
	Award                    events.SpacetimeDropAward
}

// RecordSpacetimeTerminalDrop ties the selected reward, including an empty
// result, to the same owned admission used for ticket/energy/fatigue debit.
// The gateway supplies completed terminal evidence and chooses the award.
func (s *Store) RecordSpacetimeTerminalDrop(ctx context.Context, account, actor int64, version, season, run string,
	rules catalog.LegacySpacetimeRules, terminal SpacetimeTerminalDrop,
	choose func() (events.SpacetimeDropAward, error),
) (out SpacetimeTerminalDrop, err error) {
	key, err := spacetimeProgressKey(account, actor, season)
	runID, e1 := hex.DecodeString(run)
	src, e2 := hex.DecodeString(version)
	band := spacetimeMode(rules, terminal.DungeonID)
	if err != nil || e1 != nil || e2 != nil || len(runID) != 16 || len(src) != 32 || band == "" ||
		terminal.DungeonID == catalog.SpacetimeFinalDungeon || terminal.Room == 0 || terminal.Fixture == 0 || choose == nil ||
		terminal.Award != (events.SpacetimeDropAward{}) {
		return out, fmt.Errorf("invalid Spacetime terminal drop scope")
	}
	table, err := events.BuildSpacetimeTerminalTable(rules, terminal.DungeonID)
	if err != nil {
		return out, err
	}
	receipt := key + "/" + run
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		role, found, e := charRowTx(tx, account, actor, true)
		if e != nil {
			return e
		}
		if !found || role.ConfigVersion != version {
			return fmt.Errorf("Spacetime drop owner/source mismatch")
		}
		var paid SpacetimeMutation
		found, e = tx.Get(spacetimeCandidateReceipts, key+"/"+band+"/"+run, &paid)
		if e != nil {
			return e
		}
		if !found || paid.Kind != band || paid.RunID != run || paid.DungeonID != terminal.DungeonID || paid.Stage != terminal.Stage {
			return fmt.Errorf("Spacetime terminal drop requires this paid run")
		}
		found, e = tx.Get(spacetimeTerminalDropTable, receipt, &out)
		if e != nil {
			return e
		}
		if found {
			identity := out
			identity.Award = events.SpacetimeDropAward{}
			if identity != terminal || !table.Allows(out.Award) {
				return fmt.Errorf("Spacetime terminal drop receipt conflicts with scene")
			}
			return nil
		}
		out = terminal
		out.Award, e = choose()
		if e != nil {
			return e
		}
		if !table.Allows(out.Award) {
			return fmt.Errorf("invalid Spacetime terminal award")
		}
		return tx.Put(spacetimeTerminalDropTable, receipt, out)
	})
	if err != nil {
		return SpacetimeTerminalDrop{}, err
	}
	return out, nil
}
