package protocol

import (
	"encoding/binary"
	"fmt"
)

// The Hall and raid reward auction are unrelated protocol families.
// Town handlers are registered at 0x1434cf91c..0x1434cf9bd. Raid bid
// is registered at 0x14079f94d, independently of the town Hall.
const (
	CmdAuctionPriceInfo      uint16 = 182
	CmdAuctionListItem       uint16 = 183
	CmdAuctionCancel         uint16 = 184
	CmdAuctionPurchase       uint16 = 185
	CmdAuctionSearch         uint16 = 186
	CmdAuctionCategoryBrowse uint16 = 187
	CmdAuctionSellerList     uint16 = 188
	CmdAuctionBidList        uint16 = 189
	CmdAuctionPurchaseQty    uint16 = 334
	CmdAuctionBookmarkAdd    uint16 = 1837 // 0x72d
	CmdAuctionBookmarkDel    uint16 = 1838 // 0x72e
	CmdAuctionHistoryList    uint16 = 1839 // 0x72f
	CmdAuctionBulkBuy        uint16 = 1840 // 0x730
	CmdAuctionQuickSearch    uint16 = 1841 // 0x731
	CmdAuctionCategorySearch uint16 = 1842 // 0x732
	CmdAuctionBulkQuote      uint16 = 1843 // 0x733
	CmdRaidAuctionBid        uint16 = 1901

	NotiAuctionState      uint16 = 183 // 0xB7, handler 0x143519ec0 (0x14352b074)
	AuctionHallClosed     byte   = 0
	AuctionHallOpenNotify byte   = 1
	AuctionHallOpenSilent byte   = 2

	AuctionClosed         uint16 = 0x8c // DSTR 60105
	AuctionBadRequest     uint16 = 0x99 // DSTR 60119
	RaidAuctionNotRunning uint16 = 19   // DSTR 100002489

	auctionSearchFixedSize    = 74 // includes three u16 filters written by 0x144845692
	auctionCategoryBrowseSize = 76 // 0x1448370e0..0x14483723c
)

func IsAuctionCommand(id uint16) bool {
	switch id {
	case CmdAuctionPriceInfo, CmdAuctionListItem, CmdAuctionCancel, CmdAuctionPurchase,
		CmdAuctionSearch, CmdAuctionCategoryBrowse, CmdAuctionSellerList, CmdAuctionBidList,
		CmdAuctionPurchaseQty, CmdAuctionBookmarkAdd, CmdAuctionBookmarkDel, CmdAuctionHistoryList,
		CmdAuctionBulkBuy, CmdAuctionQuickSearch, CmdAuctionCategorySearch, CmdAuctionBulkQuote,
		CmdRaidAuctionBid:
		return true
	default:
		return false
	}
}

// The length includes optional zero bytes from the negotiated block cipher.
func auctionBody(p []byte, size, alignment int) bool {
	padded := (size + alignment - 1) / alignment * alignment
	if len(p) != size && len(p) != padded {
		return false
	}
	for _, b := range p[size:] {
		if b != 0 {
			return false
		}
	}
	return true
}

// ValidateAuctionRequest checks the verified boundaries independently of
// business rules. Query fields other than the item ID are deliberately opaque
// until their semantics are verified with nonempty records.
func ValidateAuctionRequest(id uint16, p []byte) error {
	var size, alignment int
	switch id {
	case CmdAuctionPriceInfo:
		size, alignment = 12, 16
	case CmdAuctionSearch:
		if len(p) < 9 {
			return fmt.Errorf("short auction search: %d", len(p))
		}
		size, alignment = auctionSearchFixedSize+8*int(p[6]), 16
	case CmdAuctionCategoryBrowse:
		size, alignment = auctionCategoryBrowseSize, 16
	case CmdAuctionSellerList, CmdAuctionBidList, CmdAuctionHistoryList:
		size, alignment = 0, 8
	case CmdAuctionBookmarkAdd, CmdAuctionBookmarkDel:
		if !auctionBody(p, 4, 8) && !auctionBody(p, 4, 16) {
			return fmt.Errorf("invalid auction command %d body: %d bytes, expected 4 before padding", id, len(p))
		}
		return nil
	case CmdAuctionCancel:
		size, alignment = 8, 16
	case CmdAuctionPurchase:
		size, alignment = 16, 16
	case CmdAuctionPurchaseQty:
		size, alignment = 20, 16
	case CmdRaidAuctionBid:
		size, alignment = 5, 8
	default:
		// Listing has multiple item-type-dependent layouts. Do not decode it
		// or move any items before the attachment/escrow states are supported.
		return fmt.Errorf("command %d does not have a supported request", id)
	}
	if !auctionBody(p, size, alignment) {
		return fmt.Errorf("invalid auction command %d body: %d bytes, expected %d before padding", id, len(p), size)
	}
	if id == CmdRaidAuctionBid && p[0] > 1 {
		return fmt.Errorf("unknown raid-auction bid mode")
	}
	return nil
}

// AuctionPriceInfoWithoutHistory is the empty-market price reply consumed by
// 0x14349a860: item, reference price, two 6*u32 histories, two u8 flags.
func AuctionPriceInfoWithoutHistory(item uint32) []byte {
	p := make([]byte, 1+14*4+2)
	p[0] = 1
	binary.LittleEndian.PutUint32(p[1:5], item)
	return p
}

// AuctionPriceInfo encodes recent price and volume history for CMD 182 (ACK reader 0x14349a860).
func AuctionPriceInfo(item, refPrice uint32, priceHist, volumeHist [6]uint32) []byte {
	p := make([]byte, 1+14*4+2)
	p[0] = 1
	binary.LittleEndian.PutUint32(p[1:5], item)
	binary.LittleEndian.PutUint32(p[5:9], refPrice)
	for i := 0; i < 6; i++ {
		binary.LittleEndian.PutUint32(p[9+i*4:13+i*4], priceHist[i])
		binary.LittleEndian.PutUint32(p[33+i*4:37+i*4], volumeHist[i])
	}
	p[57] = 1
	p[58] = 1
	return p
}

// AuctionEmptyList encodes a genuinely empty local book on each list path.
// ACK 186: u32 search result value + u16 row count + 0x110-byte rows.
// ACK 188: u8 flag + u8 row count + 0x110-byte rows.
// ACK 189: u16 row count + 0x108-byte rows.
func AuctionEmptyList(id uint16) []byte {
	switch id {
	case CmdAuctionSearch, CmdAuctionCategoryBrowse:
		return []byte{1, 0, 0, 0, 0, 0, 0}
	case CmdAuctionSellerList, CmdAuctionBidList:
		return []byte{1, 0, 0}
	case CmdAuctionHistoryList:
		return []byte{1, 0}
	default:
		return nil
	}
}

func AuctionFailure(code uint16) []byte {
	return binary.LittleEndian.AppendUint16([]byte{0}, code)
}

// AuctionHallState encodes NOTI 183 (0xB7, handler 0x143519ec0).
// State 0 closes with toast (DSTR 0xa491), 1 opens with toast (DSTR 0xa490),
// and 2 enables the Auction Hall silently on world entry without a toast.
func AuctionHallState(state byte) []byte {
	return []byte{state}
}
