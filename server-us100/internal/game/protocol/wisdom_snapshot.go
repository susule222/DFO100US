package protocol

import (
	"encoding/binary"
	"fmt"
)

// WisdomSimulatorSnapshot is the 127-byte NOTI1902 layout consumed by
// 0x141139000. Names are descriptive of the wire positions only where the
// code does not yet establish the business meaning. The IDs are simulator-
// local references, never real item templates.
type WisdomSimulatorSnapshot struct {
	Header0, FourFlags, Header8, Header12 uint32
	PresetSlots                           [11]byte
	InventorySlots                        [48]byte
	FlagValues, OtherValues, TimerValues  [4]uint32
	Tail                                  uint32
}

func DecodeWisdomSimulatorSnapshot(p []byte) (WisdomSimulatorSnapshot, error) {
	if len(p) != 127 {
		return WisdomSimulatorSnapshot{}, fmt.Errorf("NOTI1902 requires exactly 127 bytes")
	}
	get := binary.LittleEndian.Uint32
	s := WisdomSimulatorSnapshot{Header0: get(p), FourFlags: get(p[4:]), Header8: get(p[8:]), Header12: get(p[12:]), Tail: get(p[0x7b:])}
	copy(s.PresetSlots[:], p[0x10:0x1b])
	copy(s.InventorySlots[:], p[0x1b:0x4b])
	for i := range 4 {
		s.FlagValues[i], s.OtherValues[i], s.TimerValues[i] = get(p[0x4b+4*i:]), get(p[0x5b+4*i:]), get(p[0x6b+4*i:])
	}
	return s, nil
}

func (s WisdomSimulatorSnapshot) Encode() (p [127]byte) {
	put := binary.LittleEndian.PutUint32
	put(p[:], s.Header0)
	put(p[4:], s.FourFlags)
	put(p[8:], s.Header8)
	put(p[12:], s.Header12)
	copy(p[0x10:0x1b], s.PresetSlots[:])
	copy(p[0x1b:0x4b], s.InventorySlots[:])
	for i := range 4 {
		put(p[0x4b+4*i:], s.FlagValues[i])
		put(p[0x5b+4*i:], s.OtherValues[i])
		put(p[0x6b+4*i:], s.TimerValues[i])
	}
	put(p[0x7b:], s.Tail)
	return
}

// WisdomSimulatorAux is the 20-byte NOTI1903 update. 0x141137352 reads
// one flag bit and a u32 value per index (0..3), dispatching to the same
// 0x14113D4F0 updater as NOTI1902's four flag/value rows.
type WisdomSimulatorAux struct {
	Flags  uint32
	Values [4]uint32
}

func DecodeWisdomSimulatorAux(p []byte) (WisdomSimulatorAux, error) {
	if len(p) != 20 {
		return WisdomSimulatorAux{}, fmt.Errorf("NOTI1903 requires exactly 20 bytes")
	}
	s := WisdomSimulatorAux{Flags: binary.LittleEndian.Uint32(p)}
	for i := range s.Values {
		s.Values[i] = binary.LittleEndian.Uint32(p[4+4*i:])
	}
	return s, nil
}

func (s WisdomSimulatorAux) Encode() (p [20]byte) {
	binary.LittleEndian.PutUint32(p[:], s.Flags)
	for i, v := range s.Values {
		binary.LittleEndian.PutUint32(p[4+4*i:], v)
	}
	return
}

// The four native quest and channel buttons emit a 2-word vector after
// Event 4165. 0x141519F02..0x141519FB9 = claim, 0x141517D22..0x141517EC9
// = channel. 0x14151A142/0x14151A1B1 use the same sender for potions
// and permanent upgrades. Each uses a zero-based source index 0..3.
func DecodeWisdomMenuAction(body []byte) (action, idx uint32, ok bool) {
	if !legacyEventQuerySize(body, 12) || binary.LittleEndian.Uint32(body) != EventIDWisdomSimulator {
		return
	}
	action, idx = binary.LittleEndian.Uint32(body[4:]), binary.LittleEndian.Uint32(body[8:])
	return action, idx, action >= 4 && action <= 7 && idx < 4
}
