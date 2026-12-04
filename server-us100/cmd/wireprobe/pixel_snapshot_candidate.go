package main

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// pixelActivityReplay is a trusted candidate view of one role, source and
// season. It can prime a client-shaped NOTI before the window requests its
// refresh, but cannot manufacture the original town/gear initializer.
type pixelActivityReplay struct {
	who       storage.PixelFatigueOwner
	fatigue   catalog.LegacyPixelRules
	medicine  catalog.PixelMedicineRules
	base      protocol.PixelSnapshot
	weapons   catalog.PixelWeaponReplay
	mission   catalog.PixelKillMission
	material  catalog.PixelGoblinMaterial
	claim     catalog.PixelMissionClaimFixture
	townView  bool
	coldTrial bool
}

func newPixelActivityReplay(who storage.PixelFatigueOwner, fatigue catalog.LegacyPixelRules,
	medicine catalog.PixelMedicineRules, base []byte,
) (pixelActivityReplay, error) {
	s, err := protocol.DecodePixelSnapshot(base)
	if err != nil || !s.OpenRefreshEnabled() || s.Progress().Level == 0 || s.Progress().Level > protocol.PixelLevelCap ||
		!events.ValidPixelFatigueRules(fatigue) || !medicine.MatchesStock() || who.Account <= 0 || who.Role <= 0 {
		return pixelActivityReplay{}, fmt.Errorf("invalid trusted Pixel open base or rule scope")
	}
	if _, _, err := (events.PixelFatigue{}).LevelProgress(fatigue); err != nil {
		return pixelActivityReplay{}, err
	}
	fatigue.LevelXP = append([]uint32(nil), fatigue.LevelXP...)
	return pixelActivityReplay{who: who, fatigue: fatigue, medicine: medicine, base: s}, nil
}

func (v pixelActivityReplay) withWeaponReplay(c catalog.PixelWeaponReplay) pixelActivityReplay {
	v.weapons = c
	return v
}

// bootstrapPixelColdTrial does not accept a caller-chosen snapshot. It
// commits the archived first-entry loadout against the documented empty
// client fields in the separately configured isolated preview. This is
// not a full retail initializer.
func bootstrapPixelColdTrial(ctx context.Context, store *storage.Store, who storage.PixelFatigueOwner,
	fatigue catalog.LegacyPixelRules, medicine catalog.PixelMedicineRules, gear catalog.PixelStarterEquipment,
	town catalog.PixelTownBootstrap, combat catalog.PixelStarterCombat, day string, now time.Time,
) (pixelActivityReplay, outboundPacket, error) {
	if now.IsZero() {
		return pixelActivityReplay{}, outboundPacket{}, fmt.Errorf("missing Pixel cold-trial clock")
	}
	v, err := newPixelColdTrialView(who, fatigue, medicine, town, combat)
	if err != nil {
		return pixelActivityReplay{}, outboundPacket{}, err
	}
	v, out, err := v.firstEntry(ctx, store, who, gear, town, day, now)
	if err != nil {
		return pixelActivityReplay{}, outboundPacket{}, err
	}
	v.coldTrial = true
	return v, out, nil
}

func newPixelColdTrialView(who storage.PixelFatigueOwner, fatigue catalog.LegacyPixelRules, medicine catalog.PixelMedicineRules,
	town catalog.PixelTownBootstrap, combat catalog.PixelStarterCombat,
) (pixelActivityReplay, error) {
	spawn, ok := town.Spawn()
	if _, _, _, verified := combat.Parameters(); !verified || !ok || spawn.Avatar != 0 {
		return pixelActivityReplay{}, fmt.Errorf("missing paired Pixel cold-start source")
	}
	s := protocol.PixelColdStartTrial()
	body := s.Encode()
	return newPixelActivityReplay(who, fatigue, medicine, body[:])
}

