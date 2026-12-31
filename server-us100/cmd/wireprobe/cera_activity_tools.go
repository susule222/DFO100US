package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const (
	ceraTitleChangeTicketTemplate    uint32 = 590005808 // [limited cube] The Neo: Awakened Ones Title Change Ticket
	ceraPlatinumTitleBoxTemplate     uint32 = 590705162 // [booster] 0.5% jackpot from 590005808 -> grants Title 500330554
	ceraPlatinumTitleEquipTemplate   uint32 = 500330554 // Platinum Title granted by 590705162
	ceraCreatureChangeTicketTemplate uint32 = 590005879 // [item change] Creature Change Ticket
	ceraAuraChangeTicketTemplate     uint32 = 590005906 // [item change] Aura Change Ticket
	ceraAvatarExpandTicketTemplate   uint32 = 590704238 // [avatar inventory expansion] 1
	ceraAvatarTransportStoneTemplate uint32 = 590704239 // [avatar transport stone] 14
)

type weightedTemplate struct {
	Template uint32
	Weight   uint32
	Special  bool
}

func pickWeightedTemplate(pool []weightedTemplate, seed uint64) weightedTemplate {
	var total uint64
	for _, opt := range pool {
		total += uint64(opt.Weight)
	}
	if total == 0 {
		return pool[0]
	}
	pick := seed % total
	var acc uint64
	for _, opt := range pool {
		acc += uint64(opt.Weight)
		if pick < acc {
			return opt
		}
	}
	return pool[0]
}

// Exact PVF [upgrade limit cube info] for 590005808 (00_title_change_ticket.stk):
//
//	[A condition item]: 500330545..500330548, 500330550..500330553
//	[result item]:      500330550..500330553 (24875 each), 590705162 (500)
var titleChangeConditionItems = map[uint32]bool{
	500330545: true, 500330546: true, 500330547: true, 500330548: true,
	500330550: true, 500330551: true, 500330552: true, 500330553: true,
}

var titleChangeResults = []weightedTemplate{
	{Template: 500330550, Weight: 24875},
	{Template: 500330551, Weight: 24875},
	{Template: 500330552, Weight: 24875},
	{Template: 500330553, Weight: 24875},
	{Template: ceraPlatinumTitleBoxTemplate, Weight: 500, Special: true},
}

const (
	ev615MythicTransformTicketTemplate uint32 = 50061233
)

func buildMythicTransformOutputs() map[uint32][]weightedTemplate {
	// Exact PVF [transformation mythology info] groups from stackable/50061001/50061233.stk.
	// Each group maps its [transformation input] Mythic equipment IDs to its [transformation output] pool (weight 100 each).
	accessorySpecialOutputs := []uint32{
		100312842, 100312843, 100312844, 100312845, 100312846, 100312847, 100312848, 100312849,
		100390336, 100390337, 100390338, 100390339, 100390340, 100390341, 100390342, 100390343,
	}
	armorGroups := [][]uint32{
		{100050897, 100050898, 100050899, 100050912, 100050900, 100050901, 100050902, 100050913, 100050903, 100050904, 100050905, 100050914, 100050906, 100050907, 100050908, 100050915, 100050909, 100050910, 100050911},
		{100060770, 100060771, 100060772, 100060785, 100060773, 100060774, 100060775, 100060786, 100060776, 100060777, 100060778, 100060787, 100060779, 100060780, 100060781, 100060788, 100060782, 100060783, 100060784},
		{100070711, 100070712, 100070713, 100070726, 100070714, 100070715, 100070716, 100070727, 100070717, 100070718, 100070719, 100070728, 100070720, 100070721, 100070722, 100070729, 100070723, 100070724, 100070725},
		{100080734, 100080735, 100080736, 100080749, 100080737, 100080738, 100080739, 100080750, 100080740, 100080741, 100080742, 100080751, 100080743, 100080744, 100080745, 100080752, 100080746, 100080747, 100080748},
		{100090536, 100090537, 100090538, 100090551, 100090539, 100090540, 100090541, 100090552, 100090542, 100090543, 100090544, 100090553, 100090545, 100090546, 100090547, 100090554, 100090548, 100090549, 100090550},
	}
	toWeighted := func(ids ...[]uint32) []weightedTemplate {
		var out []weightedTemplate
		for _, grp := range ids {
			for _, id := range grp {
				out = append(out, weightedTemplate{Template: id, Weight: 100})
			}
		}
		return out
	}
	table := make(map[uint32][]weightedTemplate, 111)
	for _, grp := range armorGroups {
		pool := toWeighted(grp, accessorySpecialOutputs)
		for _, id := range grp {
			table[id] = pool
		}
	}
	group6Armor := []uint32{
		100050897, 100050898, 100050899, 100050912,
		100060773, 100060774, 100060775, 100060786,
		100070717, 100070718, 100070719, 100070728,
		100080743, 100080744, 100080745, 100080752,
		100090548, 100090549, 100090550,
	}
	group6Pool := toWeighted(group6Armor, accessorySpecialOutputs)
	for _, id := range accessorySpecialOutputs {
		table[id] = group6Pool
	}
	return table
}

