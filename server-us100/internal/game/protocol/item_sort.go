package protocol

import (
	"dfolan/internal/game/dnfpb"
	"encoding/binary"
	"fmt"
)

// SortItemPair is one (fromSlot -> toSlot) entry in CMD 20 (0x14).
// Verified from DFO_unpacked.exe 0x143b3a01f..0x143b3a1ef: the client computes
// a simultaneous slot permutation and writes (u16 oldSlot, u16 newSlot) pairs.
type SortItemPair struct {
	From uint16
	To   uint16
}

// SortItemsRequest is the decoded CMD 20 (0x14, ENUM_CMDPACKET_SORT_ITEM) body:
//   - u8  space (0 = ordinary bag, 1 = avatar bag, 2 = vault, ...)
//   - u8  tab   (tab index within the space)
//   - u16 count (number of (from, to) pairs)
//   - count * (u16 fromSlot, u16 toSlot)
//   - zero padding to 8-byte cipher block boundary
type SortItemsRequest struct {
	Space byte
	Tab   byte
	Pairs []SortItemPair
}

func DecodeSortItems(p []byte) (SortItemsRequest, error) {
	var r SortItemsRequest
	if len(p) < 8 || len(p)%8 != 0 {
		return r, fmt.Errorf("sort items request must be 8-byte aligned, got %d", len(p))
	}
	r.Space = p[0]
	r.Tab = p[1]
	count := int(binary.LittleEndian.Uint16(p[2:4]))
	rawLen := 4 + count*4
	paddedLen := (rawLen + 7) / 8 * 8
	if count == 0 || len(p) != paddedLen {
		return r, fmt.Errorf("invalid sort items dimensions: count=%d len=%d want=%d", count, len(p), paddedLen)
	}
	for _, b := range p[rawLen:] {
		if b != 0 {
			return r, fmt.Errorf("nonzero padding in sort items request")
		}
	}
	r.Pairs = make([]SortItemPair, count)
	for i := 0; i < count; i++ {
		off := 4 + i*4
		r.Pairs[i] = SortItemPair{
			From: binary.LittleEndian.Uint16(p[off : off+2]),
			To:   binary.LittleEndian.Uint16(p[off+2 : off+4]),
		}
	}
	return r, nil
}

// SortItemsSuccess encodes ACK 20 (0x14, CMDFUNC_ENUM_CMDPACKET_SORT_ITEM at 0x1434c4860):
// u8(1) success flag + u32(len(pb)) + protobuf{space, errCode=0}.
// Handler unlocks the inventory space (0x143b19a80) and plays ARRANGE_FINISH.
func SortItemsSuccess(space byte) []byte {
	pb := dnfpb.SortItemsPB{Space: uint32(space), ErrCode: 0}.MarshalPB()
	p := make([]byte, 0, 5+len(pb))
	p = append(p, 1)
	p = add32(p, uint32(len(pb)))
	return append(p, pb...)
}

// SortItemsRefused encodes ACK 20 failure: u8(0) + u16(code) + u32(len(pb)) + protobuf{space, errCode}.
func SortItemsRefused(space byte, code uint16) []byte {
	pb := dnfpb.SortItemsPB{Space: uint32(space), ErrCode: uint32(code)}.MarshalPB()
	p := make([]byte, 0, 7+len(pb))
	p = append(p, Refusal(code)...)
	p = add32(p, uint32(len(pb)))
	return append(p, pb...)
}
