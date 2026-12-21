package protocol

import (
	"encoding/binary"
	"fmt"
)

// Avatar Disassembly & Emblem Synthesis command IDs verified from DFO_unpacked.exe:
//   - CMD 202 (0xca): ENUM_CMDPACKET_DISJOINT_AVATAR
//       sender: 0x143b26b49 (u16 slot, u32 template)
//       ACK handler: 0x1434a4f80
//   - CMD 256 (0x100): ENUM_CMDPACKET_COMPOUND_EMBLEM
//       sender: 0x143f5ee6d..0x143f5efe7 (u8 count, count*{u32 template, u16 slot}, u8 flag)
//       ACK handler: 0x1434a1550 -> 0x143f60320 -> 0x143f5fef0
const (
	CmdDisjointAvatar uint16 = 202
	CmdCompoundEmblem uint16 = 256
)

// DisjointAvatarRequest is CMD 202 (0xca): u16 slot (Space 1), u32 template.
type DisjointAvatarRequest struct {
	Slot     uint16
	Template uint32
}

// DecodeDisjointAvatar decodes CMD 202 (6 bytes + optional zero Blowfish block padding to 8 or 16 bytes).
func DecodeDisjointAvatar(p []byte) (DisjointAvatarRequest, error) {
	if len(p) != 6 && len(p) != 8 && len(p) != 16 {
		return DisjointAvatarRequest{}, fmt.Errorf("disjoint avatar requires 6, 8, or 16 bytes, got %d", len(p))
	}
	for _, b := range p[6:] {
		if b != 0 {
			return DisjointAvatarRequest{}, fmt.Errorf("unexpected disjoint avatar padding")
		}
	}
	return DisjointAvatarRequest{
		Slot:     binary.LittleEndian.Uint16(p[0:2]),
		Template: binary.LittleEndian.Uint32(p[2:6]),
	}, nil
}

// DisjointAvatarReward is one emblem grant entry in ACK 202.
type DisjointAvatarReward struct {
	Slot     uint16
	Template uint32
	Count    uint32
}

// DisjointAvatarSuccess encodes ACK 202 (0xca, handler 0x1434a4f80):
//
//	u8 1, u16 avatarSlot, u16 rewardCount, rewardCount * {u16 destSlot, u32 template, u32 count}.
func DisjointAvatarSuccess(avatarSlot uint16, rewards []DisjointAvatarReward) []byte {
	out := make([]byte, 5+len(rewards)*10)
	out[0] = 1
	binary.LittleEndian.PutUint16(out[1:3], avatarSlot)
	binary.LittleEndian.PutUint16(out[3:5], uint16(len(rewards)))
	off := 5
	for _, r := range rewards {
		binary.LittleEndian.PutUint16(out[off:off+2], r.Slot)
		binary.LittleEndian.PutUint32(out[off+2:off+6], r.Template)
		binary.LittleEndian.PutUint32(out[off+6:off+10], r.Count)
		off += 10
	}
	return out
}

// DisjointAvatarRefused encodes ACK 202 failure: u8 0, u16 errCode.
func DisjointAvatarRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// CompoundEmblemInput is one input slot entry in CMD 256 (0x100).
type CompoundEmblemInput struct {
	Template uint32
	Slot     uint16
}

// CompoundEmblemRequest is CMD 256 (0x100):
//
//	u8 count (2..5), count * {u32 template, u16 slot}, u8 flag.
type CompoundEmblemRequest struct {
	Inputs []CompoundEmblemInput
	Flag   byte
}

// DecodeCompoundEmblem decodes CMD 256 (2 + count*6 bytes, optionally zero-padded to an 8-byte block boundary).
func DecodeCompoundEmblem(p []byte) (CompoundEmblemRequest, error) {
	if len(p) < 1 {
		return CompoundEmblemRequest{}, fmt.Errorf("compound emblem payload is empty")
	}
	count := int(p[0])
	if count < 2 || count > 5 {
		return CompoundEmblemRequest{}, fmt.Errorf("compound emblem count must be 2..5, got %d", count)
	}
	need := 2 + count*6
	aligned := ((need + 7) / 8) * 8
	if len(p) < need || len(p) > aligned {
		return CompoundEmblemRequest{}, fmt.Errorf("compound emblem with count %d requires %d..%d bytes, got %d", count, need, aligned, len(p))
	}
	for _, b := range p[need:] {
		if b != 0 {
			return CompoundEmblemRequest{}, fmt.Errorf("unexpected compound emblem padding")
		}
	}
	inputs := make([]CompoundEmblemInput, count)
	off := 1
	for i := 0; i < count; i++ {
		inputs[i] = CompoundEmblemInput{
			Template: binary.LittleEndian.Uint32(p[off : off+4]),
			Slot:     binary.LittleEndian.Uint16(p[off+4 : off+6]),
		}
		off += 6
	}
	return CompoundEmblemRequest{
		Inputs: inputs,
		Flag:   p[off],
	}, nil
}

// CompoundEmblemResult is one synthesized emblem entry in ACK 256.
type CompoundEmblemResult struct {
	Template uint32
	Count    uint32
}

// CompoundEmblemSuccess encodes ACK 256 (0x100, handler 0x1434a1550):
//
//	u8 1, u8 resultCount, resultCount * {u32 template, u32 count}.
func CompoundEmblemSuccess(results []CompoundEmblemResult) []byte {
	out := make([]byte, 2+len(results)*8)
	out[0] = 1
	out[1] = byte(len(results))
	off := 2
	for _, r := range results {
		binary.LittleEndian.PutUint32(out[off:off+4], r.Template)
		binary.LittleEndian.PutUint32(out[off+4:off+8], r.Count)
		off += 8
	}
	return out
}

// CompoundEmblemRefused encodes ACK 256 failure: u8 0, u16 errCode.
func CompoundEmblemRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
