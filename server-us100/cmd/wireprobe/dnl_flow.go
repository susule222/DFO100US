package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"fmt"
)

const (
	dnlAhYiNPCID  uint32 = 400001302 // 先锋步枪 阿伊
	dnlBBNPCID    uint32 = 400001303
	dnlCelynNPCID uint32 = 400001304
)

var dnlTutorialRewards = []eventRewardItem{
	{Template: 490023875, Count: 120},
	{Template: 10333147, Count: 1},
	{Template: 10333134, Count: 1},
}

type dnlNPCState struct {
	NPCID        uint32 `json:"npc_id"`
	Level        byte   `json:"level"`
	Intimacy     uint16 `json:"intimacy"`
	DailyDonate  byte   `json:"daily_donate"`
	Greeted      byte   `json:"greeted"`
	Unlocked     byte   `json:"unlocked"`
	Subs         []byte `json:"subs,omitempty"`
	TutorialStep byte   `json:"tutorial_step"`
}

type dnlFarmSlotState struct {
	FieldA   byte `json:"field_a"`
	FieldB   byte `json:"field_b"`
	Occupied byte `json:"occupied"`
}

type persistedDNLState struct {
	TownLevel        uint32             `json:"town_level"`
	SealPoints       uint32             `json:"seal_points"`
	BGID             uint32             `json:"bg_id"`
	TileID           uint32             `json:"tile_id"`
	Skin3ID          uint32             `json:"skin3_id"`
	Buildings        []protocol.DNLBuilding `json:"buildings,omitempty"`
	Decos            []protocol.DNLDeco     `json:"decos,omitempty"`
	UnlockedBlocks   []byte             `json:"unlocked_blocks,omitempty"`
	FarmTier         byte               `json:"farm_tier"`
	FarmSlots        []dnlFarmSlotState `json:"farm_slots,omitempty"`
	NPCs             []dnlNPCState      `json:"npcs"`
	Missions         []protocol.DNLMission `json:"missions"`
	TutorialStep     uint32             `json:"tutorial_step"`
	TutorialRewarded bool               `json:"tutorial_rewarded"`
}

func dnlStateKey(account, charID int64) string {
	return fmt.Sprintf("dnl_char_%d_%d", account, charID)
}

func defaultDNLState() persistedDNLState {
	return persistedDNLState{
		TownLevel:      1,
		SealPoints:     500,
		BGID:           0xffff,
		TileID:         0xffff,
		Skin3ID:        0xffff,
		UnlockedBlocks: []byte{0},
		FarmTier:       1,
		NPCs: []dnlNPCState{
			{NPCID: dnlAhYiNPCID, Level: 1, Intimacy: 0, Unlocked: 1, Subs: []byte{0}, TutorialStep: 0},
			{NPCID: dnlBBNPCID, Level: 1, Intimacy: 0, Unlocked: 1, Subs: []byte{0}, TutorialStep: 0},
			{NPCID: dnlCelynNPCID, Level: 1, Intimacy: 0, Unlocked: 1, Subs: []byte{0}, TutorialStep: 0},
		},
		Missions: []protocol.DNLMission{
			{ID: 21, Progress: 0, Target: 1, Rewarded: 0},
			{ID: 22, Progress: 0, Target: 1, Rewarded: 0},
			{ID: 23, Progress: 0, Target: 1, Rewarded: 0},
		},
	}
}

func (w *worldSession) loadDNLState() persistedDNLState {
	st := defaultDNLState()
	if w != nil && w.characters != nil && w.characters.Store != nil && w.account != 0 && w.role.ID != 0 {
		var saved persistedDNLState
		if ok, _ := w.characters.Store.Database().Get(eventUIStateTable, dnlStateKey(w.account, w.role.ID), &saved); ok {
			if saved.TownLevel > 0 {
				st.TownLevel = saved.TownLevel
			}
			st.SealPoints = saved.SealPoints
			if saved.BGID != 0 {
				st.BGID = saved.BGID
			}
			if saved.TileID != 0 {
				st.TileID = saved.TileID
			}
			if saved.Skin3ID != 0 {
				st.Skin3ID = saved.Skin3ID
			}
			st.Buildings = saved.Buildings
			st.Decos = saved.Decos
			if len(saved.UnlockedBlocks) > 0 {
				st.UnlockedBlocks = saved.UnlockedBlocks
			}
			if saved.FarmTier > 0 {
				st.FarmTier = saved.FarmTier
			}
			st.FarmSlots = saved.FarmSlots
			if len(saved.NPCs) > 0 {
				st.NPCs = saved.NPCs
			}
			if len(saved.Missions) > 0 {
				st.Missions = saved.Missions
			}
			st.TutorialStep = saved.TutorialStep
			st.TutorialRewarded = saved.TutorialRewarded
		}
	}
	return st
}