// Exact PVF [transformation input]/[transformation output] tables:
//   - 590005879 (creature_change.stk): Space 7 creatures 500990705..500990710 -> other 5 (w=1000 each)
//   - 590005906 (00_aura_change_ticket.stk): Space 1 auras 501590377/378 -> 377(49500)/378(49500)/379(500);
//     501590380/381 -> 380(49500)/381(49500)/382(500).
//   - 50061233 (Event 615 Mythic Transformation Ticket): Space 0 Mythic equipment ([except input item]).
var transformationItemTables = map[uint32]struct {
	Space       byte
	ExceptInput bool
	Outputs     map[uint32][]weightedTemplate
}{
	ev615MythicTransformTicketTemplate: {
		Space:       0,
		ExceptInput: true,
		Outputs:     buildMythicTransformOutputs(),
	},
	ceraCreatureChangeTicketTemplate: {
		Space: protocol.CreatureSpace,
		Outputs: map[uint32][]weightedTemplate{
			500990705: {{500990706, 1000, false}, {500990707, 1000, false}, {500990708, 1000, false}, {500990709, 1000, false}, {500990710, 1000, false}},
			500990706: {{500990705, 1000, false}, {500990707, 1000, false}, {500990708, 1000, false}, {500990709, 1000, false}, {500990710, 1000, false}},
			500990707: {{500990705, 1000, false}, {500990706, 1000, false}, {500990708, 1000, false}, {500990709, 1000, false}, {500990710, 1000, false}},
			500990708: {{500990705, 1000, false}, {500990706, 1000, false}, {500990707, 1000, false}, {500990709, 1000, false}, {500990710, 1000, false}},
			500990709: {{500990705, 1000, false}, {500990706, 1000, false}, {500990707, 1000, false}, {500990708, 1000, false}, {500990710, 1000, false}},
			500990710: {{500990705, 1000, false}, {500990706, 1000, false}, {500990707, 1000, false}, {500990708, 1000, false}, {500990709, 1000, false}},
		},
	},
	ceraAuraChangeTicketTemplate: {
		Space: 1,
		Outputs: map[uint32][]weightedTemplate{
			501590377: {{501590377, 49500, false}, {501590378, 49500, false}, {501590379, 500, true}},
			501590378: {{501590377, 49500, false}, {501590378, 49500, false}, {501590379, 500, true}},
			501590380: {{501590380, 49500, false}, {501590381, 49500, false}, {501590382, 500, true}},
			501590381: {{501590380, 49500, false}, {501590381, 49500, false}, {501590382, 500, true}},
		},
	},
}

// avatarInventoryExpandStep reports whether template is an [avatar inventory expansion]
// consumable (such as 590704238 from the Cash Shop Event tab) and how many slots
// (1 full 8-slot row matching DFO_unpacked.exe 0x14398b0b7) each use grants.
func avatarInventoryExpandStep(template uint32) (uint16, bool) {
	if template == ceraAvatarExpandTicketTemplate {
		return 8, true
	}
	return 0, false
}

