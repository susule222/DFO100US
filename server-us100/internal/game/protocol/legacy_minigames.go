package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	EventIDAradPass         uint32 = 516
	EventIDLotus            uint32 = 618
	EventIDNewCharacterPass uint32 = 802
	EventIDWisdomSimulator  uint32 = 4165
	CmdAradRoyalSelection   uint16 = 681
	CmdNewCharacterPass     uint16 = 1832
	NotiAradPassMain        uint16 = 2216
	NotiAradPassExtra       uint16 = 2217
	NotiNewCharacterPass    uint16 = 2104
	NotiWisdomSimulatorMain uint16 = 1902
	NotiWisdomSimulatorAux  uint16 = 1903
	NotiLotusProgress       uint16 = 2160
	LotusTokenTemplate      uint32 = 10325969
	LotusFinalBoxTemplate   uint32 = 10325974
	LotusTokenSpaceSlot     uint16 = 10 // after Danji and Halloween slots
)

// legacyEventSize accepts an exact native body or the zero-filled tail of
// the next 8-byte block. It intentionally rejects arbitrary zero extensions.
func legacyEventSize(p []byte, n int) bool {
	return legacyEventAlignedSize(p, n, 8)
}

// CMD681 selects cipher slot 9 (AREA, 16-byte wire alignment), unlike
// CMD680's 8-byte slot. Decode each native action's known field width; never
// trim trailing zero words, which may be genuine fields (e.g. menu index 0).
func legacyEventQuerySize(p []byte, n int) bool {
	return legacyEventAlignedSize(p, n, 16)
}

func legacyEventAlignedSize(p []byte, n, align int) bool {
	if len(p) != n && len(p) != (n+align-1)&^(align-1) {
		return false
	}
	for _, b := range p[n:] {
		if b != 0 {
			return false
		}
	}
	return true
}

type AradPassUIAction struct {
	Action, Index uint32
}

func DecodeAradPassUIAction(cmd uint16, p []byte) (AradPassUIAction, error) {
	var x AradPassUIAction
	// 14054E590 -> CMD680 [516, action, index]. The UI writes 0 as
	// the aggregate button's index. A packet is not itself a grant.
	// 14054CF90 -> CMD681 [516, 5/6] (equipment), separate from the
	// selector popup's CMD681 [516, 1, selector] and CMD680 [516, 3].
	switch {
	case cmd == 680 && legacyEventSize(p, 12) && binary.LittleEndian.Uint32(p) == EventIDAradPass:
		x.Action, x.Index = binary.LittleEndian.Uint32(p[4:]), binary.LittleEndian.Uint32(p[8:])
		return x, nil
	case cmd == 681 && legacyEventQuerySize(p, 8) && binary.LittleEndian.Uint32(p) == EventIDAradPass:
		x.Action = binary.LittleEndian.Uint32(p[4:])
		if x.Action == 5 || x.Action == 6 {
			return x, nil
		}
	}
	return AradPassUIAction{}, fmt.Errorf("invalid Arad Pass action")
}

// DecodeAradRoyalSelection reads the three u32s sent by the original
// SetPassCharConfirm popup (0x140e3d2db). Selector is the menu tree value,
// NOT an authenticated character ID or necessarily a displayed position.
func DecodeAradRoyalSelection(cmd uint16, p []byte) (uint32, error) {
	if cmd == CmdAradRoyalSelection && legacyEventQuerySize(p, 12) &&
		binary.LittleEndian.Uint32(p) == EventIDAradPass && binary.LittleEndian.Uint32(p[4:]) == 1 {
		if selector := binary.LittleEndian.Uint32(p[8:]); selector != AradRoyalNoSelector {
			return selector, nil
		}
	}
	return 0, fmt.Errorf("invalid Arad Pass Royal character selection")
}

// AradPassClaimIntent describes CMD680, not the menu actions on CMD681.
// Index 0 is a batch for a single track, not a purchase or a request to
// claim all tracks. The per-row sender uses displayed reward levels for
// the Free and Plus tracks; these are not the compact EVT row slots.
type AradPassClaimIntent struct {
	Track uint32
	Level uint32 // zero for a batch
}