func (w *worldSession) saveDNLState(st persistedDNLState) error {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.account == 0 || w.role.ID == 0 {
		return nil
	}
	return w.characters.Store.Database().Put(eventUIStateTable, dnlStateKey(w.account, w.role.ID), st)
}

func (st persistedDNLState) snapshot(ownerID uint32) protocol.DNLTownSnapshot {
	farm := make([]protocol.DNLFarmSlot, len(st.FarmSlots))
	for i, fs := range st.FarmSlots {
		farm[i] = protocol.DNLFarmSlot{FieldA: fs.FieldA, FieldB: fs.FieldB, Occupied: fs.Occupied}
	}
	return protocol.DNLTownSnapshot{
		OwnerID:        ownerID,
		AreaID:         0,
		BGID:           st.BGID,
		TileID:         st.TileID,
		Skin3ID:        st.Skin3ID,
		Buildings:      st.Buildings,
		Decos:          st.Decos,
		UnlockedBlocks: st.UnlockedBlocks,
		FarmTier:       st.FarmTier,
		FarmSlots:      farm,
		NPCs:           st.protoNPCs(),
		SealPoints:     st.SealPoints,
		TownLevel:      st.TownLevel,
		Missions:       st.Missions,
	}
}

func (st persistedDNLState) protoNPCs() []protocol.DNLNPCInfo {
	out := make([]protocol.DNLNPCInfo, len(st.NPCs))
	for i, n := range st.NPCs {
		subs := append([]byte(nil), n.Subs...)
		out[i] = protocol.DNLNPCInfo{
			NPCID:        n.NPCID,
			Level:        n.Level,
			Intimacy:     n.Intimacy,
			DailyDonate:  n.DailyDonate,
			Greeted:      n.Greeted,
			Unlocked:     n.Unlocked,
			Subs:         subs,
			TutorialStep: n.TutorialStep,
		}
	}
	return out
}

func (st *persistedDNLState) findOrAddNPC(npcID uint32) *dnlNPCState {
	for i := range st.NPCs {
		if st.NPCs[i].NPCID == npcID {
			return &st.NPCs[i]
		}
	}
	st.NPCs = append(st.NPCs, dnlNPCState{
		NPCID:    npcID,
		Level:    1,
		Unlocked: 1,
		Subs:     []byte{0},
	})
	return &st.NPCs[len(st.NPCs)-1]
}

// dnlInitPackets returns initial Dungeon & Life state NOTIs on character town entry.
func (w *worldSession) dnlInitPackets() []outboundPacket {
	if w == nil || w.account == 0 || w.role.ID == 0 {
		return nil
	}
	st := w.loadDNLState()
	ownerID := uint32(w.role.ID)
	snap := st.snapshot(ownerID)
	return []outboundPacket{
		{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(snap.NPCs)},
		{"dnl_tutorial_sync", 0, protocol.NotiDNLTutorialSync, protocol.NotiDNLTutorialSyncPayload(st.TownLevel, 0)},
	}
}