// resumePixelColdTrial reconstructs the same immutable base after a cold
// runner restart, but only with the already-committed source town binding.
// It reads saved values on top; it does not rerun the first-entry grant.
func resumePixelColdTrial(ctx context.Context, store *storage.Store, who storage.PixelFatigueOwner,
	fatigue catalog.LegacyPixelRules, medicine catalog.PixelMedicineRules, gear catalog.PixelStarterEquipment,
	town catalog.PixelTownBootstrap, combat catalog.PixelStarterCombat, day string, now time.Time,
) (pixelActivityReplay, outboundPacket, error) {
	if store == nil || !gear.Matches(fatigue) || now.IsZero() {
		return pixelActivityReplay{}, outboundPacket{}, fmt.Errorf("invalid persisted Pixel cold-trial scope")
	}
	v, err := newPixelColdTrialView(who, fatigue, medicine, town, combat)
	if err != nil {
		return pixelActivityReplay{}, outboundPacket{}, err
	}
	slot, equip := gear.Assignment()
	if err := v.base.SetFirstEntryLoadout(fatigue.DefaultGold, protocol.PixelSnapshotStack{Item: equip, Amount: 1},
		protocol.PixelSnapshotStack{Item: medicine.LocalItem}, slot, equip); err != nil {
		return pixelActivityReplay{}, outboundPacket{}, err
	}
	_, out, err := v.resumeFirstTown(ctx, store, who, town, day, now)
	if err != nil {
		return pixelActivityReplay{}, outboundPacket{}, err
	}
	v.townView, v.coldTrial = true, true
	return v, out, nil
}

// withKillMission enables exactly one authored UI numerator for this
// isolated view. It does not seed mission state or enable claims.
func (v pixelActivityReplay) withKillMission(m catalog.PixelKillMission) (pixelActivityReplay, error) {
	if _, _, valid := m.Objective(); !valid {
		return pixelActivityReplay{}, fmt.Errorf("Pixel kill mission source was not verified")
	}
	if err := v.base.ValidateTownRecords(); err != nil {
		return pixelActivityReplay{}, err
	}
	v.mission = m
	v.townView = true
	return v, nil
}

// seedWeaponReplay trusts only the validated isolated scene base already
// attached to this role, not the client's selection message. Subsequent
// refreshes read the persisted selection and never re-seed from this base.
func (v pixelActivityReplay) seedWeaponReplay(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner, day string) error {
	if store == nil || active != v.who {
		return fmt.Errorf("Pixel weapon seed has no matching actor")
	}
	var owned [3]bool
	for _, row := range v.base.Stacks() {
		if _, ok := v.weapons.Level(row.Item); ok {
			index := row.Item - 1001
			if row.Amount == 0 || owned[index] {
				return fmt.Errorf("ambiguous trusted Pixel weapon stack")
			}
			owned[index] = true
		}
	}
	s := v.base
	start := s.Equipment()[0]
	if err := s.SetCandidateWeapon(start); err != nil {
		return err
	}
	return store.SeedPixelCandidateWeapon(ctx, active, v.fatigue, v.weapons, day, owned, start)
}

// firstEntry projects only the known stock loadout onto a supplied native
// base. It is intentionally not called by prime, query or any live route.
// The returned replay carries those bytes into subsequent isolated refreshes.
func (v pixelActivityReplay) firstEntry(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	gear catalog.PixelStarterEquipment, town catalog.PixelTownBootstrap, day string, now time.Time,
) (pixelActivityReplay, outboundPacket, error) {
	spawn, ok := town.Spawn()
	if store == nil || active != v.who || !gear.Matches(v.fatigue) || !ok || v.base.AvatarTemplate() != spawn.Avatar {
		return pixelActivityReplay{}, outboundPacket{}, fmt.Errorf("Pixel first-entry view does not match the role, town or source gear")
	}
	v.townView = true
	var n outboundPacket
	err := store.PreparePixelFirstEntry(ctx, active, day, v.fatigue, town,
		func(entry storage.PixelFirstEntry, state storage.PixelCandidateView) (err error) {
			if entry.Spawn != spawn || entry.OwnerRole != active.Role {
				return fmt.Errorf("staged Pixel town differs from the bound actor")
			}
			starter := protocol.PixelSnapshotStack{Item: uint16(entry.Starter[0]), Amount: uint16(entry.Starter[1])}
			// Keep an existing daily medicine stack as-is. Without a trusted
			// combat state, neither create a stack nor initialize its timer.
			medicine := protocol.PixelSnapshotStack{Item: v.medicine.LocalItem}
			for _, stack := range v.base.Stacks() {
				if stack.Item == medicine.Item {
					medicine.Amount = stack.Amount
				}
			}
			slot, item := gear.Assignment()
			if entry.Slot != uint32(slot) || entry.Equip != uint32(item) {
				return fmt.Errorf("staged Pixel equipment differs from original source")
			}
			if err := v.base.SetFirstEntryLoadout(entry.Gold, starter, medicine, slot, item); err != nil {
				return err
			}
			n, err = v.project(state, now)
			return err
		})
	if err != nil {
		return pixelActivityReplay{}, outboundPacket{}, err
	}
	return v, n, nil
}

