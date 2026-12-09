package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

type wisdomRuntime struct {
	source         string
	window         events.SummerAttendancePolicy
	rules          catalog.LegacyWisdomRules
	payout         events.WisdomRunPolicy
	base           [127]byte // opaque fields must come from a matching native initialization
	offers         map[uint32]catalog.WisdomExchangeOffer
	ticket         catalog.LootItem
	ticketBoxes    map[uint32]uint32
	entry          *wisdomEntryRuntime
	arcade         *wisdomArcadeRuntime
	questMail      *catalog.WisdomQuestMailRules
	combinedClient bool
	clientReceipt  string
	clientDigest   string
	pixelOpen      *pixelOpenTrial
	mining         *catalog.WelcomeMiningRules
	miningMail     *catalog.WelcomeMiningMailItems
	summerWindow   summerPreviewWindow
}

type wisdomCursor struct {
	who            storage.WisdomOwner
	session, round events.WisdomRunID
	pickAt         time.Time
}

func (w *worldSession) wisdomAdvertised(now time.Time) bool {
	_, _, ok := w.wisdomScope(now)
	return ok
}

func (w *worldSession) wisdomScope(now time.Time) (storage.WisdomOwner, storage.WisdomRunPeriod, bool) {
	if w == nil || w.wisdom == nil || w.characters == nil || w.characters.Store == nil || w.loot == nil ||
		w.role.AccountID != w.account || w.role.ID <= 0 || w.role.ConfigVersion != w.wisdom.source ||
		w.loot.Catalog.Source.Checksum != w.wisdom.source {
		return storage.WisdomOwner{}, storage.WisdomRunPeriod{}, false
	}
	var ch character.State
	if json.Unmarshal(w.role.State, &ch) != nil || ch.Awakening < 2 {
		return storage.WisdomOwner{}, storage.WisdomRunPeriod{}, false
	}
	start, _, active := w.wisdom.window.ActiveWindow(now)
	if !active {
		return storage.WisdomOwner{}, storage.WisdomRunPeriod{}, false
	}
	owner := storage.WisdomOwner{Account: w.account, Role: w.role.ID, Source: w.wisdom.source, Season: events.SummerSeasonKey(start)}
	day := w.activityDay(now)
	date, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return storage.WisdomOwner{}, storage.WisdomRunPeriod{}, false
	}
	// Source reset wday 2 (client weekday index, Sunday zero).
	week := date.AddDate(0, 0, -(int(date.Weekday())+7-int(time.Tuesday))%7).Format(time.DateOnly)
	return owner, storage.WisdomRunPeriod{Day: day, Week: week}, true
}

const wisdomStoneSpaceSlot uint16 = 11 // local Space 42 allocation, distinct from Lotus/Halloween

func wisdomWalletPacket(stones uint32) (outboundPacket, error) {
	row := protocol.EmptySlotItem(wisdomStoneSpaceSlot)
	if stones > 0 {
		row = protocol.OrdinaryItem(wisdomStoneSpaceSlot, catalog.WisdomStoneTemplate, stones)
	}
	b, err := protocol.US224DanjiInventory([][protocol.CurrentItemRecordSize]byte{row})
	return outboundPacket{"event_4165_stone_wallet", 0, 14, b}, err
}

func wisdomGoalPacket(rules catalog.LegacyWisdomRules, st events.WisdomState) outboundPacket {
	p := wisdomGoals(rules, st).Encode()
	return outboundPacket{"event_4165_goals", 0, protocol.NotiWisdomSimulatorAux, p[:]}
}

func (w *worldSession) openWisdom(ctx context.Context, now time.Time) ([]outboundPacket, error) {
	owner, when, ok := w.wisdomScope(now)
	if !ok || w.nativeWisdomEntryRun() {
		return nil, nil
	}
	st, _, err := w.characters.Store.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "", nil)
	if err != nil {
		return nil, err
	}
	// Advance the rendering copy here. Mutating actions enforce/persist the
	// same periods in their own transactions.
	if err = st.MovePeriod(when.Day, when.Week); err != nil {
		return nil, err
	}
	frame, err := projectWisdomKnownSnapshotFields(w.wisdom.base[:], w.wisdom.rules, st, now)
	if err != nil {
		return nil, err
	}
	wallet, err := wisdomWalletPacket(st.Stones)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{{"event_4165_open_state", 0, protocol.NotiWisdomSimulatorMain, frame[:]}, wallet}, nil
}