type useLimitCubeReceipt struct {
	CubeSlot       uint16 `json:"cube_slot"`
	CubeTemplate   uint32 `json:"cube_template"`
	TargetSlot     uint16 `json:"target_slot"`
	TargetTemplate uint32 `json:"target_template"`
	ResultItemID   uint32 `json:"result_item_id"`
	ResultSlot     uint16 `json:"result_slot"`
	IsSpecial      bool   `json:"is_special"`
}

// handleUseLimitCube answers US v2.24 CMD 338 (0x152, ENUM_CMDPACKET_USE_LIMIT_CUBE)
// for 590005808 (The Neo: Awakened Ones Title Change Ticket).
func (w *worldSession) handleUseLimitCube(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleUseLimitCubeWithSeed(p, rawFrame, 0, false)
}

func (w *worldSession) handleUseLimitCubeWithSeed(p, rawFrame []byte, forcedSeed uint64, useForcedSeed bool) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeUseLimitCube(p)
	if err != nil {
		return nil, 0x13, err
	}
	if req.CubeTemplate != ceraTitleChangeTicketTemplate {
		return nil, 0x11, fmt.Errorf("unsupported limit cube template %d", req.CubeTemplate)
	}
	store := w.emblemStore()
	if store == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("use-limit-cube:%d:%x", w.role.ID, frameHash[:12])
	seed := binary.LittleEndian.Uint64(frameHash[:8])
	if useForcedSeed {
		seed = forcedSeed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec useLimitCubeReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"us224-use-limit-cube-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}
			cubeIdx := -1
			for i := range bag.Items {
				if bag.Items[i].Slot == req.CubeSlot && bag.Items[i].Amount > 0 {
					cubeIdx = i
					break
				}
			}
			if cubeIdx < 0 || bag.Items[cubeIdx].Template != req.CubeTemplate {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("title change ticket %d missing at slot %d", req.CubeTemplate, req.CubeSlot)}
			}
			targetIdx := -1
			for i := range bag.Equipment {
				if bag.Equipment[i].Slot == req.TargetSlot {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("target title missing at slot %d", req.TargetSlot)}
			}
			target := bag.Equipment[targetIdx]
			if !titleChangeConditionItems[target.Template] {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("item %d cannot use title change ticket %d", target.Template, req.CubeTemplate)}
			}
			if target.ItemLock != 0 {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: "locked title cannot be changed"}
			}

			rolled := pickWeightedTemplate(titleChangeResults, seed)
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			if bag.Items[cubeIdx].Amount > 1 {
				bag.Items[cubeIdx].Amount--
			} else {
				bag.Items = append(bag.Items[:cubeIdx], bag.Items[cubeIdx+1:]...)
			}

			bag.Equipment = append([]inventory.BagEquipment(nil), bag.Equipment...)
			resultSlot := req.TargetSlot
			if rolled.Template == ceraPlatinumTitleBoxTemplate {
				// 0.5% jackpot: remove source title and grant stackable Platinum Title Box 590705162 in consumables (65..120).
				bag.Equipment = append(bag.Equipment[:targetIdx], bag.Equipment[targetIdx+1:]...)
				occ := make(map[uint16]bool, len(bag.Items)+len(bag.Equipment))
				for _, it := range bag.Items {
					occ[it.Slot] = true
				}
				for _, eq := range bag.Equipment {
					occ[eq.Slot] = true
				}
				placed := false
				for i := range bag.Items {
					if bag.Items[i].Template == ceraPlatinumTitleBoxTemplate && bag.Items[i].Slot >= 65 && bag.Items[i].Slot <= 120 && bag.Items[i].Amount < 1000 {
						bag.Items[i].Amount++
						resultSlot = bag.Items[i].Slot
						placed = true
						break
					}
				}
				if !placed {
					for slot := uint16(65); slot <= 120; slot++ {
						if !occ[slot] {
							bag.Items = append(bag.Items, inventory.BagItem{Slot: slot, Template: ceraPlatinumTitleBoxTemplate, Amount: 1})
							resultSlot = slot
							placed = true
							break
						}
					}
				}
				if !placed {
					return nil, nil, emblemFlowRefusal{code: 0x04, reason: "consumable bag is full"}
				}
			} else {
				bag.Equipment[targetIdx].Template = rolled.Template
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			rec = useLimitCubeReceipt{
				CubeSlot:       req.CubeSlot,
				CubeTemplate:   req.CubeTemplate,
				TargetSlot:     req.TargetSlot,
				TargetTemplate: target.Template,
				ResultItemID:   rolled.Template,
				ResultSlot:     resultSlot,
				IsSpecial:      rolled.Special,
			}
			receiptJSON, merr := json.Marshal(rec)
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, receiptJSON, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x13, err
	}
	if !applied {
		if prior, rerr := store.CharacterEventReceipt(ctx, w.role.AccountID, w.role.ID, eventKey); rerr == nil {
			_ = json.Unmarshal(prior, &rec)
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x13, err
	}
	touched := map[uint16]bool{
		req.CubeSlot:   true,
		req.TargetSlot: true,
	}
	if rec.ResultSlot != 0 {
		touched[rec.ResultSlot] = true
	}
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(touched))
	for slot := range touched {
		rows = append(rows, space0RowFromBag(bagAfter, slot))
	}
	sort.Slice(rows, func(i, j int) bool {
		return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
	})
	upd0, err := protocol.US224InventoryUpdate(rows)
	if err != nil {
		return nil, 0x13, err
	}
	plan := []outboundPacket{
		{"use_limit_cube_inventory_updated", 0, 14, upd0},
		{"use_limit_cube_ack", 1, protocol.CmdUseLimitCube, protocol.UseLimitCubeSuccess(rec.ResultItemID, rec.ResultSlot, 1, rec.IsSpecial)},
	}
	return plan, 0, nil
}

