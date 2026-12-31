package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type skillSession struct {
	nonce       [16]byte
	initialized bool
}

func darkKnightComboPacket(cs *character.Service, role storage.Character) (outboundPacket, bool) {
	if cs == nil || role.Profession != character.DarkKnightProfession {
		return outboundPacket{}, false
	}
	body, err := cs.EntryDarkKnightCombos(role, true)
	if err != nil || len(body) == 0 {
		return outboundPacket{}, false
	}
	return outboundPacket{"dark_knight_combos_restored", 0, protocol.NotiDarkKnightComboInfo, body}, true
}

func appendDarkKnightCombos(plan []outboundPacket, cs *character.Service, role storage.Character) []outboundPacket {
	if pkt, ok := darkKnightComboPacket(cs, role); ok {
		return append(plan, pkt)
	}
	return plan
}

// canEmitPvPSkillBinary reports whether it is safe to send NOTI 1222.
// DFO.exe NOTI 1222 (0x142658fe0) calls InitPvPSkillMgr (0x142659d00), which
// deletes pvp_sm without updating player->skillMgr; in Town 10 Area 4,
// SwitchToPvP (0x14265b330) has bound player->skillMgr == pvp_sm, so
// re-sending NOTI 1222 in Area 4 would leave a dangling pointer.
func (w *worldSession) canEmitPvPSkillBinary() bool {
	return w == nil || w.state.Position.Town != 10 || w.state.Position.Area != 4
}

func appendPvPSkillSyncPackets(plan []outboundPacket, w *worldSession, cs *character.Service, role storage.Character, protoName string) ([]outboundPacket, error) {
	if cs == nil || role.ID == 0 {
		return plan, nil
	}
	if w.canEmitPvPSkillBinary() {
		binBody, err := cs.EntryPvPSkillsBinary(role)
		if err != nil {
			return plan, err
		}
		if len(binBody) > 0 {
			plan = append(plan, outboundPacket{"pvp_skill_binary_restored", 0, protocol.NotiPvPSkillBinary, binBody})
		}
	}
	restore, err := cs.EntryPvPSkills(role)
	if err != nil {
		return plan, err
	}
	if len(restore) > 0 {
		plan = append(plan, outboundPacket{protoName, 0, protocol.NotiPvPSkillProto, restore})
	}
	return appendPvPDarkKnightCombos(plan, cs, role), nil
}

// appendSyncedSkillPackets emits PvP skill packets (NOTI 1222 when safe + NOTI 1223
// + DK combos) while in an Arena session, or PvE NOTI 19 + DK combos otherwise.
func (w *worldSession) appendSyncedSkillPackets(plan []outboundPacket, role storage.Character, pveName, pvpName string) []outboundPacket {
	if w == nil || w.characters == nil || role.ID == 0 {
		return plan
	}
	if w.isArenaSession() {
		if next, err := appendPvPSkillSyncPackets(plan, w, w.characters, role, pvpName); err == nil {
			return next
		}
		return plan
	}
	if skillsBody, err := w.characters.EntrySkills(role); err == nil {
		plan = append(plan, outboundPacket{pveName, 0, 19, skillsBody})
		plan = appendDarkKnightCombos(plan, w.characters, role)
	}
	return plan
}

// appendPvPDarkKnightCombos emits both NOTI 433 (active CSkillManager) and
// NOTI 1224 (PvPSkillMgr) for Dark Knight roles so combos stay synchronized
// across Arena lobby (Town 10 Area 1) and match/room contexts.
func appendPvPDarkKnightCombos(plan []outboundPacket, cs *character.Service, role storage.Character) []outboundPacket {
	if cs == nil || role.Profession != character.DarkKnightProfession {
		return plan
	}
	body, err := cs.EntryPvPDarkKnightCombos(role, true)
	if err != nil || len(body) == 0 {
		return plan
	}
	return append(plan,
		outboundPacket{"pvp_dark_knight_combos_active", 0, protocol.NotiDarkKnightComboInfo, body},
		outboundPacket{"pvp_dark_knight_combos_restored", 0, protocol.NotiPvPSkillCommands, body},
	)
}

