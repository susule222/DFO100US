package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

const (
	gabrielContractKind      byte = 73
	unstableRiftContractKind byte = 125

	// US100 PVF verified Event IDs from UI/Event/InformationButtonInfo.evn
	// (strictly cc="" or cc="univ" so HUD icons resolve on US100) and list/event.lst.
	eventIDExpHotTime     uint16 = 520 // btn=269, grp=3, cc="", hot time HUD icon
	eventIDDropGoldBoost  uint16 = 602 // btn=222, grp=3, cc="", drop/bonus HUD icon
	eventIDFatigueBurning uint16 = 619 // btn=254, grp=3, cc="", time/fatigue HUD icon
	eventIDMileageBonus   uint16 = 367 // btn=167, cc="univ", gift/mileage HUD icon
	eventIDMileageShop    uint16 = 131 // 0x83: enables CeraShop Mileage tab (0x143851bd3) & checkout rebate preview (0x142a53a61)
	eventIDHellParty      uint16 = 500 // btn=215, grp=3, cc="", forge/hell HUD icon
	eventIDDailyChallenge uint16 = 392 // btn=204, grp=3, cc="", daily mission HUD icon
	eventIDWeeklyDungeon  uint16 = 614 // btn=245, grp=3, cc="", weekly mission HUD icon
	eventIDDailyCheckin   uint16 = 515 // btn=264, grp=2, cc="", everyday connect HUD icon
	eventIDSeriaWelcome   uint16 = 512 // btn=249, grp=3, cc="", welcome HUD icon
	eventIDReturneeCare   uint16 = 607 // list/event.lst ReturnUserAccessEvent.evt
	eventIDOTPSecurity    uint16 = 525 // list/event.lst SecurityEvent.evt
	eventIDPCBangBonus    uint16 = 306 // btn=110, grp=3, cc="", PC room HUD icon
)

// formatEventDesignNotice builds a DFO EventDesignWindow [text_control] markup
// string (plus trailing invisible newline spacers for auto-height layout) so
// even an unpatched client renders crisp multi-line details inside window 0x244.
// When Script.pvf includes the localized Event/EventListWindow.evt overlay,
// EventCalendar Loop 1 (0x14383d288) automatically supersedes these ASCII
// fallbacks with full UTF-16LE Chinese titles and detail panels.
func formatEventDesignNotice(lines ...string) string {
	if len(lines) == 0 {
		return ""
	}
	out := fmt.Sprintf("[text_control] %d", len(lines))
	y := 12
	for idx, line := range lines {
		color := "COLOR_WHITE"
		if idx == 0 {
			color = "COLOR_YELLOW01"
		} else if idx == len(lines)-1 {
			color = "COLOR_GREEN_LIGHT"
		}
		out += fmt.Sprintf(" ```%s ``` 12 %d %s", line, y, color)
		y += 22
	}
	spacerLines := len(lines)*2 + 1
	out += " "
	for i := 0; i < spacerLines; i++ {
		if i > 0 {
			out += "\n"
		}
		out += "."
	}
	return out
}