type transformationItemReceipt struct {
	TicketSlot     uint16 `json:"ticket_slot"`
	TicketTemplate uint32 `json:"ticket_template"`
	TargetSpace    byte   `json:"target_space"`
	TargetSlot     uint16 `json:"target_slot"`
	BeforeTemplate uint32 `json:"before_template"`
	AfterTemplate  uint32 `json:"after_template"`
}

// handleTransformationItem answers US v2.24 CMD 874 (0x36a, ENUM_CMDPACKET_TRANSFORMATION_ITEM)
// for 590005879 (Creature Change Ticket) and 590005906 (Aura Change Ticket).
func (w *worldSession) handleTransformationItem(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleTransformationItemWithSeed(p, rawFrame, 0, false)
}

func (w *worldSession) handleTransformationItemWithSeed(p, rawFrame []byte, forcedSeed uint64, useForcedSeed bool) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeTransformationItem(p)
	if err != nil {
		return nil, 0x13, err
	}
	if req.TargetSpace != 0 && req.TargetSpace != 1 && req.TargetSpace != protocol.CreatureSpace {
		return nil, 0x13, fmt.Errorf("unsupported transformation target space %d", req.TargetSpace)
	}
	store := w.emblemStore()
	if store == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("transform-item:%d:%x", w.role.ID, frameHash[:12])
	seed := binary.LittleEndian.Uint64(frameHash[:8])
	if useForcedSeed {
		seed = forcedSeed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec transformationItemReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"us224-transform-item-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}
			ticketIdx := -1
			for i := range bag.Items {
				if bag.Items[i].Slot == req.TicketSlot && bag.Items[i].Amount > 0 {
					ticketIdx = i
					break
				}
			}
			if ticketIdx < 0 {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("change ticket missing at slot %d", req.TicketSlot)}
			}
			ticketTpl := bag.Items[ticketIdx].Template
			spec, ok := transformationItemTables[ticketTpl]
			if !ok {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("unsupported transformation ticket %d", ticketTpl)}
			}
			if spec.Space != req.TargetSpace {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("ticket %d expects space %d, got %d", ticketTpl, spec.Space, req.TargetSpace)}
			}

			var targetList *[]inventory.BagEquipment
			switch req.TargetSpace {
			case 0:
				bag.Equipment = append([]inventory.BagEquipment(nil), bag.Equipment...)
				targetList = &bag.Equipment
			case 1:
				bag.Avatars = append([]inventory.BagEquipment(nil), bag.Avatars...)
				targetList = &bag.Avatars
			default:
				bag.Creatures = append([]inventory.BagEquipment(nil), bag.Creatures...)
				targetList = &bag.Creatures
			}
			targetIdx := -1
			for i := range *targetList {
				if (*targetList)[i].Slot == req.TargetSlot {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("transformation target missing at space=%d slot=%d", req.TargetSpace, req.TargetSlot)}
			}
			target := &(*targetList)[targetIdx]
			if req.TargetTemplate != 0 && target.Template != req.TargetTemplate {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("target template mismatch: have %d, req %d", target.Template, req.TargetTemplate)}
			}
			if target.ItemLock != 0 {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: "locked item cannot be transformed"}
			}
			outputs, allowed := spec.Outputs[target.Template]
			if !allowed || len(outputs) == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("item %d cannot be transformed by ticket %d", target.Template, ticketTpl)}
			}
			if spec.ExceptInput {
				filtered := make([]weightedTemplate, 0, len(outputs))
				for _, opt := range outputs {
					if opt.Template != target.Template {
						filtered = append(filtered, opt)
					}
				}
				if len(filtered) == 0 {
					return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("no alternate output for item %d", target.Template)}
				}
				outputs = filtered
			}

			before := target.Template
			rolled := pickWeightedTemplate(outputs, seed)
			target.Template = rolled.Template

			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			if bag.Items[ticketIdx].Amount > 1 {
				bag.Items[ticketIdx].Amount--
			} else {
				bag.Items = append(bag.Items[:ticketIdx], bag.Items[ticketIdx+1:]...)
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			rec = transformationItemReceipt{
				TicketSlot:     req.TicketSlot,
				TicketTemplate: ticketTpl,
				TargetSpace:    req.TargetSpace,
				TargetSlot:     req.TargetSlot,
				BeforeTemplate: before,
				AfterTemplate:  rolled.Template,
			}
			receiptJSON, merr := json.Marshal(rec)
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, receiptJSON, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x13, err
	}
	if !applied {
		if prior, rerr := store.CharacterEventReceipt(ctx, w.role.AccountID, w.role.ID, eventKey); rerr == nil {
			_ = json.Unmarshal(prior, &rec)
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x13, err
	}
	space0Rows := [][protocol.CurrentItemRecordSize]byte{space0RowFromBag(bagAfter, req.TicketSlot)}
	if req.TargetSpace == 0 && req.TargetSlot != req.TicketSlot {
		space0Rows = append(space0Rows, space0RowFromBag(bagAfter, req.TargetSlot))
		sort.Slice(space0Rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(space0Rows[i][:]) < binary.LittleEndian.Uint16(space0Rows[j][:])
		})
	}
	upd0, err := protocol.US224InventoryUpdate(space0Rows)
	if err != nil {
		return nil, 0x13, err
	}
	var plan []outboundPacket
	plan = append(plan, outboundPacket{"transform_item_ticket_updated", 0, 14, upd0})
	switch req.TargetSpace {
	case 0:
		// Target equipment updated in Space 0 NOTI 14 above.
	case 1:
		avInv, aerr := protocol.US224AvatarRestoreWithEmblems(bagAfter.AvatarCapacity(), bagAfter.AvatarRows(), bagAfter.AvatarEmblemMap())
		if aerr != nil {
			return nil, 0x13, aerr
		}
		plan = append(plan, outboundPacket{"transform_item_avatar_restored", 0, 13, avInv})
	default:
		if ciPayload, cerr := inventory.CreatureInfoPayload(saved.State); cerr == nil && len(ciPayload) > 0 {
			plan = append(plan, outboundPacket{"transform_item_creature_info", 0, protocol.NotiCreatureInfo, ciPayload})
		}
		crInv, cerr := inventory.CreaturePayload(saved.State)
		if cerr != nil {
			return nil, 0x13, cerr
		}
		plan = append(plan, outboundPacket{"transform_item_creature_restored", 0, 13, crInv})
	}
	plan = append(plan, outboundPacket{"transform_item_ack", 1, protocol.CmdTransformationItem, protocol.TransformationItemSuccess(req.TargetSpace, req.TargetSlot, 0)})
	return plan, 0, nil
}