func (s *skillSession) handle(cs *character.Service, w *worldSession, id uint16, p, raw []byte) ([]outboundPacket, error) {
	if cs == nil || w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("skill request requires owned selected character")
	}
	if !s.initialized {
		if _, e := rand.Read(s.nonce[:]); e != nil {
			return nil, e
		}
		s.initialized = true
	}
	h := sha256.Sum256(raw)
	key := fmt.Sprintf("skill:%x:%x", s.nonce, h)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var spByLevel map[uint16]uint16
	if w.progression != nil {
		spByLevel = w.progression.Catalog.SkillPoints
	}
	var saved storage.Character
	var applied bool
	var body []byte
	var refreshPalette bool
	var ackOnly bool
	var isPvPMutation bool
	var e error
	switch id {
	case 331:
		var r protocol.SkillCommands
		r, e = protocol.DecodeSkillCommands(p)
		if e == nil {
			if w.isArenaSession() {
				isPvPMutation = true
				saved, applied, e = cs.SavePvPSkillCommandsTree(ctx, w.role, key, 0, r)
			} else {
				saved, applied, e = cs.SaveSkillCommands(ctx, w.role, key, r)
			}
		}
		body = []byte{1} // native ACK applies the pending edits; no echoed rows
	case 28:
		var r protocol.SkillMove
		r, e = protocol.DecodeSkillMove(p)
		if e == nil {
			if w.isArenaSession() || r.Mode != 0 {
				isPvPMutation = true
				if r.Selected {
					r.Tree = 0
					r.Selected = false
				}
				saved, applied, e = cs.MovePvPSkill(ctx, w.role, key, r)
			} else {
				saved, applied, e = cs.MoveSkill(ctx, w.role, key, r)
			}
		}
		if e == nil {
			if r.Selected {
				var st character.State
				if json.Unmarshal(saved.State, &st) == nil && st.SkillStyleExpanded && st.ActiveSkillTree == 1 {
					r.Tree = 1
				}
			}
			body = protocol.SkillMoveSuccess(r)
			// The book also contains projected rank-zero slots. Refresh their
			// positions after transferring a learned skill across the bar edge.
			// In Arena, always emit NOTI 1223 so both CSkillManager and PvPSkillMgr stay in sync.
			refreshPalette = isPvPMutation || (r.From < 14) != (r.To < 14)
		}
	case 29:
		var r protocol.SkillPurchase
		r, e = protocol.DecodeSkillPurchase(p)
		if e == nil {
			if r.Mode == 3 || w.isArenaSession() {
				isPvPMutation = true
				if r.Selected {
					r.Tree = 0
					r.Selected = false
				}
				saved, applied, e = cs.LearnPvP(ctx, w.role, key, r)
				if e == nil {
					body, e = cs.LearningResponsePvP(saved, r)
				}
			} else {
				saved, applied, e = cs.Learn(ctx, w.role, key, r)
				if e == nil {
					body, e = cs.LearningResponse(saved, r)
					ackOnly = e == nil && applied && cs.AshenFirstRankAckOnly(saved, r)
				}
			}
		}
	case protocol.CmdDarkKnightComboSave:
		r, err := protocol.DecodeDarkKnightComboSave(p)
		if err != nil {
			return nil, err
		}
		if w.isArenaSession() || r.Mode != 0 {
			if r.Selected {
				r.Tree = 0
				r.Selected = false
			}
			saved, _, err = cs.SavePvPDarkKnightCombos(ctx, w.role, key, r)
			if err != nil {
				return nil, err
			}
			w.role = saved
			// DFO.exe has no ACK handler for CMD 500; sync PvP combo tables via NOTI 433 + NOTI 1224.
			return appendPvPDarkKnightCombos(nil, cs, saved), nil
		}
		saved, _, err = cs.SaveDarkKnightCombos(ctx, w.role, key, r)
		if err != nil {
			return nil, err
		}
		w.role = saved
		// DFO.exe has no ACK handler for CMD 500 (NOTI 500 is unrelated).
		return nil, nil
	case protocol.CmdDarkKnightComboClear:
		r, err := protocol.DecodeDarkKnightComboClear(p)
		if err != nil {
			return nil, err
		}
		if w.isArenaSession() || r.Mode != 0 {
			if r.Selected {
				r.Tree = 0
				r.Selected = false
			}
			saved, _, err = cs.ClearPvPDarkKnightCombos(ctx, w.role, key, r)
			if err != nil {
				return nil, err
			}
			w.role = saved
			plan := []outboundPacket{{"dark_knight_combo_clear_ack", 1, protocol.CmdDarkKnightComboClear, protocol.DarkKnightComboClearAck()}}
			return appendPvPDarkKnightCombos(plan, cs, saved), nil
		}
		saved, _, err = cs.ClearDarkKnightCombos(ctx, w.role, key, r)
		if err != nil {
			return nil, err
		}
		w.role = saved
		return []outboundPacket{{"dark_knight_combo_clear_ack", 1, protocol.CmdDarkKnightComboClear, protocol.DarkKnightComboClearAck()}}, nil
	case protocol.CmdSkillTreeSwitch:
		if w.isArenaSession() {
			// Match DFO.exe SwitchSkillTree (0x143d3f101..0x143d3f133): Arena uses Tree 0 only.
			return []outboundPacket{{"skill_tree_switch_refused", 1, protocol.CmdSkillTreeSwitch, protocol.SkillTreeSwitchRefusal(protocol.SkillTreeSwitchErrNotAllowed)}}, nil
		}
		curTree, err := protocol.DecodeSkillTreeSwitch(p)
		if err != nil {
			return []outboundPacket{{"skill_tree_switch_refused", 1, protocol.CmdSkillTreeSwitch, protocol.SkillTreeSwitchRefusal(protocol.SkillTreeSwitchErrGeneric)}}, nil
		}
		var newTree byte
		saved, newTree, _, err = cs.SwitchSkillTree(ctx, w.role, key, curTree)
		if err != nil {
			code := protocol.SkillTreeSwitchErrGeneric
			if errors.Is(err, character.ErrSkillStyleNotExpanded) {
				code = protocol.SkillTreeSwitchErrNotAllowed
			}
			return []outboundPacket{{"skill_tree_switch_refused", 1, protocol.CmdSkillTreeSwitch, protocol.SkillTreeSwitchRefusal(code)}}, nil
		}
		w.role = saved
		return []outboundPacket{{"skill_tree_switch_ack", 1, protocol.CmdSkillTreeSwitch, protocol.SkillTreeSwitchSuccess(newTree)}}, nil
	case protocol.CmdSkillInit:
		var tree, mode byte
		tree, mode, e = protocol.DecodeSkillInit(p)
		autoAllocate := (mode & 1) != 0
		isPvP := (mode & 2) != 0
		if e == nil {
			if isPvP || w.isArenaSession() {
				isPvPMutation = true
				saved, applied, e = cs.ResetPvPSkills(ctx, w.role, key, tree, spByLevel)
				if e == nil {
					body = protocol.SkillInitSuccess(tree, autoAllocate)
					refreshPalette = true
				}
			} else {
				saved, applied, e = cs.ResetSkills(ctx, w.role, key, tree, spByLevel)
				if e == nil {
					body = protocol.SkillInitSuccess(tree, autoAllocate)
					refreshPalette = true
				}
			}
		}
	case protocol.CmdChangeGrowType, protocol.CmdReGrowupChange, protocol.CmdUseRightChangeGrowType:
		return s.handleAdvancement(ctx, cs, w, id, key, p, spByLevel)
	default:
		return nil, fmt.Errorf("unsupported skill mutation")
	}
	if e != nil {
		return nil, e
	}
	w.role = saved
	plan := []outboundPacket{{"skill_committed_response", 1, id, body}}
	// Keep the in-play skill table synchronized with the acknowledged editor.
	if !ackOnly && (id == 331 || id == 29 || !applied || refreshPalette) {
		if isPvPMutation {
			var err error
			plan, err = appendPvPSkillSyncPackets(plan, w, cs, saved, "pvp_skill_state_restored")
			if err != nil {
				return nil, err
			}
		} else {
			restore, e := cs.EntrySkills(saved)
			if e != nil {
				return nil, e
			}
			plan = append(plan, outboundPacket{"skill_state_restored", 0, 19, restore})
			plan = appendDarkKnightCombos(plan, cs, saved)
		}
	}
	if id == 29 || id == protocol.CmdSkillInit {
		plan = append(plan, statusRecalcPacket("skill_status_recalculated"))
	}
	return plan, nil
}

