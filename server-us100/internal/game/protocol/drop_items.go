package protocol

import (
	"encoding/binary"
	"fmt"
)

const CurrentItemRecordSize = 181

const (
	// US224ItemRecordSize is the 0xb1-byte item block read by DFO.exe
	// NOTI 13 (0x1434fc638), NOTI 14 (0x1435109b0), and NOTI 38 (0x1434e6e6d).
	US224ItemRecordSize = 0xb1

	// US224SceneDropRecordSize is the exact 185-byte non-avatar drop row
	// consumed per item by DFO.exe NOTI 38 (0x1434e68b0):
	//   u32 Object + 177B Item[:0xb1] + u16 Sentinel + u16 Owner.
	// Unlike the 2.38 reference row (193B), US224 does not emit a u32 Auxiliary
	// field or 4-byte item trailer before Sentinel.
	US224SceneDropRecordSize = 4 + US224ItemRecordSize + 2 + 2
)

type SceneDrop struct {
	Object          uint32
	Item            [CurrentItemRecordSize]byte
	Auxiliary       uint32
	Sentinel, Owner uint16
}

// OrdinarySceneDropRecord is only the current ordinary-item wire record. The
// drop owner must resolve PVF eligibility and any special-item extra branch.
// It does not roll drops, fabricate item definitions, or grant inventory.
func OrdinarySceneDropRecord(d SceneDrop) ([]byte, error) {
	if d.Object == 0 || d.Owner == 0 || d.Owner == 65535 {
		return nil, fmt.Errorf("invalid scene drop owner")
	}
	if binary.LittleEndian.Uint32(d.Item[2:]) == 0 && binary.LittleEndian.Uint32(d.Item[6:]) == 0 {
		return nil, fmt.Errorf("zero gold drop")
	}
	p := add32(nil, d.Object)
	p = append(p, d.Item[:]...)
	p = add32(p, d.Auxiliary)
	return add16(add16(p, d.Sentinel), d.Owner), nil
}

// US224SceneDropRecord encodes a single non-avatar ground drop entry for US224
// NOTI 38 (DFO.exe 0x1434e68b0). Emitting the 193-byte 2.38 layout shifted
// subsequent drop records by +8 bytes per row, corrupting multi-drop kills
// (for example, Gold Amount read as 0xFFFF0000 = -65536G on the 3rd drop).
func US224SceneDropRecord(d SceneDrop) ([]byte, error) {
	if d.Object == 0 || d.Owner == 0 || d.Owner == 65535 {
		return nil, fmt.Errorf("invalid scene drop owner")
	}
	if binary.LittleEndian.Uint32(d.Item[2:]) == 0 && binary.LittleEndian.Uint32(d.Item[6:]) == 0 {
		return nil, fmt.Errorf("zero gold drop")
	}
	for _, tail := range d.Item[US224ItemRecordSize:] {
		if tail != 0 {
			return nil, fmt.Errorf("non-zero trailer beyond US224 item record size")
		}
	}
	p := make([]byte, 0, US224SceneDropRecordSize)
	p = add32(p, d.Object)
	p = append(p, d.Item[:US224ItemRecordSize]...)
	return add16(add16(p, d.Sentinel), d.Owner), nil
}