// buildActiveEventsPayload builds the full NOTI 108 payload for DANJI plus all
// currently enabled server activities in events.json. Each entry sets
// HasDetail=true and ShowOnCalendar=true with a current time window so the
// client renders them inside EventCalendar.xui and lights up matching HUD
// notification icons via InformationButtonInfo.evn (0x14384d77a).
//
// In EventInfo (0x143852a99), Description (+0x70) is the external webpage URL
// (leaving it empty cleanly hides the dead "Visit Event Page" link), while
// Notice (+0xc0) feeds EventDetailInfo.Notice (+0x118) for EventDesignWindow.
func buildActiveEventsPayload(pol events.Policy, now time.Time, checkedLegacy ...bool) ([]byte, error) {
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	startTS := int32(dayStart.AddDate(0, 0, -2).Unix())
	endTS := int32(dayStart.AddDate(0, 0, 14).Unix())

	makeEntry := func(id uint16, color byte, title, subtitle string, detailLines ...string) protocol.ActiveEventEntry {
		return protocol.ActiveEventEntry{
			EventID:        id,
			HasDetail:      true,
			EventType:      1,
			ColorType:      color,
			Title:          title,
			Subtitle:       subtitle,
			Description:    "",
			Notice:         formatEventDesignNotice(detailLines...),
			StartTime:      startTS,
			EndTime:        endTS,
			ShowOnCalendar: true,
		}
	}

	entries := []protocol.ActiveEventEntry{
		makeEntry(protocol.EventIDDanji, 4, "DANJI Secret Jar", "DANJI Event",
			"DANJI Secret Jar Event",
			"Open DANJI Pots for rare rewards.",
			"Stack milestones grant bonus items.",
			"Status: Active on server"),
		// Event 4189 (0x105d): Neo: Awakened Ones Capsule Machine. Activates Dawn
		// Seria (NPC 500000209 in map/common/(r)gate_seria.map, [open visible event] 4189)
		// and registers NOTI 2338 (0x922) without adding an unlocalized calendar row.
		{
			EventID:   protocol.EventIDCapsuleDraw,
			HasDetail: false,
		},
		// Event 115 (0x73): enables FP Express ("启用2倍FP与2倍经验", 0x143565587)
		// for both Neo Premium and non-Premium players when paired with NOTI 476
		// without adding an unlocalized calendar row.
		{
			EventID:   protocol.EventIDFatigueExpress,
			HasDetail: false,
		},
	}
	if pol.ExpEventEnabled && pol.ExpMultiplier > 1.0 {
		entries = append(entries, makeEntry(
			eventIDExpHotTime, 1,
			fmt.Sprintf("EXP Boost Event (x%.1f)", pol.ExpMultiplier),
			"Combat EXP Event",
			fmt.Sprintf("Combat & Clear EXP x%.1f", pol.ExpMultiplier),
			"Applies to monster kills and clears.",
			"Adjustable live from the launcher.",
			"Status: Active on server",
		))
	}
	if (pol.DropEventEnabled && (pol.DropRateMultiplier > 1.0 || pol.GoldMultiplier > 1.0)) ||
		(pol.CardEventEnabled && pol.CardGoldMultiplier > 1.0) {
		entries = append(entries, makeEntry(
			eventIDDropGoldBoost, 4,
			fmt.Sprintf("Drop & Gold Boost (x%.1f)", math.Max(pol.DropRateMultiplier, math.Max(pol.GoldMultiplier, pol.CardGoldMultiplier))),
			"Loot & Gold Event",
			"Drop & Gold Boost Event",
			fmt.Sprintf("Drop x%.1f / Gold x%.1f", pol.DropRateMultiplier, pol.GoldMultiplier),
			fmt.Sprintf("Clear Card Gold x%.1f", pol.CardGoldMultiplier),
			"Status: Active on server",
		))
	}
	if pol.Fatigue.BurningEnabled || pol.Fatigue.WeekendDouble || pol.Fatigue.ZeroCost || pol.Fatigue.BonusLimit > 0 {
		title := "Burning Fatigue Event"
		if pol.Fatigue.ZeroCost {
			title = "Zero Fatigue Cost Event"
		} else if pol.Fatigue.WeekendDouble && !pol.Fatigue.BurningEnabled {
			title = "Weekend Double Fatigue"
		}
		entries = append(entries, makeEntry(
			eventIDFatigueBurning, 1,
			title,
			"Fatigue Bonus",
			title,
			fmt.Sprintf("Burning: %v / Weekend 2x: %v", pol.Fatigue.BurningEnabled, pol.Fatigue.WeekendDouble),
			fmt.Sprintf("Bonus FP: +%d / Zero Cost: %v", pol.Fatigue.BonusLimit, pol.Fatigue.ZeroCost),
			"Status: Active on server",
		))
	}
	if pol.Mileage.Enabled {
		entries = append(entries, makeEntry(
			eventIDMileageBonus, 3,
			fmt.Sprintf("Mileage Event (+%d/Clear)", pol.Mileage.DungeonClearPoints),
			"Mileage Shop",
			"Mileage Shop Event",
			fmt.Sprintf("Earn +%d Mileage per dungeon clear.", pol.Mileage.DungeonClearPoints),
			fmt.Sprintf("Daily grind cap: %d Mileage.", pol.Mileage.DailyCap),
			"Status: Active on server",
		))
		// Event 131 (0x83) is checked directly by EventManager::ParseActiveEvents
		// (0x143851bd3 -> CeraShop::RebuildTabList 0x142a60a80) and
		// CeraShop::IsFeatureDisabled(4) (0x142a53a61). Registering 131 with
		// HasDetail=false enables the Cash Shop Mileage tab and checkout rebate
		// preview ("返还商城积分") without cluttering the Event Calendar.
		entries = append(entries, protocol.ActiveEventEntry{
			EventID:   eventIDMileageShop,
			HasDetail: false,
		})
	}
	if pol.HellParty.Enabled {
		// Leave NOTI 108 Title empty so calendar.xui preserves its native UTF-16LE
		// TitleString ("灵魂之铁砧") instead of overwriting the title bar with ASCII.
		entries = append(entries, makeEntry(
			eventIDHellParty, 4,
			"",
			"Random Hell Party",
			fmt.Sprintf("Random Hell Party (%d%%)", pol.HellParty.TriggerChance),
			"Chance to spawn Hell Party in dungeons.",
			"Defeat APCs for Epic/Mythic loot.",
			"Status: Active on server",
		))
	}
	if pol.DailyChallenge.Enabled {
		entries = append(entries, makeEntry(
			eventIDDailyChallenge, 2,
			fmt.Sprintf("Daily Challenge (%d Kills / %d Clears)", pol.DailyChallenge.KillTarget, pol.DailyChallenge.ClearTarget),
			"Daily Mission",
			"Daily Challenge Mission",
			fmt.Sprintf("Goal: %d kills / %d clears.", pol.DailyChallenge.KillTarget, pol.DailyChallenge.ClearTarget),
			fmt.Sprintf("Reward: %d Gold + %d Mileage.", pol.DailyChallenge.RewardGold, pol.DailyChallenge.RewardMileage),
			"Resets daily automatically.",
		))
	}
	if pol.WeeklyDungeon.Enabled {
		entries = append(entries, makeEntry(
			eventIDWeeklyDungeon, 2,
			fmt.Sprintf("Weekly Dungeon Bonus (%d/Week)", pol.WeeklyDungeon.WeeklyLimit),
			"Weekly Mission",
			"Weekly Dungeon Bonus",
			fmt.Sprintf("Up to %d rewarded clears per week.", pol.WeeklyDungeon.WeeklyLimit),
			fmt.Sprintf("Reward: %d Gold + %d Mileage.", pol.WeeklyDungeon.RewardGold, pol.WeeklyDungeon.RewardMileage),
			"Resets weekly automatically.",
		))
	}
	if pol.Extra.DailyCheckinEnabled {
		// Leave NOTI 108 Title empty so CUIEventPopupWindow::Open (0x14365b822)
		// preserves main.xui/calendar.xui's native UTF-16LE TitleString
		// (<20::us100_act_tooltip_515> = "每日签到活动"), while EventCalendar
		// uses event/eventlistwindow.evt (<23::us100_ev_title_515>).
		entries = append(entries, makeEntry(
			eventIDDailyCheckin, 3,
			"",
			"Attendance",
			"Daily Check-in Attendance",
			"Auto-granted on daily login:",
			"100k Gold + 20 Ryan Cores + 10 Mileage.",
			"Status: Active on server",
		))
	}
	if pol.Extra.SeriaWelcomeEnabled {
		entries = append(entries, makeEntry(
			eventIDSeriaWelcome, 3,
			"Seria's Welcome Event",
			"Adventurer Gift",
			"Seria's Welcome Gift",
			"Auto-granted welcome supply:",
			"300k Gold + 30 Remy's Touch + 20 Mileage.",
			"Status: Active on server",
		))
		// Event 512 (Dungeon Mining) reads its 4 weekly mission rows from companion
		// Event 388 (0x184) inside EventManager; register 388 with HasDetail=false so
		// it does not clutter the calendar while enabling live mission counters.
		entries = append(entries, protocol.ActiveEventEntry{
			EventID:   eventIDMiningMission,
			HasDetail: false,
		})
	}
	var params []protocol.EventInitParam
	if pol.Extra.ReturneeCareEnabled {
		entries = append(entries, makeEntry(
			eventIDReturneeCare, 2,
			"Returnee Care Event",
			"Weekly Supply",
			"Returnee Care Weekly Supply",
			"Auto-granted weekly care pack:",
			"500k Gold + 50 Crystals + 30 Mileage.",
			"Status: Active on server",
		))
		params = append(params, protocol.EventInitParam{
			EventID: eventIDReturneeCare,
			Params:  [12]uint32{1},
		})
	}
	if pol.Extra.OTPSecurityEnabled {
		entries = append(entries, makeEntry(
			eventIDOTPSecurity, 2,
			"Security Protection Bonus",
			"Daily Security",
			"Security Protection Bonus",
			"Auto-granted daily reward:",
			"50k Gold + 10 Kaleido Boxes + 5 Mileage.",
			"Status: Active on server",
		))
	}
	if pol.Extra.PCBangBonusEnabled {
		// Leave NOTI 108 Title empty so CUIEventPopupWindow::Open (0x14365b822)
		// preserves PcBangBenefitList.xui's native UTF-16LE TitleString
		// (<20::us100_act_tooltip_306> = "网吧特权活动"), while EventCalendar
		// uses event/eventlistwindow.evt (<23::us100_ev_title_306>).
		entries = append(entries, makeEntry(
			eventIDPCBangBonus, 4,
			"",
			"PC Room Benefit",
			"PC Bang Special Perks",
			"+30 Daily Fatigue limit bonus.",
			"+20% bonus combat EXP in dungeons.",
			"Status: Active on server",
		))
	}
	if pol.Extra.ExtendedEventsEnabled {
		blitzStart, blitzEnd := pol.BattlePass.BlitzPass.ResolveWindow(now, startTS, endTS)
		aradStart, aradEnd := pol.BattlePass.AradPass.ResolveWindow(now, startTS, endTS)
		extEntries := extendedActiveEventEntries(makeEntry)
		for i := range extEntries {
			switch extEntries[i].EventID {
			case uint16(protocol.EventIDNewCharacterPass):
				extEntries[i].StartTime, extEntries[i].EndTime = blitzStart, blitzEnd
			case uint16(protocol.EventIDAradPass):
				extEntries[i].StartTime, extEntries[i].EndTime = aradStart, aradEnd
			}
		}
		entries = append(entries, extEntries...)
		params = append(params, protocol.EventInitParam{
			EventID: uint16(protocol.EventIDNewCharacterPass),
			Params:  [12]uint32{uint32(blitzStart), uint32(blitzEnd)},
		})
	}
	if start, end, ok := pol.SummerAttendance.ActiveWindow(now); ok {
		// Event 612 is not in event/eventlistwindow.evt, so NOTI 108 owns its
		// calendar title and link ("summer attendance window" from
		// ui/event/informationbuttoninfo.evn) so clicking the calendar bar opens
		// the localized Summer Attendance UI instead of an empty EventDesignWindow.
		entry := makeEntry(protocol.EventIDSummerAttendance, 3, "Summer Attendance", "Daily Playtime",
			"Summer Attendance", "Play for 30 minutes to claim a daily gift.",
			"Eligible dungeon clears add 1 minute.", "Up to 4 days per week; milestones at 4/8/12/16 days.")
		entry.StartTime, entry.EndTime = int32(start.Unix()), int32(end.Unix())
		entry.Link = "summer attendance window"
		entries = append(entries, entry)
	}
	if len(checkedLegacy) >= 1 && checkedLegacy[0] {
		if start, end, ok := pol.HalloweenForest.ActiveWindow(now); ok {
			// Event 157 owns the native quest state, not a second calendar
			// listing. 651 is the visible event and enables the source NPC.
			// Leave NOTI 108 Title empty so main.xui/cal.xui preserve native
			// UTF-16LE TitleString (<20::us100_hw651_title> = "鬼怪抓捕行动").
			entries = append(entries, protocol.ActiveEventEntry{EventID: uint16(protocol.EventNPCReturnItem)})
			entry := makeEntry(protocol.HalloweenForestEventID, 4, "", "Halloween",
				"Defeat 20 Wisps in optimal-level dungeons.", "Visit Sau in Seria's Room to enter the forest.")
			entry.StartTime, entry.EndTime = int32(start.Unix()), int32(end.Unix())
			entry.Link = "Live/Event/Kor/2022/1027_Halloween/cal.xui"
			entries = append(entries, entry)
		}
	}
	if len(checkedLegacy) >= 2 && checkedLegacy[1] {
		if _, _, ok := pol.Spacetime.ActiveWindow(now); ok {
			// Hidden EventManager presence enables the conditional Hendon NPC.
			// No speculative second calendar row or popup handler is added.
			entries = append(entries, protocol.ActiveEventEntry{EventID: protocol.EventIDSpacetime})
		}
	}
	if len(checkedLegacy) >= 3 && checkedLegacy[2] {
		// Native EventManager/HUD and [open visible event], not a calendar
		// row. The per-session caller verifies the staged client, role, and
		// configured preview window before allowing this bit.
		entries = append(entries, protocol.ActiveEventEntry{EventID: uint16(protocol.EventIDWisdomSimulator)})
	}
	if len(checkedLegacy) >= 4 && checkedLegacy[3] {
		// Stock HUD 251 owns the original window; no invented calendar link.
		entries = append(entries, protocol.ActiveEventEntry{EventID: uint16(protocol.EventIDPixelWarrior)})
	}
	if len(checkedLegacy) >= 5 && checkedLegacy[4] {
		if _, _, ok := pol.Lotus.ActiveWindow(now); ok {
			// Native HUD 253 -> lucky game event window. This only exposes
			// the pre-existing normal dispatcher; mode 2 is still refused.
			entries = append(entries, protocol.ActiveEventEntry{EventID: uint16(protocol.EventIDLotus)})
		}
	}
	return protocol.ActiveEventsDetailedWithParams(entries, params)
}