func DecodeAradPassClaimIntent(cmd uint16, p []byte) (AradPassClaimIntent, error) {
	a, err := DecodeAradPassUIAction(cmd, p)
	if err != nil || cmd != 680 || a.Action > 2 {
		return AradPassClaimIntent{}, fmt.Errorf("unsupported Arad Pass claim")
	}
	// 0x14054CF03/2B/3A: category 0/2/1, always with index 0 (batch).
	// Individual per-row claims use display levels on all three tracks (0/1/2, e.g., [516, 2, 10] for Royal Lv.10).
	return AradPassClaimIntent{Track: a.Action, Level: a.Index}, nil
}

// DecodeAradPassMileageBuy reads the BuyPassExp popup confirmation CMD 681 [516, 3, buyCount]
// (0x140c0e4a6..0x140c0e505), padded to 16 bytes for cipher slot 9.
func DecodeAradPassMileageBuy(cmd uint16, p []byte) (count uint32, err error) {
	if cmd != CmdEventQuery || !legacyEventQuerySize(p, 12) ||
		binary.LittleEndian.Uint32(p) != EventIDAradPass || binary.LittleEndian.Uint32(p[4:]) != 3 {
		return 0, fmt.Errorf("invalid Arad Pass mileage EXP purchase command")
	}
	count = binary.LittleEndian.Uint32(p[8:])
	if count == 0 || count > 500 {
		return 0, fmt.Errorf("invalid Arad Pass mileage EXP purchase count %d", count)
	}
	return count, nil
}

// DecodeBlitzLevelClaim is CMD680 [802, track, display level], confirmed
// at 0x140DF36A0/0x140638DF0. The aggregate button sends one request per
// track with level 0. The current US archive has only tracks 0 and 1; an
// alternate UI's track 2 is not authorized by that archive.
func DecodeBlitzLevelClaim(cmd uint16, p []byte) (track, level uint32, err error) {
	if cmd != CmdEventAction || !legacyEventSize(p, 12) || binary.LittleEndian.Uint32(p) != EventIDNewCharacterPass {
		return 0, 0, fmt.Errorf("invalid 802 level reward command")
	}
	track, level = binary.LittleEndian.Uint32(p[4:]), binary.LittleEndian.Uint32(p[8:])
	if track > 1 || level > 40 {
		return 0, 0, fmt.Errorf("unsupported 802 reward track or level")
	}
	return track, level, nil
}

type NewCharacterPassUIAction struct {
	Action byte
	Args   [2]uint32
}

// DecodeNewCharacterPassUIAction uses CMD1832's packed u8 prefix. Reusing
// DecodeEventCommand for this packet would read the Event ID at offset zero
// and shift the actual operands by a byte.
func DecodeNewCharacterPassUIAction(p []byte) (NewCharacterPassUIAction, error) {
	if !legacyEventSize(p, 13) || binary.LittleEndian.Uint32(p[1:5]) != EventIDNewCharacterPass {
		return NewCharacterPassUIAction{}, fmt.Errorf("invalid New Character Pass action")
	}
	return NewCharacterPassUIAction{Action: p[0], Args: [2]uint32{binary.LittleEndian.Uint32(p[5:9]), binary.LittleEndian.Uint32(p[9:13])}}, nil
}

// DecodeBlitzCharacterSelection is the 0x68A confirmation's CMD681
// [802, 1, selector]. 0x140DEAC89 checks UI action 0x0d and the writer
// subtracts 0x0c for the numeric subaction. The selector is a roster node
// value, not a database character ID, and -1 cannot select a character.
func DecodeBlitzCharacterSelection(cmd uint16, p []byte) (uint32, error) {
	if cmd != 681 || !legacyEventSize(p, 12) || binary.LittleEndian.Uint32(p) != EventIDNewCharacterPass ||
		binary.LittleEndian.Uint32(p[4:]) != 1 {
		return 0, fmt.Errorf("invalid 802 character selection envelope")
	}
	selector := binary.LittleEndian.Uint32(p[8:])
	if selector == BlitzNoSelector {
		return 0, fmt.Errorf("invalid 802 character selector")
	}
	return selector, nil
}

