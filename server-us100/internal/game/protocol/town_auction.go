package protocol

import (
	"encoding/binary"
	"fmt"
	"math"
)

const (
	CmdAuctionMailboxOpen    uint16 = 96
	NotiAuctionMailbox       uint16 = 97
	CmdAuctionMailboxCollect uint16 = 134
	AuctionRowSize                  = 0x110
)

type AuctionListingRequest struct {
	Slot                              uint16
	Template, Count, Total, UnitPrice uint32
}

// DecodeAuctionListing accepts only the ordinary fixed-price variation from
// 0x14482be30. The simple path uses -1 at +11; the three filter triples
// from 0x144845643 must be empty. Specialized appraisal stays unsupported.
func DecodeAuctionListing(p []byte) (AuctionListingRequest, error) {
	if !auctionBody(p, 32, 8) || p[0] != 0 || binary.LittleEndian.Uint32(p[11:15]) != math.MaxUint32 {
		return AuctionListingRequest{}, fmt.Errorf("unsupported auction listing layout")
	}
	for _, b := range p[23:] {
		if b != 0 {
			return AuctionListingRequest{}, fmt.Errorf("unsupported auction listing option")
		}
	}
	x := AuctionListingRequest{
		Slot: binary.LittleEndian.Uint16(p[1:]), Template: binary.LittleEndian.Uint32(p[3:]),
		Count: binary.LittleEndian.Uint32(p[7:]), Total: binary.LittleEndian.Uint32(p[15:]),
		UnitPrice: binary.LittleEndian.Uint32(p[19:]),
	}
	if x.Template == 0 || x.Count == 0 || x.Total == 0 || x.Total > math.MaxInt32 ||
		uint64(x.Count)*uint64(x.UnitPrice) != uint64(x.Total) {
		return AuctionListingRequest{}, fmt.Errorf("invalid auction listing price or quantity")
	}
	return x, nil
}

type AuctionPurchaseRequest struct {
	ID                     uint64
	Template, Count, Total uint32
}

func DecodeAuctionPurchase(id uint16, p []byte) (AuctionPurchaseRequest, error) {
	if id != CmdAuctionPurchase && id != CmdAuctionPurchaseQty {
		return AuctionPurchaseRequest{}, fmt.Errorf("not an auction purchase")
	}
	if err := ValidateAuctionRequest(id, p); err != nil {
		return AuctionPurchaseRequest{}, err
	}
	x := AuctionPurchaseRequest{Total: binary.LittleEndian.Uint32(p)}
	if id == CmdAuctionPurchaseQty { // 0x1448197d9..0x1448198ce
		x.Count = binary.LittleEndian.Uint32(p[4:])
		x.ID = binary.LittleEndian.Uint64(p[8:])
		x.Template = binary.LittleEndian.Uint32(p[16:])
		if x.Count == 0 {
			return AuctionPurchaseRequest{}, fmt.Errorf("empty auction quantity")
		}
	} else { // 0x144819a56..0x14481967b: buy the whole displayed row
		x.ID = binary.LittleEndian.Uint64(p[4:])
		x.Template = binary.LittleEndian.Uint32(p[12:])
	}
	if x.ID == 0 || x.Template == 0 || x.Total == 0 || x.Total > math.MaxInt32 {
		return AuctionPurchaseRequest{}, fmt.Errorf("invalid auction quote")
	}
	return x, nil
}

func AuctionSearchTemplates(p []byte) (map[uint32]bool, error) {
	if err := ValidateAuctionRequest(CmdAuctionSearch, p); err != nil {
		return nil, err
	}
	items := make(map[uint32]bool)
	// Simple results use the explicit template array; don't return arbitrary
	// items for an advanced filter or for a free-text lookup with no matches.
	for i := 0; i < int(p[6]); i++ {
		item := binary.LittleEndian.Uint32(p[9+8*i:])
		if item != 0 && item != math.MaxUint32 {
			items[item] = true
		}
	}
	return items, nil
}

type AuctionMaterialRow struct {
	ID                          uint64
	Template, Count, TotalPrice uint32
}