// fundsPayload encodes NOTI 53 (0x35, 0x14351ac00): u8 silentFlag(1),
// u32 cera (-> g_cera 0x14a210e38), u32 ceraShopAllowed(1). The 2nd u32 sets
// CeraShop+0x2d1cc via 0x142a3d5b0 (values >1 are ignored by the client);
// sending 0 locks in-game CERA Shop purchases with DSTR 91302 ("Web Store"),
// whereas 1 matches CeraShop's constructor default (0x142a40a1d).
// Mileage balances use NOTI 413 (silent restore) and NOTI 524 (live rebate/earn).
func fundsPayload(cera uint64) []byte {
	if cera > math.MaxInt32 {
		cera = math.MaxInt32
	}
	p := binary.LittleEndian.AppendUint32([]byte{1}, uint32(cera))
	return binary.LittleEndian.AppendUint32(p, 1)
}

func clampU32(v uint64) uint32 {
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

func (w *worldSession) dailyMileage(ctx context.Context, now time.Time) uint32 {
	if w == nil {
		return 0
	}
	var store *storage.Store
	if w.characters != nil && w.characters.Store != nil {
		store = w.characters.Store
	} else if w.loot != nil && w.loot.Store != nil {
		store = w.loot.Store
	}
	if store == nil {
		return 0
	}
	v, err := store.AccountDailyMileage(ctx, w.account, w.activityDay(now))
	if err != nil {
		return 0
	}
	return v
}

func (w *worldSession) eventPolicy() events.Policy {
	if w == nil {
		return events.Neutral()
	}
	p := events.LoadBestEffort(w.eventsPath)
	if ov := w.legacyScheduleOverlay; ov != nil {
		if !p.SummerAttendance.Enabled && ov.SummerAttendance.Enabled {
			p.SummerAttendance = ov.SummerAttendance
		}
		if !p.HalloweenForest.Enabled && ov.HalloweenForest.Enabled {
			p.HalloweenForest = ov.HalloweenForest
		}
		if !p.Spacetime.Enabled && ov.Spacetime.Enabled {
			p.Spacetime = ov.Spacetime
		}
		if !p.Lotus.Enabled && ov.Lotus.Enabled {
			p.Lotus = ov.Lotus
		}
		if ov.Extra.SeriaWelcomeEnabled {
			p.Extra.SeriaWelcomeEnabled = true
		}
	}
	if w.legacyBatchPreview && p.SummerAttendance.Enabled &&
		(w.wisdom == nil || !w.wisdom.summerWindow.matches(p.SummerAttendance)) {
		// The temporary schedule is read during polling as well as on
		// boot. Manual edits must not desync the authored window.
		p.SummerAttendance = events.SummerAttendancePolicy{}
	}
	return p
}

func (w *worldSession) activityDay(now time.Time) string {
	if w != nil && w.fatigue != nil {
		return w.fatigue.Day(now)
	}
	return now.UTC().Format("2006-01-02")
}

func (w *worldSession) grantActivityReward(ctx context.Context, eventKey, model string, gold, template, amount uint32, mileage int64, dayKey string, dailyCap int64) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, nil
	}
	var out []outboundPacket
	hasBagChange := gold > 0 || (template > 0 && amount > 0)
	if !hasBagChange && mileage <= 0 {
		return nil, nil
	}
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		state := current.State
		if hasBagChange {
			bag, err := inventory.ReadBag(current.State)
			if err != nil {
				return nil, nil, err
			}
			if gold > 0 {
				nextGold := uint64(bag.Gold) + uint64(gold)
				if nextGold > math.MaxUint32 {
					nextGold = math.MaxUint32
				}
				bag.Gold = uint32(nextGold)
			}
			if template > 0 && amount > 0 {
				switch {
				case inventory.IsAvatarTemplate(template):
					ids := make([]uint32, amount)
					for i := range ids {
						ids[i] = template
					}
					bag, _, err = bag.AddAvatars(ids)
				case inventory.IsCreatureTemplate(template):
					ids := make([]uint32, amount)
					for i := range ids {
						ids[i] = template
					}
					bag, _, err = bag.AddCreatures(ids)
				case inventory.IsCreatureArtifactTemplate(template):
					ids := make([]uint32, amount)
					for i := range ids {
						ids[i] = template
					}
					bag, _, err = bag.AddCreatureArtifacts(ids)
				case inventory.IsCreatureStackableTemplate(template):
					bag, _, err = bag.AddCreatureItems(template, amount)
				case inventory.IsInsigniaTemplate(template):
					ids := make([]uint32, amount)
					for i := range ids {
						ids[i] = template
					}
					bag, _, err = bag.AddInsignias(ids)
				case inventory.IsFlagGemTemplate(template):
					bag, _, err = bag.AddGems(template, amount)
				case inventory.IsTalismanTemplate(template):
					ids := make([]uint32, amount)
					for i := range ids {
						ids[i] = template
					}
					bag, _, err = bag.AddTalismans(ids)
				case inventory.IsRuneTemplate(template):
					bag, _, err = bag.AddRunes(template, amount)
				case inventory.IsKnownOrdinaryEquipment(template):
					bag, _, err = bag.AddRawEquipment(w.loot.BagRules.EquipmentSlots, template, inventory.OrdinaryEquipmentDurability(template), amount)
				default:
					entry := localCatalogEntry(w.loot.Catalog, template, amount)
					if w.spacetime != nil && template == catalog.SpacetimeTicketAccount &&
						w.spacetime.tickets.Source.Checksum == w.loot.Catalog.Source.Checksum {
						// 512's two original mining grants are real source tickets
						// in material slots, never an inferred generic consumable.
						if source := w.spacetime.tickets.Items[template]; source.Kind == "stackable" {
							entry = source
						}
					}
					local := catalog.LootCatalog{
						Source: w.loot.Catalog.Source,
						Items: map[uint32]catalog.LootItem{
							template: entry,
						},
					}
					bag, _, err = bag.Add(local, w.loot.BagRules, template, amount)
				}
				if err != nil {
					return nil, nil, err
				}
			}
			state, err = inventory.SaveBag(current.State, bag)
			if err != nil {
				return nil, nil, err
			}
		}
		receipt, err := json.Marshal(map[string]any{"gold": gold, "template": template, "amount": amount, "mileage": mileage})
		return state, receipt, err
	})
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, nil
	}
	if hasBagChange {
		var acctMats map[uint32]uint32
		if template > 0 && amount > 0 && inventory.IsAccountCubeOrSoul(template) {
			if migratedRole, mats, merr := inventory.MigrateBagCubes(ctx, w.characters.Store, saved); merr == nil {
				saved = migratedRole
				acctMats = mats
			}
		}
		saved.WireID = w.role.WireID
		w.role = saved
		if bag, err := inventory.ReadBag(saved.State); err == nil {
			rows := bag.Rows()
			if len(acctMats) > 0 {
				rows = inventory.MergeAccountCubeSoulRows(rows, acctMats)
			}
			if upd, err := protocol.US224InventoryUpdate(rows); err == nil {
				out = append(out, outboundPacket{"activity_reward_inventory", 0, 14, upd})
			}
			if template > 0 && amount > 0 {
				if isAccountEventSpace2AItem(template) {
					if djUpd, djErr := danjiSpaceUpdatePayloadFor(bag, template); djErr == nil {
						out = append(out, outboundPacket{"activity_reward_space2a", 0, 14, djUpd})
					}
				}
				if inventory.IsAvatarTemplate(template) {
					if avInv, aerr := protocol.US224AvatarRestoreWithEmblems(bag.AvatarCapacity(), bag.AvatarRows(), bag.AvatarEmblemMap()); aerr == nil {
						out = append(out, outboundPacket{"activity_reward_avatars", 0, 13, avInv})
					}
				}
				if inventory.IsCreatureTemplate(template) || inventory.IsCreatureArtifactTemplate(template) || inventory.IsCreatureStackableTemplate(template) {
					if entries := bag.CreatureInfoEntries(); len(entries) > 0 {
						out = append(out, outboundPacket{"activity_reward_creature_info", 0, protocol.NotiCreatureInfo, protocol.CreatureInfoList(entries)})
					}
					if crInv, cerr := protocol.US224CreatureRestore(bag.CreatureRows()); cerr == nil {
						out = append(out, outboundPacket{"activity_reward_creatures", 0, 13, crInv})
					}
				}
				if inventory.IsInsigniaTemplate(template) || inventory.IsFlagGemTemplate(template) {
					if insInv, ierr := protocol.US224InsigniaRestore(bag.InsigniaRows()); ierr == nil {
						out = append(out, outboundPacket{"activity_reward_insignias", 0, 13, insInv})
					}
				}
				if inventory.IsTalismanTemplate(template) || inventory.IsRuneTemplate(template) {
					if talInv, terr := protocol.US224TalismanRestore(bag.TalismanRows()); terr == nil {
						out = append(out, outboundPacket{"activity_reward_talismans", 0, 13, talInv})
					}
				}
			}
		}
	}
	if mileage > 0 {
		added, total, err := w.characters.Store.AddAccountMileage(ctx, w.account, mileage, dayKey, dailyCap)
		if err == nil && added > 0 {
			prev := total - uint64(added)
			daily := w.dailyMileage(ctx, time.Now())
			out = append(out, outboundPacket{
				"activity_mileage_updated",
				0,
				protocol.NotiMileageUpdate,
				protocol.MileageUpdate(protocol.MileageReasonGeneric, clampU32(prev), clampU32(total), daily),
			})
			w.lastSyncedMileage = total
		}
	}
	return out, nil
}