// resumeFirstTown recovers the source spawn metadata and an ordinary
// NOTI2157 refresh from an already-authorized active base. It does not
// repopulate an absent snapshot or send a guessed teleport packet.
func (v pixelActivityReplay) resumeFirstTown(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	town catalog.PixelTownBootstrap, day string, now time.Time,
) (catalog.PixelTownSpawn, outboundPacket, error) {
	if store == nil || active != v.who {
		return catalog.PixelTownSpawn{}, outboundPacket{}, fmt.Errorf("Pixel town view has no matching actor")
	}
	spawn, err := store.ReadPixelFirstTown(ctx, active, town)
	if err != nil {
		return catalog.PixelTownSpawn{}, outboundPacket{}, err
	}
	if v.base.AvatarTemplate() != spawn.Avatar {
		return catalog.PixelTownSpawn{}, outboundPacket{}, fmt.Errorf("Pixel town view has no matching native template")
	}
	v.townView = true
	p, err := v.prime(ctx, store, active, day, now)
	if err != nil {
		return catalog.PixelTownSpawn{}, outboundPacket{}, err
	}
	return spawn, p, nil
}

func (v pixelActivityReplay) project(st storage.PixelCandidateView, now time.Time) (outboundPacket, error) {
	s := v.base
	if v.townView {
		if err := s.ValidateTownRecords(); err != nil {
			return outboundPacket{}, err
		}
	}
	if index, goal, valid := v.mission.Objective(); valid {
		if err := s.ProjectMissionProgress(protocol.PixelLimitedMission, index, uint16(min(st.EncounterKills, uint32(goal)))); err != nil {
			return outboundPacket{}, err
		}
		if _, paired := v.claim.RecordID(); paired && st.HasKillReward {
			if st.EncounterKills < uint32(goal) {
				return outboundPacket{}, fmt.Errorf("Pixel reward mark conflicts with encounter progress")
			}
			if err := s.MarkCandidateKillReward(); err != nil {
				return outboundPacket{}, err
			}
		}
	}
	level, xp, err := st.Fatigue.LevelProgress(v.fatigue)
	if err != nil {
		return outboundPacket{}, err
	}
	if err := s.SetProgress(protocol.PixelSnapshotProgress{Level: level, EXP: xp, Fatigue: uint32(st.Fatigue.Left)}); err != nil {
		return outboundPacket{}, err
	}
	if st.HasWeapon {
		if err := s.SetCandidateWeapon(st.Weapon); err != nil {
			return outboundPacket{}, err
		}
	}
	if st.HasMaterialWallet {
		if err := s.SetCandidateMaterialWallet(st.MaterialWallet.Gold, st.MaterialWallet.Bought); err != nil {
			return outboundPacket{}, err
		}
	}
	if _, _, _, paired := v.material.Stack(); paired && st.GoblinMaterial > 0 {
		if err := s.SetCandidateGoblinMaterial(st.GoblinMaterial); err != nil {
			return outboundPacket{}, err
		}
	}
	out := s.Encode()
	if st.HasMedicine {
		out, err = projectPixelMedicineCandidate(out[:], v.medicine, st.Medicine, now)
		if err != nil {
			return outboundPacket{}, err
		}
	}
	return outboundPacket{"event_617_candidate_activity_view", 0, protocol.NotiPixelSnapshot, out[:]}, nil
}

// prime yields only the trusted snapshot (no invented unsolicited CMD ACK).
// The caller owns the schedule and the current authenticated role.
func (v pixelActivityReplay) prime(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	day string, now time.Time,
) (outboundPacket, error) {
	if store == nil || active != v.who {
		return outboundPacket{}, fmt.Errorf("Pixel open view does not match the current role")
	}
	state, err := store.ReadPixelCandidateView(ctx, active, day, v.fatigue)
	if err != nil {
		return outboundPacket{}, err
	}
	return v.project(state, now)
}

