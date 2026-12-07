package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

type pixelOpenTrial struct {
	source      string
	window      events.SummerAttendancePolicy
	fatigue     catalog.LegacyPixelRules
	medicine    catalog.PixelMedicineRules
	gear        catalog.PixelStarterEquipment
	town        catalog.PixelTownBootstrap
	combat      catalog.PixelStarterCombat
	mission     catalog.PixelKillMission
	missionMail *catalog.PixelKillMissionReward
	encounters  *catalog.PixelEncounterCatalog
	material    catalog.PixelGoblinMaterial
	potion      catalog.ScriptRecord
	koHold      time.Duration
}

func (w *worldSession) pixelTrialDay(now time.Time) string {
	if w != nil && w.wisdom != nil && w.wisdom.pixelOpen != nil && w.wisdom.pixelOpen.missionMail != nil {
		// The original Arcade Legend Online clock resets at 09:00 UTC,
		// not at the ordinary character's configured reset.
		return now.UTC().Add(-9 * time.Hour).Format(time.DateOnly)
	}
	return w.activityDay(now)
}

func loadPixelOpenTrial(path, clientDigest, source string, window events.SummerAttendancePolicy) (*pixelOpenTrial, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxProof = 8 << 20 // the authored 617 map includes all typed spawn/area records
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > maxProof {
		return nil, fmt.Errorf("invalid Pixel open proof size")
	}
	var rec struct {
		Client, Source                  string
		Town                            catalog.PixelTownSources
		Event, Index, Starter, Medicine catalog.ScriptRecord
	}
	d := json.NewDecoder(io.LimitReader(f, maxProof+1))
	d.DisallowUnknownFields()
	if err := d.Decode(&rec); err != nil {
		return nil, fmt.Errorf("invalid Pixel open proof: %w", err)
	}
	if d.Decode(new(any)) != io.EOF || rec.Client != clientDigest ||
		rec.Source != source || len(source) != 64 || len(clientDigest) != 64 ||
		rec.Medicine.SHA256 != "6b82d6d5d9fe2bad3a5e74e17b7705d64dbdf57aa6dbe411c1c90989a2ad9499" {
		return nil, fmt.Errorf("unmatched Pixel cold-trial client, source or medicine")
	}
	gear, err := catalog.ParsePixelStarterEquipment(rec.Event, rec.Index, rec.Starter)
	if err != nil {
		return nil, err
	}
	medicine, err := catalog.ParsePixelMedicineRules(rec.Event, rec.Index, rec.Medicine)
	if err != nil {
		return nil, err
	}
	town, err := catalog.ParsePixelTownBootstrap(rec.Town)
	if err != nil {
		return nil, err
	}
	combat, err := catalog.ParsePixelStarterCombat(rec.Town.Environment, rec.Town.Avatar, rec.Starter)
	if err != nil {
		return nil, err
	}
	r, err := catalog.ParseLegacyPixel(rec.Event)
	if err != nil || !events.ValidPixelFatigueRules(r) || !gear.Matches(r) {
		return nil, fmt.Errorf("unmatched Pixel trial default/economy rules: %v", err)
	}
	mission, err := catalog.ParsePixelKillMission(rec.Event)
	if err != nil {
		return nil, err
	}
	hold, err := catalog.ParsePixelStarterKOHold(rec.Event)
	if err != nil || hold != storage.PixelWorldStarterKOHold {
		return nil, fmt.Errorf("617 revive-time source does not match the starter policy")
	}
	return &pixelOpenTrial{source: source, window: window, fatigue: r, medicine: medicine, gear: gear, town: town, combat: combat, mission: mission, koHold: hold}, nil
}

func (w *worldSession) pixelTrialScope(now time.Time) (storage.PixelFatigueOwner, bool) {
	if w == nil || !w.legacyBatchPreview || w.wisdom == nil || !w.wisdom.combinedClient || w.wisdom.pixelOpen == nil || w.characters == nil ||
		w.characters.Store == nil || w.loot == nil || w.inTutorial || w.activeDungeon != nil || w.selectingDungeon ||
		w.account <= 0 || w.role.AccountID != w.account || w.role.ID == 0 || w.role.WireID == 0 {
		return storage.PixelFatigueOwner{}, false
	}
	p := w.wisdom.pixelOpen
	start, _, active := p.window.ActiveWindow(now)
	if !active || w.role.ConfigVersion != p.source || w.loot.Catalog.Source.Checksum != p.source {
		return storage.PixelFatigueOwner{}, false
	}
	return storage.PixelFatigueOwner{Account: w.account, Role: w.role.ID, Source: p.source, Season: events.SummerSeasonKey(start)}, true
}

// pixelIntroQuestID (0x309f = 12447, n_quest/event/2021_bitandlegend/2021_bitandlegend.qst)
// is checked by DFO.exe CUIEventLegendOfBits::Open (0x14047515a..0x140475189)
// via QuestTable::FindQuest(12447) and UserQuestState::IsQuestCleared(12447)
// before HUD button 251 can open the Event 617 window.
const pixelIntroQuestID uint32 = 12447

func (w *worldSession) appendPixelIntroQuestDone(done []uint32, now time.Time) []uint32 {
	if _, ok := w.pixelTrialScope(now); !ok {
		return done
	}
	if slices.Contains(done, pixelIntroQuestID) {
		return done
	}
	return append(done, pixelIntroQuestID)
}