// onActivityLogin settles automatic operational activity perks (Daily Check-in,
// Seria's Welcome, Returnee Care, OTP Security) idempotently on world entry or
// live hot-reload whenever enabled in events.json.
func (w *worldSession) onActivityLogin(ctx context.Context) []outboundPacket {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil
	}
	ev := w.eventPolicy()
	now := time.Now()
	day := w.activityDay(now)
	week := ev.WeeklyCycleKey(now)
	var out []outboundPacket

	type autoGrant struct {
		enabled  bool
		key      string
		model    string
		gold     uint32
		template uint32
		amount   uint32
		mileage  int64
	}
	grants := []autoGrant{
		{ev.Extra.DailyCheckinEnabled, fmt.Sprintf("auto_daily_checkin:%s", day), "us100-auto-daily-checkin-v1", 100000, 10327281, 20, 10},
		{ev.Extra.SeriaWelcomeEnabled, "auto_seria_welcome", "us100-auto-seria-welcome-v1", 300000, 2660671, 30, 20},
		{ev.Extra.ReturneeCareEnabled, fmt.Sprintf("auto_returnee_care:%s", week), "us100-auto-returnee-care-v1", 500000, 10327282, 50, 30},
		{ev.Extra.OTPSecurityEnabled, fmt.Sprintf("auto_otp_security:%s", day), "us100-auto-otp-security-v1", 50000, 15, 10, 5},
		{ev.Extra.ExtendedEventsEnabled, fmt.Sprintf("ev519_daily_mat:%s", day), "us100-ev519-daily-mat-v1", 0, ev519MaterialItem, 45, 0},
		{ev.Extra.ExtendedEventsEnabled, fmt.Sprintf("ev518_daily_coin:%s", day), "us100-ev518-daily-coin-v1", 0, ev518CoinItem, 100, 0},
		{ev.Extra.ExtendedEventsEnabled, fmt.Sprintf("ev615_daily_coin:%s", day), "us100-ev615-daily-coin-v1", 0, ev615CoinItem, 10, 0},
		{ev.Extra.ExtendedEventsEnabled, fmt.Sprintf("ev511_daily_flyer:%s", day), "us100-ev511-daily-flyer-v1", 0, ev511FlyerItem, 4, 0},
	}
	for _, g := range grants {
		if !g.enabled {
			continue
		}
		if pkts, err := w.grantActivityReward(ctx, g.key, g.model, g.gold, g.template, g.amount, g.mileage, day, 0); err == nil {
			out = append(out, pkts...)
		}
	}
	return out
}