// DecodeBlitzMissionEXPClaim is the 0x140DF2317 daily/weekly button
// request: CMD681 [802, 4, tab, mission ID], four u32s. It is not the
// shared CMD1832 registration/action envelope or a level reward request.
func DecodeBlitzMissionEXPClaim(cmd uint16, p []byte) (weekly bool, id uint32, err error) {
	if cmd != 681 || len(p) != 16 || binary.LittleEndian.Uint32(p) != EventIDNewCharacterPass ||
		binary.LittleEndian.Uint32(p[4:]) != 4 {
		return false, 0, fmt.Errorf("invalid 802 mission EXP claim command")
	}
	tab, id := binary.LittleEndian.Uint32(p[8:]), binary.LittleEndian.Uint32(p[12:])
	if tab > 1 || id == 0 || id > 255 {
		return false, 0, fmt.Errorf("invalid 802 mission tab or ID")
	}
	return tab == 1, id, nil
}

// CMD 1832 is shared by two event objects. The native Adventure sender at
// 0x140B7E750 writes u8 action + event 475 + two zero u32s. A packet from
// the 802 sender has the same width, but must not finish Adventure tutorials.
func DecodeAradAdventureTutorialAction(p []byte) (byte, error) {
	if !legacyEventSize(p, 13) || binary.LittleEndian.Uint32(p[1:5]) != 475 ||
		binary.LittleEndian.Uint32(p[5:9]) != 0 || binary.LittleEndian.Uint32(p[9:13]) != 0 {
		return 0, fmt.Errorf("invalid Adventure tutorial event envelope")
	}
	return p[0], nil
}

type LotusUIOp uint8

const (
	LotusStart LotusUIOp = iota
	LotusChoice
	LotusLeave
)

type LotusUIAction struct {
	Mode      uint8 // 1=normal; 2=infinite
	Op        LotusUIOp
	Selection uint32 // only present on choice; not a server-verified result
}

// 1404BA4A0 (start), 1404BA420 (choice), 1404BA3C0 (leave) use paired
// normal/infinite action words. 1405FAA60 advances the local round on choice.
func DecodeLotusUIAction(p []byte) (LotusUIAction, error) {
	var r LotusUIAction
	if len(p) < 8 || binary.LittleEndian.Uint32(p) != EventIDLotus {
		return r, fmt.Errorf("invalid Lotus action header")
	}
	action := binary.LittleEndian.Uint32(p[4:])
	if action > 5 {
		return r, fmt.Errorf("unknown Lotus action %d", action)
	}
	r.Mode, r.Op = uint8(action/3+1), LotusUIOp(action%3)
	width := 8
	if r.Op == LotusChoice {
		width = 12
	}
	if !legacyEventQuerySize(p, width) {
		return LotusUIAction{}, fmt.Errorf("invalid Lotus action size or padding")
	}
	if r.Op == LotusChoice {
		r.Selection = binary.LittleEndian.Uint32(p[8:])
	}
	return r, nil
}

// LotusProgress follows the 40-byte NOTI 2160 registered by 0x1404BA040.
// The reader at 0x1404B9E90 derives the UI's six normal result markers from
// the side bytes at 7..12 and the paired history bytes at 13..24. Unseen
// future sides, all unrelated bytes and the disabled infinite mode stay zero.
func LotusProgress(normalLeft uint16, passed uint8, sides [6]byte, marks [6][2]bool) ([40]byte, error) {
	var p [40]byte
	if passed > 6 {
		return p, fmt.Errorf("invalid Lotus progress")
	}
	binary.LittleEndian.PutUint16(p[2:4], normalLeft)
	p[5] = passed
	for i, pair := range marks {
		if !pair[0] && !pair[1] {
			continue
		}
		if sides[i] > 1 || i > int(passed) {
			return [40]byte{}, fmt.Errorf("invalid Lotus normal history")
		}
		p[7+i] = sides[i]
		for side, selected := range pair {
			if selected {
				p[13+2*i+side] = 1
			}
		}
	}
	return p, nil
}