// handleCargoTransportItem answers US v2.24 CMD 549 (0x225, ENUM_CMDPACKET_CARGO_TRANSPORT_ITEM):
//   - space 0: Transcendent Stone transfer of Space 0 equipment into the shared Account Vault (space 0x0c)
//   - space 1: 590704239 (Transcendent Stone [Avatar]) moving an Avatar from Space 1 into the Account Vault
//   - space 2: TransAndReseal window transfer of Space 0 equipment directly to another character on the account
func (w *worldSession) handleCargoTransportItem(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleCargoTransportItemWithEvent(p, rawFrame, nil)
}

func (w *worldSession) handleCargoTransportItemWithEvent(p, rawFrame []byte, event func(map[string]any)) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeCargoTransportItem(p)
	if err != nil {
		return nil, 0x13, err
	}
	switch req.TargetSpace {
	case 0:
		return w.handleCargoTransportEquipment(req, rawFrame)
	case 1:
		// handled below
	case 2:
		return w.handleTransAndResealTransfer(req, rawFrame, event)
	default:
		return nil, 0x11, fmt.Errorf("unsupported cargo transport target space %d", req.TargetSpace)
	}
	if w == nil || w.vaults == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("vault service unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("cargo-transport:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	saved, rec, _, err := w.vaults.TransportAvatarToAccountVault(ctx, w.role, eventKey, req.StoneSlot, ceraAvatarTransportStoneTemplate, req.TargetSlot)
	if err != nil {
		var ctErr inventory.CargoTransportError
		if errors.As(err, &ctErr) {
			return nil, ctErr.Code, err
		}
		return nil, 0x13, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x13, err
	}
	upd0, err := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{space0RowFromBag(bagAfter, req.StoneSlot)})
	if err != nil {
		return nil, 0x13, err
	}
	avInv, err := protocol.US224AvatarRestoreWithEmblems(bagAfter.AvatarCapacity(), bagAfter.AvatarRows(), bagAfter.AvatarEmblemMap())
	if err != nil {
		return nil, 0x13, err
	}
	accVaultInv, err := w.vaults.AccountVaultRestorePayload(ctx, w.role.AccountID)
	if err != nil {
		return nil, 0x13, err
	}
	plan := []outboundPacket{
		{"cargo_transport_stone_updated", 0, 14, upd0},
		{"cargo_transport_avatar_restored", 0, 13, avInv},
		{"cargo_transport_account_vault_restored", 0, 13, accVaultInv},
		{"cargo_transport_ack", 1, protocol.CmdCargoTransportItem, protocol.CargoTransportItemSuccess(
			req.StoneSlot, req.TargetSlot, rec.RemainingStoneCount, rec.DestVaultSlot, req.TargetSpace,
		)},
	}
	return plan, 0, nil
}

