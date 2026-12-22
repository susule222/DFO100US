package dnfpb

import (
	"encoding/binary"
	"fmt"
)

// SortItemsPB encodes the RETURN protobuf payload for CMD 20 (PB_ENUM_CMDPACKET_SORT_ITEMS).
type SortItemsPB struct {
	Space   uint32
	ErrCode uint32
}

// MarshalPB encodes SortItemsPB as field 1 (space) + field 2 (errCode).
func (s SortItemsPB) MarshalPB() []byte {
	pb := AppendUint32Field(nil, 1, s.Space)
	return AppendUint32Field(pb, 2, s.ErrCode)
}

// DecodeSortItemsSpace decodes CMD 20 request field 1 (inventory space) from 8-byte aligned payload.
func DecodeSortItemsSpace(raw []byte) (byte, error) {
	pb, err := UnwrapLengthPrefixed(raw, 8)
	if err != nil {
		return 0, fmt.Errorf("sort items request: %w", err)
	}
	var space byte
	var found bool
	if err := DecodeFields(pb, func(f Field) error {
		if f.Number == 1 && f.WireType == WireVarint {
			space = byte(f.Varint)
			found = true
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if !found {
		return 0, fmt.Errorf("sort items request missing inventory space")
	}
	return space, nil
}

// DeleteItemReqEntryPB represents a single DELETE_REQUEST entry inside CMD 18.
type DeleteItemReqEntryPB struct {
	DeleteType uint16
	Slot       uint16
	Template   uint32
	Count      uint32
}

// DeleteItemsReqPB represents CMD 18 (PB_ENUM_CMDPACKET_DELETE_ITEM).
type DeleteItemsReqPB struct {
	Space byte
	Items []DeleteItemReqEntryPB
	Flag  uint32
}

func decodeDeleteItemReqEntry(pb []byte) (DeleteItemReqEntryPB, error) {
	var entry DeleteItemReqEntryPB
	err := DecodeFields(pb, func(f Field) error {
		if f.WireType != WireVarint {
			return nil
		}
		switch f.Number {
		case 1:
			entry.DeleteType = uint16(f.Varint)
		case 2:
			entry.Slot = uint16(f.Varint)
		case 3:
			entry.Template = uint32(f.Varint)
		case 4:
			entry.Count = uint32(f.Varint)
		}
		return nil
	})
	if err != nil {
		return entry, err
	}
	if entry.Count == 0 {
		return entry, fmt.Errorf("delete item request has zero count for slot %d", entry.Slot)
	}
	return entry, nil
}

// DecodeDeleteItemsReq parses CMD 18 payload from an 8-byte aligned client buffer.
func DecodeDeleteItemsReq(raw []byte) (DeleteItemsReqPB, error) {
	var req DeleteItemsReqPB
	pb, err := UnwrapLengthPrefixed(raw, 8)
	if err != nil {
		return req, fmt.Errorf("delete items request: %w", err)
	}
	err = DecodeFields(pb, func(f Field) error {
		switch {
		case f.Number == 2 && f.WireType == WireVarint:
			req.Space = byte(f.Varint)
		case f.Number == 3 && f.WireType == WireBytes:
			entry, e := decodeDeleteItemReqEntry(f.Bytes)
			if e != nil {
				return e
			}
			req.Items = append(req.Items, entry)
		case f.Number == 4 && f.WireType == WireVarint:
			req.Flag = uint32(f.Varint)
		}
		return nil
	})
	if err != nil {
		return req, err
	}
	if len(req.Items) == 0 {
		return req, fmt.Errorf("delete items request contains no items")
	}
	return req, nil
}

// DeletedItemPB represents one DELETE_ITEMS entry inside ACK 18 RETURN.
type DeletedItemPB struct {
	Slot       uint16
	Count      uint32
	DeleteType uint16
}

// DeleteItemsReturnPB represents ACK 18 RETURN protobuf body.
type DeleteItemsReturnPB struct {
	Space   byte
	Items   []DeletedItemPB
	ErrCode uint32
}

// MarshalPB encodes DeleteItemsReturnPB matching DFO_unpacked.exe 0x140151460.
func (r DeleteItemsReturnPB) MarshalPB() []byte {
	pb := AppendUint32Field(nil, 1, uint32(r.Space))
	for _, it := range r.Items {
		sub := AppendUint32Field(nil, 1, uint32(it.Slot))
		sub = AppendUint32Field(sub, 2, it.Count)
		sub = AppendUint32Field(sub, 3, uint32(it.DeleteType))
		pb = AppendBytesField(pb, 2, sub)
	}
	return AppendUint32Field(pb, 3, r.ErrCode)
}

// PrecheckResponse encodes ACK 1554 (4-byte US100 precheck reply).
// Verified against DFO_unpacked.exe 0x14348d5d0: byte 0 is a boolean pass flag
// (non-zero, e.g. 1 = pass and advance to CMD 1 login; 0 = fail with error 0x9d).
func PrecheckResponse(code uint32) []byte {
	out := make([]byte, 4)
	binary.LittleEndian.PutUint32(out, code)
	return out
}

// LoginAckPayloadWithChannelType builds the 40-byte flat US100 ACK 1 login
// response verified against DFO_unpacked.exe 0x1452543D0 with the given
// channel type written to buf[3] (e.g. 22 normal, 8/13 PvP, 70 Avatar Market).
func LoginAckPayloadWithChannelType(unixSec uint32, channelType uint8) []byte {
	var buf [40]byte
	buf[0] = 1           // success
	buf[1] = 30          // age
	buf[2] = 0           // pcRoom
	buf[3] = channelType // chanType
	buf[4] = 0           // flag
	binary.LittleEndian.PutUint32(buf[5:9], unixSec)
	return buf[:]
}

// LoginAckPayload builds the 40-byte flat US100 ACK 1 login response verified
// against DFO_unpacked.exe 0x1452543D0.
func LoginAckPayload(unixSec uint32) []byte {
	return LoginAckPayloadWithChannelType(unixSec, 0)
}