// query supplies the isolated preview refresh. Equipment and the medicine
// paths remain replay-only; the non-idempotent heal callback is emitted only
// on the new commit.
func (v pixelActivityReplay) query(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	day, operation string, now time.Time, cmd uint16, request []byte,
) ([]outboundPacket, error) {
	if store == nil || active != v.who || cmd != protocol.CmdEventQuery {
		return nil, fmt.Errorf("Pixel query has no matching active replay view")
	}
	a, err := protocol.DecodePixelUIAction(request)
	if err != nil {
		return nil, err
	}
	if a.Action == protocol.PixelRefreshAction {
		status, err := v.prime(ctx, store, active, day, now)
		if err != nil {
			return nil, err
		}
		ack, err := protocol.PixelQueryACK(a.Action, 0)
		if err != nil {
			return nil, err
		}
		return []outboundPacket{status, {"event_617_candidate_refresh_ack", 1, cmd, ack}}, nil
	}
	if a.Action == protocol.PixelEquipmentAction {
		intent, err := protocol.DecodePixelEquipmentRequest(cmd, request)
		if err != nil || intent.Slot != 0 {
			return nil, fmt.Errorf("unsupported Pixel candidate equipment slot")
		}
		var status outboundPacket
		err = store.PreparePixelCandidateWeapon(ctx, active, v.fatigue, v.weapons, day, operation, intent.LocalItem,
			func(view storage.PixelCandidateView) (err error) {
				status, err = v.project(view, now)
				return err
			})
		if err != nil {
			return nil, err
		}
		return []outboundPacket{status, {"event_617_candidate_weapon_ack", 1, cmd, protocol.PixelEquipmentACK()}}, nil
	}

	intent, err := protocol.DecodePixelMedicineRequest(cmd, request)
	if err != nil {
		return nil, err
	}
	var plan []outboundPacket
	_, err = store.ApplyPixelBattleMedicineWithView(ctx, active, v.fatigue, v.medicine, day, operation, intent.Refill, intent.LocalItem, now,
		func(next storage.PixelCandidateView, applied bool) error {
			status, err := v.project(next, now)
			if err != nil {
				return err
			}
			plan = []outboundPacket{status}
			if applied && !intent.Refill {
				ack, err := protocol.PixelQueryACK(a.Action, intent.LocalItem)
				if err != nil {
					return err
				}
				plan = append(plan, outboundPacket{"event_617_candidate_medicine_delta", 1, cmd, ack})
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// projectPixelRefresh is an offline candidate adapter for CMD681 [617,10].
// It is not a dispatcher and has no flag allowing real clients to use it.
// A caller supplies a base; this cannot originate an initializer. No known
// matching initializer capture is available yet. The replay's base is a
// synthetic sentinel frame, not a game-ready snapshot.
func projectPixelRefresh(ctx context.Context, store *storage.Store, who storage.PixelFatigueOwner, day string,
	rules catalog.LegacyPixelRules, body, base []byte,
) (outboundPacket, error) {
	act, err := protocol.DecodePixelUIAction(body)
	if err != nil || act.Action != protocol.PixelRefreshAction || store == nil {
		return outboundPacket{}, fmt.Errorf("invalid Pixel Warrior refresh request")
	}
	snapshot, err := protocol.DecodePixelSnapshot(base)
	if err != nil || !snapshot.OpenRefreshEnabled() {
		return outboundPacket{}, fmt.Errorf("missing active Pixel Warrior snapshot base")
	}
	if _, _, err := (events.PixelFatigue{}).LevelProgress(rules); err != nil {
		return outboundPacket{}, err // validate before rolling the saved day
	}
	st, err := store.ReadPixelFatigue(ctx, who, day, rules)
	if err != nil {
		return outboundPacket{}, err
	}
	lv, xp, err := st.LevelProgress(rules)
	if err != nil {
		return outboundPacket{}, err
	}
	if err := snapshot.SetProgress(protocol.PixelSnapshotProgress{Level: lv, EXP: xp, Fatigue: uint32(st.Left)}); err != nil {
		return outboundPacket{}, err
	}
	out := snapshot.Encode()
	return outboundPacket{"event_617_candidate_refresh", 0, protocol.NotiPixelSnapshot, out[:]}, nil
}