// AuctionMaterialList writes only the proven ordinary item prefix and fixed
// price fields. 0x14481c0a9 copies the slab to +0x4d8; 0x14481c118 decodes
// the item at +0x4f1 and uses +0x4ec as its amount.
func AuctionMaterialList(id uint16, rows []AuctionMaterialRow) ([]byte, error) {
	var p []byte
	switch id {
	case CmdAuctionSearch:
		if len(rows) > 128 {
			return nil, fmt.Errorf("too many auction results")
		}
		p = add16(add32([]byte{1}, uint32(len(rows))), uint16(len(rows)))
	case CmdAuctionSellerList:
		if len(rows) > 10 {
			return nil, fmt.Errorf("too many seller listings")
		}
		p = []byte{1, 0, byte(len(rows))}
	default:
		return nil, fmt.Errorf("not a market-material list")
	}
	seen := make(map[uint64]bool, len(rows))
	for _, x := range rows {
		if x.ID == 0 || seen[x.ID] || x.Template == 0 || x.Count == 0 || x.TotalPrice == 0 ||
			x.TotalPrice > math.MaxInt32 || x.TotalPrice%x.Count != 0 {
			return nil, fmt.Errorf("invalid auction market row")
		}
		seen[x.ID] = true
		var b [AuctionRowSize]byte
		binary.LittleEndian.PutUint64(b[:], x.ID)
		binary.LittleEndian.PutUint32(b[0x0c:], x.TotalPrice)
		binary.LittleEndian.PutUint32(b[0x10:], x.TotalPrice)
		binary.LittleEndian.PutUint32(b[0x14:], x.Count)
		item := OrdinaryItem(0, x.Template, x.Count)
		copy(b[0x19:], item[:0xb1])
		p = append(p, b[:]...)
	}
	return p, nil
}

type AuctionMailboxAttachment struct {
	ID              uint64
	Template, Count uint32
	Gold            uint32
}

func DecodeAuctionMailboxCollect(p []byte) ([]uint64, error) {
	if len(p) < 14 {
		return nil, fmt.Errorf("short mailbox request")
	}
	n := binary.LittleEndian.Uint32(p)
	if n == 0 || n > 64 || !auctionBody(p, 6+8*int(n), 8) {
		return nil, fmt.Errorf("invalid mailbox request length")
	}
	mode := binary.LittleEndian.Uint16(p[4+8*int(n):])
	if mode != 0 && (mode != 2 || n != 1) {
		return nil, fmt.Errorf("invalid mailbox collection mode")
	}
	ids := make([]uint64, n)
	seen := make(map[uint64]bool, n)
	for i := range ids {
		id := binary.LittleEndian.Uint64(p[4+8*i:])
		if id&(uint64(3)<<62) != uint64(1)<<62 || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate auction delivery ID")
		}
		seen[id], ids[i] = true, id
	}
	return ids, nil
}

// AuctionMailboxSnapshot is a complete snapshot for the dedicated pilot
// mailbox; flag zero at 0x1435221ed resets the native inbox. Never layer this
// over another mailbox service. The gold-only branch still reads 0xb1 bytes
// at 0x14352246a (the test at 0x143522491 then admits template=0 with gold>0).
func AuctionMailboxSnapshot(rows []AuctionMailboxAttachment) ([]byte, error) {
	if len(rows) > 64 {
		return nil, fmt.Errorf("mailbox capacity reached")
	}
	p := []byte{byte(len(rows)), 0}
	seen := make(map[uint64]bool, len(rows))
	for _, x := range rows {
		if x.ID&(uint64(3)<<62) != uint64(1)<<62 || seen[x.ID] ||
			(x.Template == 0 && (x.Gold == 0 || x.Count != 0)) ||
			(x.Template != 0 && (x.Count == 0 || x.Gold != 0)) {
			return nil, fmt.Errorf("invalid auction attachment")
		}
		seen[x.ID] = true
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = append(add32(p, 7), "Auction"...)
		p = add32(add32(p, x.Gold), x.Template)
		p = add32(append(p, 0), x.Count)
		p = append(p, make([]byte, 11)...)
		item := OrdinaryItem(0, x.Template, x.Count)
		p = add32(append(p, item[:0xb1]...), 0)
		p = append(binary.LittleEndian.AppendUint64(p, x.ID), 1)
	}
	p = add16(add16(p, 0), uint16(len(rows)))
	for _, x := range rows {
		body := "Your auction material is attached."
		if x.Gold != 0 {
			body = "Your auction proceeds are attached."
		}
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = append(add32(add32(p, 0), 7), "Auction"...)
		p = append(add32(p, uint32(len(body))), body...)
		p = add32(append(add16(add32(p, 0), 1), 1), 0)
	}
	return p, nil
}

func AuctionMailboxCollected(ids []uint64) []byte {
	p := add32([]byte{1}, uint32(len(ids)))
	for _, id := range ids {
		p = add16(binary.LittleEndian.AppendUint64(p, id), 0)
	}
	return p
}