// ACK681 calls Event 618 vtable+0x40 (0x1404BA320): params[0] selects the
// start/choice for each mode: normal 0/1, infinite 3/4. 2/5 have no client
// transition; the ordinary leave response uses its existing no-op envelope.
// Choice passes side and result to 0x1405FAAE0.
// Never put any unplayed round's answer into the result payload.
func LotusAck(r LotusUIAction, passed bool) ([]byte, error) {
	if r.Mode < 1 || r.Mode > 2 || r.Op > LotusLeave || (r.Op == LotusChoice && r.Selection > 1) ||
		(r.Op != LotusChoice && (r.Selection != 0 || passed)) {
		return nil, fmt.Errorf("invalid Lotus acknowledgement")
	}
	params := [10]uint32{uint32(r.Mode-1)*3 + uint32(r.Op), r.Selection}
	if passed {
		params[2] = 1
	}
	return EventActionSuccess(EventIDLotus, params), nil
}

// LotusProgressWithInfiniteQuota sets the mode-2 remaining chances read
// at 0x1404BA14F. It is kept separate for callers that have no best score.
func LotusProgressWithInfiniteQuota(p [40]byte, left uint16) ([40]byte, error) {
	if left > 50 || p[26] != 0 || p[27] != 0 {
		return [40]byte{}, fmt.Errorf("invalid Lotus infinite quota projection")
	}
	binary.LittleEndian.PutUint16(p[26:28], left)
	return p, nil
}

// LotusProgressWithInfiniteHome projects two fields into a normal NOTI2160
// body: the remaining chances, and the settled personal best. 0x1404BA0E0
// reads the latter and 0x140604274 puts it in the mode-2 record widget.
// This projection is for opening the candidate window, not resuming or
// closing a round. In particular, it deliberately leaves +0x20 untouched.
func LotusProgressWithInfiniteHome(p [40]byte, left uint16, best uint8) ([40]byte, error) {
	if best > 50 || binary.LittleEndian.Uint32(p[36:]) != 0 {
		return [40]byte{}, fmt.Errorf("invalid Lotus infinite personal best projection")
	}
	out, err := LotusProgressWithInfiniteQuota(p, left)
	if err != nil {
		return [40]byte{}, err
	}
	binary.LittleEndian.PutUint32(out[36:], uint32(best))
	return out, nil
}

type LotusInfiniteChoiceResponse uint8

const (
	LotusInfiniteContinue LotusInfiniteChoiceResponse = iota + 1
	LotusInfiniteWrongChoice
)

// LotusInfiniteChoiceAck encodes the two confirmed client transitions only.
// A false [4,side,0] is a wrong choice, not a timeout or a perfect finish.
// A true [4,side,1] unconditionally continues the original mode-2 client.
func LotusInfiniteChoiceAck(r LotusUIAction, result LotusInfiniteChoiceResponse) ([]byte, error) {
	if r.Mode != 2 || r.Op != LotusChoice || (result != LotusInfiniteContinue && result != LotusInfiniteWrongChoice) {
		return nil, fmt.Errorf("unsupported Lotus infinite choice outcome")
	}
	return LotusAck(r, result == LotusInfiniteContinue)
}

func LotusTokenUpdate(count uint32) ([]byte, error) {
	row := EmptySlotItem(LotusTokenSpaceSlot)
	if count > 0 {
		row = OrdinaryItem(LotusTokenSpaceSlot, LotusTokenTemplate, count)
	}
	return US224DanjiInventory([][CurrentItemRecordSize]byte{row})
}

// 141138650 writes Event 4165 followed by its UI-provided u32 vector. This
// decoder is limited to the one-word envelope, not the whole sender. Reject
// wider requests until their specific callsite, meaning and size are known.
func DecodeWisdomSimulatorAction(p []byte) (uint32, error) {
	if !legacyEventQuerySize(p, 8) || binary.LittleEndian.Uint32(p) != EventIDWisdomSimulator {
		return 0, fmt.Errorf("invalid Wisdom Simulator action")
	}
	return binary.LittleEndian.Uint32(p[4:]), nil
}
