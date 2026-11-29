package protocol

import "dfolan/internal/game/dnfpb"

// CmdDeleteItem is CMD/ACK 18 (0x12, ENUM_CMDPACKET_DELETE_ITEM).
// Verified from DFO_unpacked.exe:
//   - Sender:  0x143b25700..0x143b25b36 (pushes InvenMgr transaction lock at 0x143b25b31)
//   - Handler: 0x1434a3d10..0x1434a4cbb (closes window 0x3bf, deletes items via 0x143b194c0,
//     and pops the InvenMgr lock via 0x143b19a80 so booster opening / bag ops are unlocked).
const CmdDeleteItem uint16 = 18

// DeleteItemEntry is one item deletion entry in PB_ENUM_CMDPACKET_DELETE_ITEM.DELETE_REQUEST.
type DeleteItemEntry struct {
	DeleteType uint16
	Slot       uint16
	Template   uint32
	Count      uint32
}

// DeleteItemsRequest is the decoded CMD 18 (0x12) body:
//   - u32 LE protobuf byte length N
//   - N bytes of protobuf PB_ENUM_CMDPACKET_DELETE_ITEM
//   - zero padding to 8-byte cipher block boundary
type DeleteItemsRequest struct {
	Space byte
	Items []DeleteItemEntry
	Flag  uint32
}

// DeletedItem is one confirmed deletion entry in PB_ENUM_CMDPACKET_DELETE_ITEM.RETURN.DELETE_ITEMS.
type DeletedItem struct {
	Slot       uint16
	Count      uint32
	DeleteType uint16
}

// DecodeDeleteItems decodes CMD 18 (0x12, PB_ENUM_CMDPACKET_DELETE_ITEM) via dnfpb.
func DecodeDeleteItems(p []byte) (DeleteItemsRequest, error) {
	pbReq, err := dnfpb.DecodeDeleteItemsReq(p)
	if err != nil {
		return DeleteItemsRequest{}, err
	}
	items := make([]DeleteItemEntry, len(pbReq.Items))
	for i, it := range pbReq.Items {
		items[i] = DeleteItemEntry{
			DeleteType: it.DeleteType,
			Slot:       it.Slot,
			Template:   it.Template,
			Count:      it.Count,
		}
	}
	return DeleteItemsRequest{
		Space: pbReq.Space,
		Items: items,
		Flag:  pbReq.Flag,
	}, nil
}

func encodeDeleteItemsReturnPB(space byte, items []DeletedItem, errCode uint32) []byte {
	pbItems := make([]dnfpb.DeletedItemPB, len(items))
	for i, it := range items {
		pbItems[i] = dnfpb.DeletedItemPB{
			Slot:       it.Slot,
			Count:      it.Count,
			DeleteType: it.DeleteType,
		}
	}
	return dnfpb.DeleteItemsReturnPB{
		Space:   space,
		Items:   pbItems,
		ErrCode: errCode,
	}.MarshalPB()
}

// DeleteItemsSuccess encodes ACK 18 (0x12, handler 0x1434a3d10):
// u8(1) success flag + u32(len(pb)) + protobuf RETURN{space, items, errCode=0}.
// Client closes window 0x3bf, deletes slots via InvenMgr::DeleteItems (0x143b194c0),
// and pops the inventory lock via 0x143b19a80.
func DeleteItemsSuccess(space byte, items []DeletedItem) []byte {
	pb := encodeDeleteItemsReturnPB(space, items, 0)
	p := make([]byte, 0, 5+len(pb))
	p = append(p, 1)
	p = add32(p, uint32(len(pb)))
	return append(p, pb...)
}

// DeleteItemsRefused encodes ACK 18 failure:
// u8(0) + u16(code) + u32(len(pb)) + protobuf RETURN{space, errCode=code}.
// Handler closes window 0x3bf and pops the inventory lock via 0x143b19a80.
func DeleteItemsRefused(space byte, code uint16) []byte {
	pb := encodeDeleteItemsReturnPB(space, nil, uint32(code))
	p := make([]byte, 0, 7+len(pb))
	p = append(p, Refusal(code)...)
	p = add32(p, uint32(len(pb)))
	return append(p, pb...)
}