func (s *skillSession) handleAdvancement(ctx context.Context, cs *character.Service, w *worldSession, id uint16, key string, p []byte, spByLevel map[uint16]uint16) ([]outboundPacket, error) {
	var targetAdv byte
	var ackBody []byte
	var e error
	switch id {
	case protocol.CmdChangeGrowType:
		targetAdv, e = protocol.DecodeChangeGrowType(p)
		ackBody = protocol.ChangeGrowTypeSuccess()
	case protocol.CmdReGrowupChange:
		targetAdv, _, e = protocol.DecodeReGrowupChange(p)
		ackBody = protocol.ReGrowupChangeSuccess(targetAdv)
	case protocol.CmdUseRightChangeGrowType:
		_, targetAdv, e = protocol.DecodeUseRightChangeGrowType(p)
		ackBody = protocol.UseRightChangeGrowTypeSuccess()
	default:
		return nil, fmt.Errorf("unsupported advancement command %d", id)
	}
	if e != nil {
		return nil, e
	}
	allowRechange := id != protocol.CmdChangeGrowType
	saved, _, e := cs.ChangeAdvancement(ctx, w.role, key, targetAdv, allowRechange, spByLevel)
	if e != nil {
		return nil, e
	}
	w.role = saved
	var plan []outboundPacket
	// ACK 1880 and ACK 494 immediately read GetMyUser()->basicInfo->growType, so push
	// NOTI 2 mode 0 and NOTI 19 BEFORE the ACK packet.
	if w.activeDungeon == nil && !w.selectingDungeon && saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
		if basic, berr := cs.EntryBasicProbe(saved, w.channelCtx); berr == nil {
			plan = append(plan, outboundPacket{"advancement_userinfo_updated", 0, 2, basic})
		}
	}
	if w.isArenaSession() {
		plan, e = appendPvPSkillSyncPackets(plan, w, cs, saved, "advancement_pvp_skills_updated")
		if e != nil {
			return nil, e
		}
	} else {
		skillsBody, err := cs.EntrySkills(saved)
		if err != nil {
			return nil, err
		}
		plan = append(plan,
			outboundPacket{"advancement_skills_updated", 0, 19, skillsBody},
		)
		plan = appendDarkKnightCombos(plan, cs, saved)
	}
	plan = append(plan,
		outboundPacket{"advancement_committed_response", 1, id, ackBody},
	)
	if w.quests != nil {
		if _, rerr := w.quests.RefreshLedger(ctx, saved); rerr == nil {
			lv := w.level
			if lv == 0 {
				var st character.State
				if uerr := json.Unmarshal(saved.State, &st); uerr == nil {
					lv = st.Level
				}
			}
			if avail, aerr := w.quests.Available(ctx, saved); aerr == nil && lv > 0 {
				if availPayload, perr := protocol.AvailableQuests(lv, avail); perr == nil {
					plan = append(plan, outboundPacket{"advancement_available_quests", 0, 21, availPayload})
				}
			}
			if active, aerr := w.quests.Active(ctx, saved); aerr == nil {
				if trigPayload, perr := w.mergedQuestTriggers(active); perr == nil {
					plan = append(plan, outboundPacket{"advancement_quest_triggers", 0, 291, trigPayload})
				}
			}
		}
	}
	plan = append(plan, statusRecalcPacket("advancement_status_recalculated"))
	plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, time.Now())...)
	return plan, nil
}