func (w *worldSession) handleDNLCommand(ctx context.Context, cmdID uint16, plaintext []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("dnl session not ready")
	}
	st := w.loadDNLState()
	ownerID := uint32(w.role.ID)

	switch cmdID {
	case protocol.CmdDNLNPCGreeting: // 1907
		req, err := protocol.DecodeDNLGreeting(plaintext)
		if err != nil {
			return []outboundPacket{{"dnl_greeting_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil
		}
		npc := st.findOrAddNPC(req.NPCID)
		npc.Greeted = 1
		// Stage 1 suppresses duplicate welcome popup spam on re-entry while keeping
		// Ah-yi (100001488) present in Seria's Room until tutorial finishes (>= 2).
		if req.Flag > 0 && npc.TutorialStep == 0 {
			npc.TutorialStep = 1
		}
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_greeting_ack", 1, cmdID, protocol.DNLSimpleOK()},
			{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(st.protoNPCs())},
		}, nil

	case protocol.CmdDNLTutorialSave: // 1927
		req, err := protocol.DecodeDNLTutorialSave(plaintext)
		if err != nil {
			return nil, err
		}
		npc := st.findOrAddNPC(dnlAhYiNPCID)
		npc.Greeted = 1
		stepByte := byte(req.Step)
		if req.Step > 255 {
			stepByte = 255
		}
		if stepByte > npc.TutorialStep {
			npc.TutorialStep = stepByte
		}
		if req.Step > st.TutorialStep {
			st.TutorialStep = req.Step
		}
		var out []outboundPacket
		if req.Step >= 1 && !st.TutorialRewarded {
			st.TutorialRewarded = true
			for _, item := range dnlTutorialRewards {
				pkts, gerr := w.grantActivityReward(ctx, fmt.Sprintf("dnl_tutorial:%d:%d", w.role.ID, item.Template), "us100-dnl-tutorial-v1", 0, item.Template, item.Count, 0, "dnl-tutorial", 0)
				if gerr == nil && len(pkts) > 0 {
					out = append(out, pkts...)
				}
			}
		}
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		out = append(out,
			outboundPacket{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(snap.NPCs)},
			outboundPacket{"dnl_tutorial_sync", 0, protocol.NotiDNLTutorialSync, protocol.NotiDNLTutorialSyncPayload(st.TownLevel, req.Step)},
		)
		return out, nil

	case protocol.CmdDNLEnterTown: // 1922
		_, _ = protocol.DecodeDNLEnterTown(plaintext)
		snap := st.snapshot(ownerID)
		return []outboundPacket{
			{"dnl_enter_town_ack", 1, cmdID, protocol.DNLEnterTownAck(snap)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}, nil

	case protocol.CmdDNLBuildAction: // 1921
		req, err := protocol.DecodeDNLBuildAction(plaintext)
		if err != nil {
			return nil, err
		}
		applyDNLBuildMutation(&st, req)
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		return []outboundPacket{
			{"dnl_build_action_ack", 1, cmdID, protocol.DNLBuildActionAck(req)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}, nil

	case protocol.CmdDNLBuildingInteract: // 1908
		var arg byte
		if len(plaintext) >= 1 {
			arg = plaintext[0]
		}
		return []outboundPacket{{"dnl_building_interact_ack", 1, cmdID, protocol.DNLBuildingInteractAck(arg)}}, nil

	case protocol.CmdDNLNPCGift: // 1912
		var npcID, itemID uint32
		if len(plaintext) >= 8 {
			npcID = binary.LittleEndian.Uint32(plaintext[0:4])
			itemID = binary.LittleEndian.Uint32(plaintext[4:8])
		}
		npc := st.findOrAddNPC(npcID)
		npc.Intimacy += 10
		if npc.Intimacy >= 100 && npc.Level < 10 {
			npc.Level++
		}
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_npc_gift_ack", 1, cmdID, protocol.DNLNPCGiftAck(npcID, itemID, npc.Level, npc.Intimacy)},
			{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(st.protoNPCs())},
		}, nil

	case protocol.CmdDNLFarmAction: // 1913
		var op, state byte
		var slot uint32
		if len(plaintext) >= 6 {
			op = plaintext[0]
			slot = binary.LittleEndian.Uint32(plaintext[1:5])
			state = plaintext[5]
		}
		return []outboundPacket{{"dnl_farm_action_ack", 1, cmdID, protocol.DNLFarmActionAck(op, slot, state)}}, nil

	case protocol.CmdDNLFarmHarvest: // 1914
		var a, b byte
		if len(plaintext) >= 2 {
			a, b = plaintext[0], plaintext[1]
		}
		return []outboundPacket{{"dnl_farm_harvest_ack", 1, cmdID, protocol.DNLFarmHarvestAck(a, b, 1)}}, nil

	case protocol.CmdDNLVisitAction: // 1917
		var a, c byte
		var b uint16
		if len(plaintext) >= 4 {
			a = plaintext[0]
			b = binary.LittleEndian.Uint16(plaintext[1:3])
			c = plaintext[3]
		}
		return []outboundPacket{{"dnl_visit_action_ack", 1, cmdID, protocol.DNLVisitActionAck(a, b, c)}}, nil

	case protocol.CmdDNLTownList: // 1918
		return []outboundPacket{{"dnl_town_list_ack", 1, cmdID, protocol.DNLTownListAck(0, 0, 0, 0)}}, nil

	case protocol.CmdDNLLikeTown: // 1919
		return []outboundPacket{{"dnl_like_town_ack", 1, cmdID, protocol.DNLLikeTownAck(1)}}, nil

	case protocol.CmdDNLProduceClaim: // 1911
		return []outboundPacket{{"dnl_produce_claim_ack", 1, cmdID, protocol.DNLProduceClaimAck(1, 0)}}, nil

	case protocol.CmdDNLCraftAction: // 1923
		var a, b uint32
		if len(plaintext) >= 8 {
			a = binary.LittleEndian.Uint32(plaintext[0:4])
			b = binary.LittleEndian.Uint32(plaintext[4:8])
		}
		return []outboundPacket{{"dnl_craft_action_ack", 1, cmdID, protocol.DNLCraftActionAck(a, b)}}, nil

	case protocol.CmdDNLCraftBooster: // 1925
		return []outboundPacket{{"dnl_craft_booster_ack", 1, cmdID, protocol.DNLCraftBoosterAck(0, 0, 0)}}, nil

	case protocol.CmdDNLFishingAction: // 1926
		var a, b, c uint32
		if len(plaintext) >= 12 {
			a = binary.LittleEndian.Uint32(plaintext[0:4])
			b = binary.LittleEndian.Uint32(plaintext[4:8])
			c = binary.LittleEndian.Uint32(plaintext[8:12])
		}
		return []outboundPacket{{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingActionAck(a, b, c)}}, nil

	case protocol.CmdDNLStorageAction: // 1893
		return []outboundPacket{{"dnl_storage_action_ack", 1, cmdID, protocol.DNLStorageActionAck()}}, nil

	case protocol.CmdDNLStorageOpen,
		protocol.CmdDNLProduceAction,
		protocol.CmdDNLProduceCancel,
		protocol.CmdDNLSimpleAck,
		protocol.CmdDNLLeaveVisit:
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil

	default:
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil
	}
}

func applyDNLBuildMutation(st *persistedDNLState, req protocol.DNLBuildActionRequest) {
	id, x, y := req.Fields[3], req.Fields[4], req.Fields[5]
	prevX, prevY := req.Fields[6], req.Fields[7]
	switch req.Category {
	case 1:
		if req.Fields[0] != 0xffff {
			st.BGID = req.Fields[0]
		}
		if req.Fields[1] != 0xffff {
			st.TileID = req.Fields[1]
		}
		if req.Fields[2] != 0xffff {
			st.Skin3ID = req.Fields[2]
		}
	case 2:
		switch req.Op {
		case 1, 2:
			if req.Op == 2 && (prevX != 0 || prevY != 0) {
				for i := range st.Buildings {
					if st.Buildings[i].X == prevX && st.Buildings[i].Y == prevY {
						st.Buildings[i].X = x
						st.Buildings[i].Y = y
						return
					}
				}
			}
			for i := range st.Buildings {
				if st.Buildings[i].TypeID == id && st.Buildings[i].X == x && st.Buildings[i].Y == y {
					st.Buildings[i].Level++
					return
				}
			}
			st.Buildings = append(st.Buildings, protocol.DNLBuilding{TypeID: id, X: x, Y: y, Level: 1})
		case 3:
			filtered := st.Buildings[:0]
			for _, b := range st.Buildings {
				if b.X == x && b.Y == y {
					continue
				}
				filtered = append(filtered, b)
			}
			st.Buildings = filtered
		}
	case 3:
		switch req.Op {
		case 1:
			st.Decos = append(st.Decos, protocol.DNLDeco{DecoID: id, X: x, Y: y})
		case 2:
			for i := range st.Decos {
				if st.Decos[i].X == prevX && st.Decos[i].Y == prevY {
					st.Decos[i].X = x
					st.Decos[i].Y = y
					return
				}
			}
		case 3:
			filtered := st.Decos[:0]
			for _, d := range st.Decos {
				if d.X == x && d.Y == y {
					continue
				}
				filtered = append(filtered, d)
			}
			st.Decos = filtered
		}
	}
}