func (w *worldSession) handleWisdom(ctx context.Context, cmd uint16, body []byte, now time.Time) ([]outboundPacket, error) {
	deny := []outboundPacket{{"event_4165_refused", 1, cmd, protocol.EventCommandRefused(cmd, 2, protocol.EventIDWisdomSimulator)}}
	owner, when, ok := w.wisdomScope(now)
	if !ok || cmd != protocol.CmdEventQuery || w.inTutorial || w.nativeWisdomEntryRun() {
		return deny, nil
	}
	rules := w.wisdom.rules
	stor := w.characters.Store
	if _, invErr := protocol.DecodeWisdomInventoryAction(body); invErr == nil {
		rid, err := events.NewWisdomRunID()
		if err != nil {
			return nil, err
		}
		st, ack, err := applyWisdomInventory(ctx, stor, owner, when, rules, hex.EncodeToString(rid[:]), body)
		if err != nil || ack == nil {
			return deny, nil
		}
		wallet, err := wisdomWalletPacket(st.Stones)
		if err != nil {
			return nil, err
		}
		return []outboundPacket{{"event_4165_inventory", 1, cmd, ack}, wisdomGoalPacket(rules, st), wallet}, nil
	}
	if action, idx, ok := protocol.DecodeWisdomMenuAction(body); ok {
		return w.handleWisdomMenu(ctx, owner, when, now, action, idx, deny)
	}
	act, err := protocol.DecodeWisdomSimulatorAction(body)
	if err != nil || act > 1 {
		return deny, nil
	}
	cursor := &w.wisdomPlay
	if act == 0 {
		if cursor.round != (events.WisdomRunID{}) || w.wisdom.payout.SliversPerBreak == 0 || w.wisdom.payout.SliversPerBreak > math.MaxInt32 {
			return deny, nil
		}
		session, round := cursor.session, events.WisdomRunID{}
		if cursor.who != owner || session == (events.WisdomRunID{}) {
			session, err = events.NewWisdomRunID()
			if err != nil {
				return nil, err
			}
		}
		if round, err = events.NewWisdomRunID(); err != nil {
			return nil, err
		}
		st, applied, err := stor.StartWisdomNative(ctx, owner, when, session, round, now, rules, w.wisdom.payout)
		if err != nil || !applied || st.ActiveRun == nil {
			return deny, nil
		}
		*cursor = wisdomCursor{who: owner, session: session, round: round}
		// ACK0 param 2 is the original predicted item: the client looks it
		// up at 0x14113CB5A/0x14113C7D6. Param 1 is still opaque; leave it zero.
		ack := protocol.EventActionSuccess(protocol.EventIDWisdomSimulator, [10]uint32{0, 0, uint32(st.ActiveRun.Drop)})
		return []outboundPacket{{"event_4165_pillar_start", 1, cmd, ack}}, nil
	}
	if cursor.who != owner || cursor.round == (events.WisdomRunID{}) {
		return deny, nil
	}
	st, _, err := stor.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "", nil)
	if err != nil || st.ActiveRun == nil || st.ActiveRun.ID != cursor.round || st.ActiveRun.AutoOwner != cursor.session {
		return deny, nil
	}
	ready := st.ActiveRun.ReadyAt()
	// Request is sent just after client HP reaches zero, before the local
	// pickup animation ends. Defer until our authoritative ready time.
	if ready.IsZero() || now.Before(ready.Add(-time.Duration(st.ActiveRun.PickMS)*time.Millisecond-time.Second)) {
		return deny, nil
	}
	cursor.pickAt = ready
	return w.tickWisdom(ctx, now)
}

func (w *worldSession) handleWisdomMenu(ctx context.Context, owner storage.WisdomOwner, when storage.WisdomRunPeriod,
	now time.Time, action, idx uint32, deny []outboundPacket,
) ([]outboundPacket, error) {
	rules := w.wisdom.rules
	if action == 4 && w.wisdom.questMail != nil {
		scope := w.wisdomQuestMailScope()
		if scope == nil || scope.Owner != owner {
			return deny, nil
		}
		var out []outboundPacket
		_, applied, err := w.characters.Store.PrepareWisdomQuestMail(ctx, *scope, when, now, rules, int(idx),
			func(st events.WisdomState) error {
				out = []outboundPacket{{"event_4165_quest_queued", 1, protocol.CmdEventQuery,
					protocol.EventActionSuccess(protocol.EventIDWisdomSimulator, [10]uint32{action})}, wisdomGoalPacket(rules, st)}
				return nil
			})
		if err != nil || !applied {
			return deny, nil
		}
		return out, nil
	}
	rid, err := events.NewWisdomRunID()
	if err != nil {
		return nil, err
	}
	var words = [10]uint32{action}
	st, applied, err := w.characters.Store.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "menu-"+hex.EncodeToString(rid[:]),
		func(st *events.WisdomState) error {
			if err := st.MovePeriod(when.Day, when.Week); err != nil {
				return err
			}
			switch action {
			case 4:
				// Preserve direct credit for earlier isolated profiles only.
				return st.Claim(rules, int(idx))
			case 5:
				if st.ActiveRun != nil || idx >= uint32(len(rules.Channels)) || rules.Channels[idx].ID != idx {
					return fmt.Errorf("Wisdom channel change requires idle state")
				}
				st.Channel, words[1] = idx, idx
				return nil
			case 6:
				if err := st.Buy(rules, int(idx), false, now); err != nil {
					return err
				}
				words[1], words[2], words[3] = idx, rules.Economy.Potions[idx].DurationSeconds, st.Slivers
				return nil
			case 7:
				before := st.Inventory
				if err := st.Buy(rules, int(idx), true, now); err != nil {
					return err
				}
				words[1], words[2], words[3] = idx, uint32(st.UpgradeLevels[idx]), st.Slivers
				if idx == 3 {
					// Client ACK7 applies the extra row only for the single
					// purchase that delivers a new simulated mythic.
					for i, id := range st.Inventory {
						if id != 0 && before[i] == 0 {
							words[4], words[5] = uint32(i), uint32(id)
							return nil
						}
					}
					return fmt.Errorf("Wisdom mythic purchase has no deliverable row")
				}
				return nil
			}
			return fmt.Errorf("unknown Wisdom menu operation")
		})
	if err != nil || !applied {
		return deny, nil
	}
	out := []outboundPacket{{"event_4165_menu", 1, protocol.CmdEventQuery, protocol.EventActionSuccess(protocol.EventIDWisdomSimulator, words)}}
	if action == 4 {
		p, err := wisdomWalletPacket(st.Stones)
		if err != nil {
			return nil, err
		}
		out = append(out, wisdomGoalPacket(rules, st), p)
	} else if action == 7 {
		out = append(out, wisdomGoalPacket(rules, st))
	}
	return out, nil
}