func (w *worldSession) onActivityKill(ctx context.Context) []outboundPacket {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil
	}
	ev := w.eventPolicy()
	now := time.Now()
	var out []outboundPacket
	if ev.DailyChallenge.Enabled {
		day := w.activityDay(now)
		_, reached, err := w.characters.Store.RecordActivityKill(ctx, w.account, w.role.ID, day, ev.DailyChallenge.KillTarget)
		if err == nil && reached {
			pkts, _ := w.grantActivityReward(
				ctx,
				fmt.Sprintf("daily_kill:%s", day),
				"us100-daily-challenge-kill-v1",
				ev.DailyChallenge.RewardGold,
				ev.DailyChallenge.RewardTemplate,
				ev.DailyChallenge.RewardAmount,
				ev.DailyChallenge.RewardMileage,
				day,
				0, // challenge bonus mileage is not capped by dungeon grind cap
			)
			out = append(out, pkts...)
		}
	}
	out = append(out, w.onPassMonsterKill(now)...)
	return out
}

const (
	dungeonRankA   byte = 60
	dungeonRankS   byte = 80
	dungeonRankSS  byte = 90
	dungeonRankSSS byte = 99
)

type dungeonClearSummary struct {
	DungeonID  uint32
	Difficulty byte
	Rank       byte
	Grade      byte
	ElapsedMS  uint32
	AllClear   bool
}

