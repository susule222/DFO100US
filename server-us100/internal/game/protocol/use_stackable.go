package protocol

import (
	"encoding/binary"
	"fmt"
)

// CMD44 uses one stackable item from a bag slot.
//
// Recovered from DFO_unpacked.exe: the ACK 44 handler 0x1434cd300 (registered
// at 0x1434cf267 via 0x143a4e910 with id 0x2c) branches on the leading result
// byte (test dl, dl):
//   - success (0x1434cd35d..0x1434cd3a8): u16 slot, u8 list, u32 instance, u32 template
//   - failure (0x1434cd804..0x1434cd846): u8 list, u32 instance, u32 template
// Both paths pass the (instance, template) pair to the same lookup/validator
// 0x14386f500(instance, template).
type UseStackableRequest struct {
	Slot     uint16
	List     byte
	Instance uint32
	Template uint32
	Reserved uint32
}

func DecodeUseStackable(p []byte) (UseStackableRequest, error) {
	var r UseStackableRequest
	if len(p) != 16 {
		return r, fmt.Errorf("use stackable must contain15 bytes padded to16")
	}
	if e := padding(p[15:], 16); e != nil {
		return r, e
	}
	r.Slot = binary.LittleEndian.Uint16(p)
	r.List = p[2]
	r.Instance = binary.LittleEndian.Uint32(p[3:])
	r.Template = binary.LittleEndian.Uint32(p[7:])
	r.Reserved = binary.LittleEndian.Uint32(p[11:])
	if r.Template == 0 {
		return r, fmt.Errorf("use stackable without an item identity")
	}
	return r, nil
}

// UseStackableSuccess echoes the consumed slot back. ACK 44 handler 0x1434cd300
// (registered at 0x1434cf267) reads u16 slot, u8 list, u32 instance, u32 template
// at 0x1434cd35d..0x1434cd3a8 and verifies the pair via 0x14386f500(instance, template).
//
// The recovery effect itself is applied by the client: the native success path
// carries no amount or restored value, so the server owns the durable
// decrement and this acknowledgement, never an invented heal.
func UseStackableSuccess(r UseStackableRequest) ([]byte, error) {
	if r.Template == 0 {
		return nil, fmt.Errorf("invalid consumed item identity")
	}
	p := append([]byte{1}, byte(r.Slot), byte(r.Slot>>8), r.List)
	p = add32(p, r.Instance)
	return add32(p, r.Template), nil
}

// UseStackableRefused is the failure shape: ACK 44 handler 0x1434cd300's failure
// branch (0x1434cd804..0x1434cd846) reads u8 list, u32 instance, u32 template
// and calls the same 0x14386f500(instance, template) check as the success path.
func UseStackableRefused(r UseStackableRequest) []byte {
	p := append([]byte{0}, r.List)
	p = add32(p, r.Instance)
	return add32(p, r.Template)
}