func (w *worldSession) tickWisdom(ctx context.Context, now time.Time) ([]outboundPacket, error) {
	cur := &w.wisdomPlay
	if cur.pickAt.IsZero() || now.Before(cur.pickAt) {
		return nil, nil
	}
	if w.nativeWisdomEntryRun() {
		return nil, w.stopWisdom(ctx)
	}
	owner, when, ok := w.wisdomScope(now)
	if !ok || owner != cur.who {
		return nil, w.stopWisdom(ctx)
	}
	var packets []outboundPacket
	_, _, _, applied, err := w.characters.Store.PrepareWisdomAutoPickup(ctx, owner, when, cur.session, cur.round, now, w.wisdom.rules,
		func(st events.WisdomState, slot uint32, item catalog.WisdomItemID) error {
			native, err := protocol.DecodeWisdomSimulatorSnapshot(w.wisdom.base[:])
			if err != nil {
				return err
			}
			// ACK1 write order at 0x1411383FB: inventory, slivers, +0xc, +8.
			ack := protocol.EventActionSuccess(protocol.EventIDWisdomSimulator, [10]uint32{1, slot, uint32(item), st.Slivers, native.Header12, native.Header8})
			packets = []outboundPacket{{"event_4165_pickup", 1, protocol.CmdEventQuery, ack}, wisdomGoalPacket(w.wisdom.rules, st)}
			return nil
		})
	cur.pickAt = time.Time{} // a refused pickup requires another request; never reroll
	if err != nil || !applied {
		return []outboundPacket{{"event_4165_pickup_refused", 1, protocol.CmdEventQuery, protocol.EventQueryRefused(2, protocol.EventIDWisdomSimulator)}}, nil
	}
	cur.round = events.WisdomRunID{}
	return packets, nil
}

func (w *worldSession) stopWisdom(ctx context.Context) error {
	if w == nil || w.wisdomPlay.round == (events.WisdomRunID{}) || w.characters == nil || w.characters.Store == nil {
		return nil
	}
	cur := w.wisdomPlay
	if _, _, err := w.characters.Store.StopWisdomAuto(ctx, cur.who, cur.session, cur.round); err != nil {
		return err
	}
	w.wisdomPlay = wisdomCursor{}
	return nil
}

func (w *worldSession) wisdomOpenPackets(now time.Time) []outboundPacket {
	if w == nil || w.wisdom == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	p, _ := w.openWisdom(ctx, now)
	return p
}

func (w *worldSession) wisdomTickPackets(now time.Time) []outboundPacket {
	if w == nil || w.wisdom == nil || w.wisdomPlay.round == (events.WisdomRunID{}) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, ok := w.wisdomScope(now); !ok {
		_ = w.stopWisdom(ctx)
		return nil
	}
	p, _ := w.tickWisdom(ctx, now)
	return p
}

func wisdomExchangeIdentity(req protocol.NPCShopBuyRequest) bool {
	return req.NPCID >= 500000074 && req.NPCID <= catalog.WisdomExchangeNPC ||
		req.ShopID >= 500000025 && req.ShopID <= catalog.WisdomExchangeShop
}

var errWisdomClosed = fmt.Errorf("Wisdom Simulator season, NPC or source unavailable")