func (w *worldSession) onActivityClear(ctx context.Context) []outboundPacket {
	return w.onActivityClearWithResult(ctx, dungeonClearSummary{})
}

func (w *worldSession) onActivityClearWithResult(ctx context.Context, clear dungeonClearSummary) []outboundPacket {
	if w == nil || w.characters == nil || w.role.ID == 0 || w.activeDungeon == nil {
		return nil
	}
	ev := w.eventPolicy()
	now := time.Now()
	day := w.activityDay(now)
	week := ev.WeeklyCycleKey(now)
	var out []outboundPacket

	// 1. Mileage on dungeon clear (PVF etc/mileageshop.etc)
	if ev.Mileage.Enabled && ev.Mileage.DungeonClearPoints > 0 {
		added, total, err := w.characters.Store.AddAccountMileage(ctx, w.account, ev.Mileage.DungeonClearPoints, day, ev.Mileage.DailyCap)
		if err == nil && added > 0 {
			prev := total - uint64(added)
			daily := w.dailyMileage(ctx, now)
			out = append(out, outboundPacket{
				"clear_mileage_updated",
				0,
				protocol.NotiMileageUpdate,
				protocol.MileageUpdate(protocol.MileageReasonDungeon, clampU32(prev), clampU32(total), daily),
			})
			w.lastSyncedMileage = total
		}
	}

	// 2. Daily Clear Challenge & Weekly Dungeon counter (Tuesday reset, 6/week)
	clearTarget := 0
	if ev.DailyChallenge.Enabled {
		clearTarget = ev.DailyChallenge.ClearTarget
	}
	weeklyLimit := 0
	if ev.WeeklyDungeon.Enabled {
		weeklyLimit = ev.WeeklyDungeon.WeeklyLimit
	}
	if clearTarget > 0 || weeklyLimit > 0 || w.activeDungeon.HasHellRoom {
		prog, dailyReached, weeklyGranted, err := w.characters.Store.RecordActivityClear(
			ctx, w.account, w.role.ID, day, week, clearTarget, weeklyLimit, w.activeDungeon.HasHellRoom,
		)
		if err == nil {
			if dailyReached {
				if pkts, rerr := w.grantActivityReward(
					ctx,
					fmt.Sprintf("daily_clear:%s", day),
					"us100-daily-challenge-clear-v1",
					ev.DailyChallenge.RewardGold,
					ev.DailyChallenge.RewardTemplate,
					ev.DailyChallenge.RewardAmount,
					ev.DailyChallenge.RewardMileage,
					day,
					0,
				); rerr == nil {
					out = append(out, pkts...)
				}
			}
			if weeklyGranted {
				if pkts, rerr := w.grantActivityReward(
					ctx,
					fmt.Sprintf("weekly_clear:%s:%d", week, prog.WeeklyClears),
					"us100-weekly-dungeon-v1",
					ev.WeeklyDungeon.RewardGold,
					ev.WeeklyDungeon.RewardTemplate,
					ev.WeeklyDungeon.RewardAmount,
					ev.WeeklyDungeon.RewardMileage,
					day,
					0,
				); rerr == nil {
					out = append(out, pkts...)
				}
			}
		}
	}

	// 3. Gabriel's Contract (kind 73) clear supply bonus
	if ev.Contracts.GabrielBonus {
		if active, err := w.characters.Store.ActivePremiumKinds(w.account, now); err == nil && active[gabrielContractKind] {
			var roll uint32
			if binary.Read(rand.Reader, binary.LittleEndian, &roll) == nil && roll%100 < 35 {
				if pkts, rerr := w.grantActivityReward(
					ctx,
					fmt.Sprintf("gabriel:%s", w.activeDungeon.RunID),
					"us100-gabriel-contract-v1",
					50000,
					10327281, // Ryan Core
					15,
					0,
					day,
					0,
				); rerr == nil {
					out = append(out, pkts...)
				}
			}
		}
	}

	// 3b. Event 500 (Forge of Souls): grant Soul Stones (50060799) on every dungeon clear
	// so players can actively farm reinforcement materials beyond the daily gift box.
	if ev.HellParty.Enabled {
		stoneCount := uint32(25)
		if w.activeDungeon.Definition.BasisLevel >= 95 || w.activeDungeon.HasHellRoom {
			stoneCount = 40
		}
		if pkts, rerr := w.grantActivityReward(
			ctx,
			fmt.Sprintf("ev500_clear:%s", w.activeDungeon.RunID),
			"us100-ev500-clear-v1",
			0,
			ev500MaterialItem,
			stoneCount,
			0,
			day,
			0,
		); rerr == nil {
			out = append(out, pkts...)
		}
	}

	// 3c. Event 615 (Danjin's Wandering Jar Shop): grant Danjin Coins (50061226) on dungeon clear.
	if ev.Extra.ExtendedEventsEnabled {
		if pkts, rerr := w.grantActivityReward(
			ctx,
			fmt.Sprintf("ev615_clear:%s", w.activeDungeon.RunID),
			"us100-ev615-clear-v1",
			0,
			ev615CoinItem,
			3,
			0,
			day,
			0,
		); rerr == nil {
			out = append(out, pkts...)
		}
	}

	// 4. Advance interactive event progress counters (Mining 388/512, Melody 614, Cube Lab 602, Passes 516/802).
	out = append(out, w.onInteractiveEventClearWithResult(now, clear)...)

	return out
}