func (w *worldSession) handleCargoTransportEquipment(req protocol.CargoTransportItemRequest, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.vaults == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("vault service unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("cargo-transport-eq:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	saved, rec, _, err := w.vaults.TransportEquipmentToAccountVault(ctx, w.role, eventKey, req.StoneSlot, req.TargetSlot)
	if err != nil {
		var ctErr inventory.CargoTransportError
		if errors.As(err, &ctErr) {
			return nil, ctErr.Code, err
		}
		return nil, 0x11, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x11, err
	}
	rows := [][protocol.CurrentItemRecordSize]byte{space0RowFromBag(bagAfter, req.TargetSlot)}
	if req.StoneSlot != req.TargetSlot {
		rows = append(rows, space0RowFromBag(bagAfter, req.StoneSlot))
	}
	upd0, err := protocol.US224InventoryUpdate(rows)
	if err != nil {
		return nil, 0x11, err
	}
	accVaultInv, err := w.vaults.AccountVaultRestorePayload(ctx, w.role.AccountID)
	if err != nil {
		return nil, 0x11, err
	}
	// ACK 549 must precede NOTI 14 because the client handler (0x1435ff366)
	// looks up the equipment at targetSlot in the bag before moving it to space 0x0c.
	plan := []outboundPacket{
		{"cargo_transport_ack", 1, protocol.CmdCargoTransportItem, protocol.CargoTransportItemSuccess(
			req.StoneSlot, req.TargetSlot, rec.RemainingStoneCount, rec.DestVaultSlot, 0,
		)},
		{"cargo_transport_equipment_updated", 0, 14, upd0},
		{"cargo_transport_account_vault_restored", 0, 13, accVaultInv},
	}
	return plan, 0, nil
}

type equipTransferReceipt struct {
	TargetID   int64  `json:"target_id"`
	TargetName string `json:"target_name"`
	Template   uint32 `json:"template"`
	DestSlot   uint16 `json:"dest_slot"`
}

func (w *worldSession) handleTransAndResealTransfer(req protocol.CargoTransportItemRequest, rawFrame []byte, event func(map[string]any)) ([]outboundPacket, uint16, error) {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("character storage unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	roles, err := w.characters.Store.Characters(ctx, w.account)
	if err != nil {
		return nil, 0x11, err
	}
	if uint64(req.TargetArg) >= uint64(len(roles)) {
		return nil, 0x11, fmt.Errorf("target character index %d out of range (%d)", req.TargetArg, len(roles))
	}
	target := roles[req.TargetArg]
	if target.ID == w.role.ID || target.AccountID != w.account {
		return nil, 0x11, fmt.Errorf("invalid target character for equipment transfer")
	}

	var eqSpan [2]uint16
	if w.loot != nil {
		eqSpan = w.loot.BagRules.EquipmentSlots
	}
	if eqSpan[0] == 0 || eqSpan[1] < eqSpan[0] {
		eqSpan = [2]uint16{9, 64}
	}

	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("equip-transfer:%d:%x", w.role.ID, frameHash[:12])
	var rec equipTransferReceipt
	fromSaved, _, applied, err := w.characters.Store.CommitCharacterTransfer(
		ctx,
		w.account,
		w.role.ID,
		target.ID,
		w.role.ConfigVersion,
		eventKey,
		"US224-transandreseal-transfer-v1",
		func(from, to storage.Character) (json.RawMessage, json.RawMessage, json.RawMessage, error) {
			fromBag, err := inventory.ReadBag(from.State)
			if err != nil {
				return nil, nil, nil, inventory.CargoTransportError{Code: 0x11, Msg: err.Error()}
			}
			toBag, err := inventory.ReadBag(to.State)
			if err != nil {
				return nil, nil, nil, inventory.CargoTransportError{Code: 0x11, Msg: err.Error()}
			}
			eqIdx := -1
			for i := range fromBag.Equipment {
				if fromBag.Equipment[i].Slot == req.TargetSlot {
					eqIdx = i
					break
				}
			}
			if eqIdx < 0 {
				return nil, nil, nil, inventory.CargoTransportError{Code: 0x11, Msg: fmt.Sprintf("equipment missing at slot %d", req.TargetSlot)}
			}
			eq := fromBag.Equipment[eqIdx]
			if eq.ItemLock != 0 {
				return nil, nil, nil, inventory.CargoTransportError{Code: 0xd6, Msg: "locked equipment cannot be transferred"}
			}
			occupied := make(map[uint16]bool, len(toBag.Items)+len(toBag.Equipment))
			for _, it := range toBag.Items {
				occupied[it.Slot] = true
			}
			for _, it := range toBag.Equipment {
				occupied[it.Slot] = true
			}
			destSlot := uint16(0xffff)
			for slot := eqSpan[0]; slot <= eqSpan[1]; slot++ {
				if !occupied[slot] {
					destSlot = slot
					break
				}
			}
			if destSlot == 0xffff {
				return nil, nil, nil, inventory.CargoTransportError{Code: 0x04, Msg: "target character equipment bag is full"}
			}
			moved := eq
			moved.Slot = destSlot
			moved.MagicSeal = eq.MagicSeal.Clone()
			if eq.EmblemSockets != nil {
				emb := *eq.EmblemSockets
				moved.EmblemSockets = &emb
			}
			fromBag.Equipment = append([]inventory.BagEquipment(nil), fromBag.Equipment...)
			fromBag.Equipment = append(fromBag.Equipment[:eqIdx], fromBag.Equipment[eqIdx+1:]...)
			toBag.Equipment = append([]inventory.BagEquipment(nil), toBag.Equipment...)
			toBag.Equipment = append(toBag.Equipment, moved)

			fromState, err := inventory.SaveBag(from.State, fromBag)
			if err != nil {
				return nil, nil, nil, err
			}
			toState, err := inventory.SaveBag(to.State, toBag)
			if err != nil {
				return nil, nil, nil, err
			}
			rec = equipTransferReceipt{
				TargetID:   to.ID,
				TargetName: to.Name,
				Template:   eq.Template,
				DestSlot:   destSlot,
			}
			raw, err := json.Marshal(rec)
			return fromState, toState, raw, err
		},
	)
	if err != nil {
		var ctErr inventory.CargoTransportError
		if errors.As(err, &ctErr) {
			return nil, ctErr.Code, err
		}
		return nil, 0x11, err
	}
	if !applied {
		if prior, rerr := w.characters.Store.CharacterEventReceipt(ctx, w.account, w.role.ID, eventKey); rerr == nil && len(prior) > 0 {
			_ = json.Unmarshal(prior, &rec)
		}
	}
	fromSaved.WireID = w.role.WireID
	w.role = fromSaved

	bagAfter, err := inventory.ReadBag(fromSaved.State)
	if err != nil {
		return nil, 0x11, err
	}
	upd0, err := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{space0RowFromBag(bagAfter, req.TargetSlot)})
	if err != nil {
		return nil, 0x11, err
	}
	if event != nil {
		event(map[string]any{
			"kind":         "equipment_transfer_committed",
			"character_id": w.role.ID,
			"target_id":    rec.TargetID,
			"target_name":  rec.TargetName,
			"template":     rec.Template,
			"dest_slot":    rec.DestSlot,
			"applied":      applied,
		})
	}
	plan := []outboundPacket{
		{"equipment_transfer_source_updated", 0, 14, upd0},
		{"cargo_transport_ack", 1, protocol.CmdCargoTransportItem, protocol.CargoTransportItemSuccess(
			0, req.TargetSlot, 0, 0, 2,
		)},
	}
	return plan, 0, nil
}

func space0RowFromBag(b inventory.Bag, slot uint16) [protocol.CurrentItemRecordSize]byte {
	for _, it := range b.Items {
		if it.Slot == slot {
			row := protocol.OrdinaryItem(it.Slot, it.Template, it.Amount)
			if it.SortLocked {
				row[protocol.ItemSortLockOffset] = 1
			}
			return row
		}
	}
	for _, eq := range b.Equipment {
		if eq.Slot == slot {
			return inventory.EquipmentRow(eq)
		}
	}
	return protocol.EmptySlotItem(slot)
}

func addEquipmentSlots(b inventory.Bag, span [2]uint16, template, count uint32) (inventory.Bag, error) {
	if count == 0 {
		return b, fmt.Errorf("invalid equipment quantity")
	}
	lo, hi := span[0], span[1]
	if lo == 0 || hi < lo {
		lo, hi = 9, 64
	}
	occ := make(map[uint16]bool, len(b.Items)+len(b.Equipment))
	for _, it := range b.Items {
		occ[it.Slot] = true
	}
	for _, eq := range b.Equipment {
		occ[eq.Slot] = true
	}
	var free []uint16
	for slot := lo; slot <= hi && len(free) < int(count); slot++ {
		if !occ[slot] {
			free = append(free, slot)
		}
	}
	if len(free) < int(count) {
		return b, fmt.Errorf("equipment bag is full")
	}
	b.Equipment = append([]inventory.BagEquipment(nil), b.Equipment...)
	for _, slot := range free {
		b.Equipment = append(b.Equipment, inventory.BagEquipment{Slot: slot, Template: template})
	}
	return b, nil
}