// Prepare the owner-bound starter view before listing the HUD item. A corrupt
// or wrong-role existing entitlement must not be advertised or overwritten.
func (w *worldSession) pixelTrialAdvertised(now time.Time) bool {
	who, ok := w.pixelTrialScope(now)
	if !ok {
		return false
	}
	if w.pixelOpenView.who == who && w.pixelOpenView.coldTrial {
		return true
	}
	p, store, day := w.wisdom.pixelOpen, w.characters.Store, w.pixelTrialDay(now)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, _, err := resumePixelColdTrial(ctx, store, who, p.fatigue, p.medicine, p.gear, p.town, p.combat, day, now)
	if err != nil {
		// The storage transaction rejects a second starter record, a pre-existing
		// fatigue record, mismatched role, and a failed snapshot projection.
		v, _, err = bootstrapPixelColdTrial(ctx, store, who, p.fatigue, p.medicine, p.gear, p.town, p.combat, day, now)
	}
	if err != nil {
		return false
	}
	if p.encounters != nil {
		v, err = v.withKillMission(p.mission)
		if err != nil {
			return false
		}
	}
	v.material = p.material
	w.pixelWorldFight, w.pixelOpenedDay = nil, ""
	w.pixelOpenView = v
	return true
}

func (w *worldSession) pixelTrialInitPackets(now time.Time) []outboundPacket {
	who, ok := w.pixelTrialScope(now)
	if !ok || w.pixelOpenView.who != who || !w.pixelOpenView.coldTrial {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := w.pixelOpenView.prime(ctx, w.characters.Store, who, w.pixelTrialDay(now), now)
	if err != nil {
		return nil
	}
	return []outboundPacket{status}
}

func (w *worldSession) handlePixelOpenTrial(ctx context.Context, cmd uint16, p []byte, now time.Time) ([]outboundPacket, error) {
	refuse := []outboundPacket{{"event_617_trial_refused", 1, cmd, protocol.EventCommandRefused(cmd, 2, protocol.EventIDPixelWarrior)}}
	who, ok := w.pixelTrialScope(now)
	a, err := protocol.DecodePixelUIAction(p)
	if !ok || w.pixelOpenView.who != who || !w.pixelOpenView.coldTrial || err != nil || cmd != protocol.CmdEventQuery {
		return refuse, nil
	}
	day := w.pixelTrialDay(now)
	switch a.Action {
	case protocol.PixelRefreshAction:
		out, err := w.pixelOpenView.query(ctx, w.characters.Store, who, day, "", now, cmd, p)
		if err != nil {
			return nil, err
		}
		if w.pixelOpenedDay != day {
			w.pixelWorldFight = nil
		}
		w.pixelOpenedDay = day
		return out, nil
	case protocol.PixelMonsterReport:
		if w.wisdom.pixelOpen.encounters == nil || w.pixelOpenedDay != day {
			return refuse, nil
		}
		if w.pixelWorldFight != nil {
			if w.pixelWorldFight.store != w.characters.Store {
				return refuse, nil
			}
			out, _, err := w.pixelWorldFight.report(ctx, who, day, now, cmd, p)
			if err != nil {
				return refuse, nil
			}
			return out, nil
		}
		if w.pixelNativeSelfTap == nil {
			return refuse, nil
		}
		monster, err := protocol.DecodePixelMonsterReport(cmd, p)
		if err != nil {
			return refuse, nil
		}
		roster := *w.wisdom.pixelOpen.encounters
		ko, markConsumed, ok := w.pixelNativeSelfTap.claimRecentEnemyKO(who, day, monster, roster, now)
		if !ok {
			return refuse, nil
		}
		var status outboundPacket
		prepare := func(next storage.PixelCandidateView, _ bool) error {
			var err error
			status, err = w.pixelOpenView.project(next, now)
			return err
		}
		if ko.MaterialObserved && monster == catalog.PixelGoblinTemplate && w.pixelOpenView.material != (catalog.PixelGoblinMaterial{}) {
			_, _, err = w.characters.Store.PreparePixelWorldMaterialEncounter(ctx, who, day, w.pixelOpenView.fatigue,
				roster, ko.Spawn, ko.Key, ko.Started, ko.KOAt, now, w.pixelOpenView.material, prepare)
		} else {
			_, _, err = w.characters.Store.PreparePixelWorldEncounter(ctx, who, day, w.pixelOpenView.fatigue,
				roster, ko.Spawn, ko.Key, ko.Started, ko.KOAt, now, prepare)
		}
		if err != nil {
			return refuse, nil
		}
		markConsumed()
		return []outboundPacket{status, {"event_617_native_monster_report_ack", 1, cmd, protocol.PixelMonsterReportACK()}}, nil
	case protocol.PixelPlayerKOReport:
		if w.pixelOpenedDay != day {
			return refuse, nil
		}
		if w.pixelWorldFight == nil {
			if !w.pixelNativeSelfTap.recentKO(who, day, now) {
				return refuse, nil
			}
			// This is the original local player reporting their own KO,
			// corroborated by a sampled transition on the same image. The
			// ACK does not schedule a revive or mutate reward/storage state.
			return []outboundPacket{{"event_617_native_self_ko_ack", 1, cmd, protocol.PixelPlayerKOACK()}}, nil
		}
		if w.pixelWorldFight.store != w.characters.Store {
			return refuse, nil
		}
		if err := w.pixelWorldFight.confirmPlayerKO(ctx, who, day, now); err != nil {
			return refuse, nil
		}
		return []outboundPacket{{"event_617_confirmed_player_ko", 1, cmd, protocol.PixelPlayerKOACK()}}, nil
	default:
		return refuse, nil
	}
}
