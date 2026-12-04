package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	EventIDPixelWarrior   uint32 = 617
	NotiPixelSnapshot     uint16 = 2157
	CmdPixelSelectionList uint16 = 1953
	PixelSnapshotSize            = 0xc5c
	PixelRefreshAction    uint32 = 10
	PixelEquipmentAction  uint32 = 2
	PixelPlayerKOReport   uint32 = 3
	PixelMonsterReport    uint32 = 4
	PixelMedicineRefill   uint32 = 0
	PixelMedicineUse      uint32 = 11
)

type PixelEquipmentRequest struct {
	Slot, LocalItem uint16
}

// DecodePixelEquipmentRequest reads the native target slot and chosen local
// item, not index/quantity in a bag. The equipment dialog uses the selected
// vector entry internally; 0x14042761F copies the {ID,amount} pair and
// 0x1404546AA sends its first dword through 0x1404244E0.
func DecodePixelEquipmentRequest(cmd uint16, p []byte) (PixelEquipmentRequest, error) {
	a, err := DecodePixelUIAction(p)
	if err != nil || cmd != CmdEventQuery || a.Action != PixelEquipmentAction ||
		a.Args[0] >= 4 || a.Args[1] == 0 || a.Args[1] > 65535 {
		return PixelEquipmentRequest{}, fmt.Errorf("invalid Pixel equipment intent")
	}
	return PixelEquipmentRequest{Slot: uint16(a.Args[0]), LocalItem: uint16(a.Args[1])}, nil
}

// PixelEquipmentACK requires no unknown callback operands: action 2 is
// outside the Event617 success callback jump table at 0x140423F4C.
func PixelEquipmentACK() []byte {
	return EventActionSuccess(EventIDPixelWarrior, [10]uint32{PixelEquipmentAction})
}

// DecodePixelMonsterReport reads the authored monster ID, not a unique
// scene instance, result receipt or authorized combat action. At
// 0x140476DE6..0x140476E31 the local type-5 object's HP reaches zero and
// its +0x68 ID is sent by 0x1404246A0. Type 4 sends a different action (3).
func DecodePixelMonsterReport(cmd uint16, p []byte) (uint32, error) {
	a, err := DecodePixelUIAction(p)
	if err != nil || cmd != CmdEventQuery || a.Action != PixelMonsterReport {
		return 0, fmt.Errorf("invalid Pixel monster result report")
	}
	return a.Args[0], nil // source monster ID 0 is valid
}

// PixelMonsterReportACK is the ignored-success callback for action 4
// (0x140423F4C goes to the default before the jump table). Progress is
// carried by NOTI2157 instead of invented ACK operands.
func PixelMonsterReportACK() []byte {
	return EventActionSuccess(EventIDPixelWarrior, [10]uint32{PixelMonsterReport})
}

// HP zero on the original type-4 actor calls 0x140424560 after clamping
// local HP at 0x140476de6. The writer emits only [617,3]. A success ACK
// falls below the callback's action-5 jump table; it does not revive or heal.
func PixelPlayerKOACK() []byte {
	return EventActionSuccess(EventIDPixelWarrior, [10]uint32{PixelPlayerKOReport})
}

type PixelMedicineRequest struct {
	Refill    bool
	LocalItem uint16
}

// DecodePixelMedicineRequest classifies only the native timed refill and
// the single-item healing intent. 0x140424266 checks the refill timer before
// [617,0]; 0x14047E443 calls the 681 action-11 writer with [local item,1].
// Neither command is a kill, a trusted HP value, or an ordinary bag action.
func DecodePixelMedicineRequest(cmd uint16, p []byte) (PixelMedicineRequest, error) {
	a, err := DecodePixelUIAction(p)
	if err != nil || cmd != CmdEventQuery {
		return PixelMedicineRequest{}, fmt.Errorf("invalid Pixel medicine packet")
	}
	switch a.Action {
	case PixelMedicineRefill:
		return PixelMedicineRequest{Refill: true}, nil
	case PixelMedicineUse:
		if a.Args[0] != 0 && a.Args[0] <= 65535 && a.Args[1] == 1 {
			return PixelMedicineRequest{LocalItem: uint16(a.Args[0])}, nil
		}
	}
	return PixelMedicineRequest{}, fmt.Errorf("unsupported Pixel medicine intent")
}

// PixelQueryACK encodes the two confirmed success vector forms in Event617's
// ACK681 handler (0x140423EF0). Entry 10 reopens/updates local panel 21.
// Entry 11 reads params[1] as the local item and heals from its original
// script; this is a client-side delta and must never be replayed. Action 0
// does not have a callback in this switch; use the stock snapshot instead.
func PixelQueryACK(action uint32, localItem uint16) ([]byte, error) {
	if (action != PixelRefreshAction || localItem != 0) &&
		(action != PixelMedicineUse || localItem != 3000) {
		return nil, fmt.Errorf("unsupported Pixel query acknowledgement")
	}
	return EventActionSuccess(EventIDPixelWarrior, [10]uint32{action, uint32(localItem)}), nil
}

type PixelUIAction struct {
	Action uint32
	Args   [4]uint32
	Count  uint8
}

// DecodePixelUIAction describes only the recovered CMD681 bodies. In the
// 0x140424266..0x140424DE7 senders, 617 is calculated as 0x2A9 - 0x40.
// Action 10 is the refresh on opening the Pixel interface (0x14046CF40).
// Other actions stay numeric because field widths do not establish effects.
func DecodePixelUIAction(p []byte) (PixelUIAction, error) {
	if len(p) < 8 || binary.LittleEndian.Uint32(p[:4]) != EventIDPixelWarrior {
		return PixelUIAction{}, fmt.Errorf("invalid Pixel Warrior action header")
	}
	action := binary.LittleEndian.Uint32(p[4:8])
	var n uint8
	switch action {
	case 0, PixelPlayerKOReport, PixelRefreshAction, 12:
	case 1, 4, 13, 14:
		n = 1
	case 2, 5, 11:
		n = 2
	case 6, 15:
		n = 3
	case 7:
		n = 4
	default:
		return PixelUIAction{}, fmt.Errorf("unmapped Pixel Warrior action %d", action)
	}
	if !legacyEventQuerySize(p, 8+4*int(n)) {
		return PixelUIAction{}, fmt.Errorf("invalid Pixel Warrior action size or padding")
	}
	r := PixelUIAction{Action: action, Count: n}
	for i := range n {
		r.Args[i] = binary.LittleEndian.Uint32(p[8+4*int(i):])
	}
	return r, nil
}

type PixelSelectionPair struct{ First, Second uint16 }

// CMD1953 sender 0x140424760 emits a u16 count, then a vector of packed
// u16 pairs. It does not emit an empty vector. Pair semantics aren't assumed.
func DecodePixelSelectionList(p []byte) ([]PixelSelectionPair, error) {
	if len(p) < 6 {
		return nil, fmt.Errorf("missing Pixel Warrior selections")
	}
	n := int(binary.LittleEndian.Uint16(p[:2]))
	if n == 0 || !legacyEventSize(p, 2+4*n) {
		return nil, fmt.Errorf("invalid Pixel Warrior selection count or padding")
	}
	r := make([]PixelSelectionPair, n)
	for i := range r {
		off := 2 + 4*i
		r[i] = PixelSelectionPair{binary.LittleEndian.Uint16(p[off:]), binary.LittleEndian.Uint16(p[off+2:])}
	}
	return r, nil
}
