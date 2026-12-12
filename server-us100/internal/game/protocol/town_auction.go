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
	AuctionSummaryRowSize           = 0xec
	AuctionCategoryAll       uint16 = 51007 // 0xc73f
)

type AuctionListingRequest struct {
	Slot                                        uint16
	Template, Count, StartBid, Total, UnitPrice uint32
}

// DecodeAuctionListing accepts the ordinary fixed-price layout (23+ bytes,
// 32-byte padded stackable or longer equipment layout from 0x14482be30).
// Wait/filter trailing bytes beyond +23 may be populated by the equipment path;
// buyout total price and non-zero buyout sentinel (-1 or explicit Total) are required.
func DecodeAuctionListing(p []byte) (AuctionListingRequest, error) {
	return decodeAuctionListing(p, false)
}

// DecodeAuctionListingLenient accepts equipment & non-zero trailing option bytes
// while keeping strict validation on item, slot, quantity and buyout total.
func DecodeAuctionListingLenient(p []byte) (AuctionListingRequest, error) {
	return decodeAuctionListing(p, true)
}

func decodeAuctionListing(p []byte, allowExtended bool) (AuctionListingRequest, error) {
	if !allowExtended {
		if !auctionBody(p, 32, 8) || p[0] != 0 || binary.LittleEndian.Uint32(p[11:15]) != math.MaxUint32 {
			return AuctionListingRequest{}, fmt.Errorf("unsupported auction listing layout")
		}
		for _, b := range p[23:] {
			if b != 0 {
				return AuctionListingRequest{}, fmt.Errorf("unsupported auction listing option")
			}
		}
	} else {
		if len(p) < 23 || (p[0] != 0 && p[0] != 0x0e && p[0] != 0x23) {
			return AuctionListingRequest{}, fmt.Errorf("unsupported extended auction listing layout")
		}
	}
	x := AuctionListingRequest{
		Slot: binary.LittleEndian.Uint16(p[1:]), Template: binary.LittleEndian.Uint32(p[3:]),
		Count: binary.LittleEndian.Uint32(p[7:]), StartBid: binary.LittleEndian.Uint32(p[11:15]),
		Total: binary.LittleEndian.Uint32(p[15:]), UnitPrice: binary.LittleEndian.Uint32(p[19:]),
	}
	if allowExtended && (x.Total == 0 || x.Total == math.MaxUint32) {
		// If client sent start bid only in +11:+15 without separate buyout, treat it cleanly if non-zero & != -1.
		if x.StartBid != 0 && x.StartBid != math.MaxUint32 {
			x.Total = x.StartBid
			if x.UnitPrice == 0 && x.Count > 0 && x.Total%x.Count == 0 {
				x.UnitPrice = x.Total / x.Count
			}
		}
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

type AuctionSearchQuery struct {
	Page          uint32
	Sort          byte
	Category      uint16
	Templates     map[uint32]bool
	MinUpgrade    byte
	MaxUpgrade    byte
	MinRefine     byte
	MaxRefine     byte
	MinLevel      byte
	MaxLevel      byte
	Rarity        byte
	HasRarity     bool
	MinPrice      uint32
	MaxPrice      uint32
	ColumnSortDir [6]uint16
}

func DecodeAuctionSearchQuery(p []byte) (AuctionSearchQuery, error) {
	if err := ValidateAuctionRequest(CmdAuctionSearch, p); err != nil {
		return AuctionSearchQuery{}, err
	}
	n := int(p[6])
	q := AuctionSearchQuery{
		Page:       binary.LittleEndian.Uint32(p[0:4]),
		MinUpgrade: p[4],
		MaxUpgrade: p[5],
		Category:   binary.LittleEndian.Uint16(p[7:9]),
		Templates:  make(map[uint32]bool, n),
	}
	for i := 0; i < n; i++ {
		item := binary.LittleEndian.Uint32(p[9+8*i:])
		if item != 0 && item != math.MaxUint32 {
			q.Templates[item] = true
		}
	}
	base := 9 + 8*n
	if len(p) >= base+9+8 {
		q.MinRefine = p[base+6]
		q.MaxRefine = p[base+7]
		q.Sort = p[base+8]
		q.MinPrice = binary.LittleEndian.Uint32(p[base+9:])
		q.MaxPrice = binary.LittleEndian.Uint32(p[base+13:])
	}
	if len(p) >= base+29 {
		for i := 0; i < 6; i++ {
			q.ColumnSortDir[i] = binary.LittleEndian.Uint16(p[base+17+i*2:])
		}
	}
	return q, nil
}

// DecodeAuctionCategoryBrowse parses CMD 187 (0xbb), verified at 0x1448370e0..0x14483723c.
func DecodeAuctionCategoryBrowse(p []byte) (AuctionSearchQuery, error) {
	if err := ValidateAuctionRequest(CmdAuctionCategoryBrowse, p); err != nil {
		return AuctionSearchQuery{}, err
	}
	q := AuctionSearchQuery{
		Page:       binary.LittleEndian.Uint32(p[0:4]),
		Category:   binary.LittleEndian.Uint16(p[4:6]),
		Rarity:     p[6],
		HasRarity:  p[6] < 8,
		MinUpgrade: p[7],
		MaxUpgrade: p[8],
		MinLevel:   p[9],
		MaxLevel:   p[10],
		MinRefine:  p[17],
		MaxRefine:  p[18],
		Sort:       p[19],
		MinPrice:   binary.LittleEndian.Uint32(p[20:24]),
		MaxPrice:   binary.LittleEndian.Uint32(p[24:28]),
	}
	for i := 0; i < 6; i++ {
		q.ColumnSortDir[i] = binary.LittleEndian.Uint16(p[28+i*2:])
	}
	return q, nil
}

func AuctionSearchTemplates(p []byte) (map[uint32]bool, error) {
	q, err := DecodeAuctionSearchQuery(p)
	if err != nil {
		return nil, err
	}
	return q.Templates, nil
}

type AuctionMaterialRow struct {
	ID                          uint64
	Template, Count, TotalPrice uint32
	BidPrice                    uint32
	RemainingHours              uint8
	ItemRecord                  [CurrentItemRecordSize]byte
	HasItemRecord               bool
}

// AuctionStackableItem encodes a stackable item in the Auction Hall stItemInfo
// layout parsed by 0x14391a9e0 (distinct from NOTI 13 inventory rows):
// +0x02 u32 template, +0x06 u8 upgrade (0 for stackables), +0x07 u32 count.
// The stackable ctor (0x1439fbc40 -> 0x14391dc70 -> 0x1439fbf80) takes the item
// count from +0x07; the row tooltip 0x1448154a0 divides row total by it, so the
// NOTI 13 layout (count at +0x06) yields count>>8 == 0 and crashes with
// 0xC0000094 at 0x1448156c6.
func AuctionStackableItem(template, count uint32) [CurrentItemRecordSize]byte {
	var p [CurrentItemRecordSize]byte
	binary.LittleEndian.PutUint32(p[2:], template)
	binary.LittleEndian.PutUint32(p[7:], count)
	return p
}

// AuctionMaterialList writes only the proven ordinary item prefix and fixed
// price fields. 0x14481c0a9 copies the slab to +0x4d8; 0x14481c118 decodes
// the item at +0x4f1 and uses +0x4ec as its amount.
func AuctionMaterialList(id uint16, rows []AuctionMaterialRow) ([]byte, error) {
	return AuctionPagedList(id, uint32(len(rows)), rows)
}

// AuctionPagedList encodes CMD 186 search results (with full totalCount header for
// client pagination at 10 rows/page) or CMD 188 seller listings (up to 30 rows,
// native layout mapped at 0x14349b0c0 / 0x144819efa).
func AuctionPagedList(id uint16, totalCount uint32, rows []AuctionMaterialRow) ([]byte, error) {
	var p []byte
	switch id {
	case CmdAuctionSearch, CmdAuctionCategoryBrowse:
		if len(rows) > 128 {
			return nil, fmt.Errorf("too many auction results")
		}
		if totalCount < uint32(len(rows)) {
			totalCount = uint32(len(rows))
		}
		p = add16(add32([]byte{1}, totalCount), uint16(len(rows)))
	case CmdAuctionSellerList:
		if len(rows) > 30 {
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
		bid := x.BidPrice
		if bid == 0 {
			bid = math.MaxUint32
		}
		hours := x.RemainingHours
		if hours == 0 {
			hours = 24
		}
		item := AuctionStackableItem(x.Template, x.Count)
		if x.HasItemRecord {
			item = x.ItemRecord
			item[0], item[1] = 0, 0
		}
		var b [AuctionRowSize]byte
		if id == CmdAuctionSellerList {
			binary.LittleEndian.PutUint64(b[0x00:], x.ID)
			binary.LittleEndian.PutUint32(b[0x08:], bid)
			binary.LittleEndian.PutUint32(b[0x0c:], x.TotalPrice)
			b[0x1d] = hours
			copy(b[0x1e:], item[:0xb1])
			binary.LittleEndian.PutUint32(b[0x108:], x.Count)
		} else {
			binary.LittleEndian.PutUint64(b[0x00:], x.ID)
			binary.LittleEndian.PutUint32(b[0x0c:], bid)
			binary.LittleEndian.PutUint32(b[0x10:], x.TotalPrice)
			binary.LittleEndian.PutUint32(b[0x14:], x.Count)
			b[0x18] = hours
			copy(b[0x19:], item[:0xb1])
		}
		p = append(p, b[:]...)
	}
	return p, nil
}

// AuctionHistoryRow is one 0x110-byte entry for ACK 1839 (0x72f -> 0x1434ba210 -> 0x14481a6c3).
type AuctionHistoryRow struct {
	ID            uint64
	ServerID      byte
	DateLabel     string
	TradeKind     byte // 0=sold, 1=bought
	Price         uint32
	Count         uint32
	SubTradeCount uint32
	UnitPrice     uint32
	ItemRecord    [CurrentItemRecordSize]byte
}

// AuctionHistoryList encodes ACK 1839 (0x72f): u8 1 + u8 count + count * 0x110 bytes.
func AuctionHistoryList(rows []AuctionHistoryRow) ([]byte, error) {
	if len(rows) > 50 {
		rows = rows[:50]
	}
	p := []byte{1, byte(len(rows))}
	seen := make(map[uint64]bool, len(rows))
	for _, r := range rows {
		if r.ID == 0 || seen[r.ID] {
			return nil, fmt.Errorf("invalid or duplicate auction history ID")
		}
		seen[r.ID] = true
		sub := r.SubTradeCount
		if sub == 0 {
			sub = 1
		}
		var b [AuctionRowSize]byte
		binary.LittleEndian.PutUint64(b[0x00:], r.ID)
		b[0x08] = r.ServerID
		dateBytes := []byte(r.DateLabel)
		if len(dateBytes) > 12 {
			dateBytes = dateBytes[:12]
		}
		copy(b[0x09:0x15], dateBytes)
		b[0x15] = 0
		b[0x16] = r.TradeKind
		binary.LittleEndian.PutUint32(b[0x18:], r.Price)
		binary.LittleEndian.PutUint32(b[0x1c:], r.Count)
		binary.LittleEndian.PutUint32(b[0x20:], sub)
		binary.LittleEndian.PutUint32(b[0x24:], r.UnitPrice)
		r.ItemRecord[0], r.ItemRecord[1] = 0, 0
		copy(b[0x28:], r.ItemRecord[:0xb1])
		p = append(p, b[:]...)
	}
	return p, nil
}

// DecodeAuctionBookmark parses CMD 1837 / CMD 1838 (u32 template).
func DecodeAuctionBookmark(p []byte) (uint32, error) {
	if !auctionBody(p, 4, 8) && !auctionBody(p, 4, 16) {
		return 0, fmt.Errorf("invalid auction bookmark request len %d", len(p))
	}
	tmpl := binary.LittleEndian.Uint32(p[:4])
	if tmpl == 0 {
		return 0, fmt.Errorf("zero template in auction bookmark")
	}
	return tmpl, nil
}

// DecodeAuctionQuickSearch parses CMD 1841 (0x731): u8 count + count*(u32 id, u32 extra).
func DecodeAuctionQuickSearch(p []byte) ([]uint32, error) {
	if len(p) < 1 {
		return nil, fmt.Errorf("short quick search")
	}
	n := int(p[0])
	if !auctionBody(p, 1+8*n, 8) && !auctionBody(p, 1+8*n, 16) {
		return nil, fmt.Errorf("invalid quick search body len %d for count %d", len(p), n)
	}
	ids := make([]uint32, 0, n)
	for i := 0; i < n; i++ {
		id := binary.LittleEndian.Uint32(p[1+8*i:])
		if id != 0 && id != math.MaxUint32 {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// DecodeAuctionCategorySearch parses CMD 1842 (0x732): u16 categoryCode.
func DecodeAuctionCategorySearch(p []byte) (uint16, error) {
	if !auctionBody(p, 2, 8) && !auctionBody(p, 2, 16) {
		return 0, fmt.Errorf("invalid category search len %d", len(p))
	}
	return binary.LittleEndian.Uint16(p[:2]), nil
}

// AuctionSummaryRow is one 0xec-byte entry for ACK 1841 / 1842 (0x14349acc0 -> 0x144831bc0).
type AuctionSummaryRow struct {
	ItemRecord [CurrentItemRecordSize]byte
	Timestamp  uint32 // +0xe4: Unix timestamp rendered by localtime32 at 0x14481a5a3
	UnitPrice  uint32 // +0xe8: price rendered at 0x14481a3f3
}

// AuctionSummaryList encodes ACK 1841 / 1842: u8 1 + u8 count + count * 0xec bytes.
func AuctionSummaryList(rows []AuctionSummaryRow) ([]byte, error) {
	if len(rows) > 100 {
		rows = rows[:100]
	}
	p := []byte{1, byte(len(rows))}
	for _, r := range rows {
		var b [AuctionSummaryRowSize]byte
		r.ItemRecord[0], r.ItemRecord[1] = 0, 0
		copy(b[0x00:0xb1], r.ItemRecord[:0xb1])
		binary.LittleEndian.PutUint32(b[0xe4:0xe8], r.Timestamp)
		binary.LittleEndian.PutUint32(b[0xe8:0xec], r.UnitPrice)
		p = append(p, b[:]...)
	}
	return p, nil
}

type AuctionBulkQuoteEntry struct {
	ID        uint64
	UnitPrice uint32
	Count     uint32
}

// DecodeAuctionBulkQuote parses CMD 1843 (0x733).
func DecodeAuctionBulkQuote(p []byte) (template uint32, count uint32, err error) {
	template, _, _, count, _, err = DecodeAuctionBulkQuoteFull(p)
	return template, count, err
}

// DecodeAuctionBulkQuoteFull parses both the 4-8 byte quote query and the native
// 14+8*n bulk-buy confirmation packet sent at 0x140799da4.
func DecodeAuctionBulkQuoteFull(p []byte) (template uint32, flag byte, unitPrice uint32, count uint32, ids []uint64, err error) {
	if len(p) < 4 {
		return 0, 0, 0, 0, nil, fmt.Errorf("short bulk quote request")
	}
	template = binary.LittleEndian.Uint32(p[:4])
	if template == 0 {
		return 0, 0, 0, 0, nil, fmt.Errorf("zero template in bulk quote")
	}
	if len(p) >= 14 {
		n := int(p[13])
		if auctionBody(p, 14+8*n, 8) || auctionBody(p, 14+8*n, 16) {
			flag = p[4]
			unitPrice = binary.LittleEndian.Uint32(p[5:9])
			count = binary.LittleEndian.Uint32(p[9:13])
			ids = make([]uint64, 0, n)
			for i := 0; i < n; i++ {
				id := binary.LittleEndian.Uint64(p[14+8*i:])
				if id != 0 {
					ids = append(ids, id)
				}
			}
			return template, flag, unitPrice, count, ids, nil
		}
	}
	if len(p) >= 8 {
		count = binary.LittleEndian.Uint32(p[4:8])
	}
	return template, 0, 0, count, nil, nil
}

// DecodeAuctionBulkBuy parses CMD 1840 (0x730): u64 listingID (8 bytes at 0x14481603b).
func DecodeAuctionBulkBuy(p []byte) ([]uint64, error) {
	if len(p) < 8 {
		return nil, fmt.Errorf("short bulk buy request")
	}
	id := binary.LittleEndian.Uint64(p[:8])
	if id == 0 {
		return nil, fmt.Errorf("zero id in bulk buy")
	}
	return []uint64{id}, nil
}

// AuctionBulkQuoteAck encodes ACK 1843 (0x733 -> 0x14349ade0).
func AuctionBulkQuoteAck(template uint32, entries []AuctionBulkQuoteEntry) []byte {
	if len(entries) > 255 {
		entries = entries[:255]
	}
	p := add32([]byte{1}, template)
	p = append(p, byte(len(entries)))
	for _, e := range entries {
		p = binary.LittleEndian.AppendUint64(p, e.ID)
		p = add32(p, e.UnitPrice)
		p = add32(p, e.Count)
	}
	return p
}

// AuctionBulkBuyAck encodes ACK 1840 (0x730 -> 0x1434ba0b0).
func AuctionBulkBuyAck(firstID uint64, boughtCount uint16, rows [][3]uint32) []byte {
	if len(rows) > 255 {
		rows = rows[:255]
	}
	p := binary.LittleEndian.AppendUint64([]byte{1}, firstID)
	p = add16(p, boughtCount)
	p = append(p, byte(len(rows)))
	for _, r := range rows {
		p = add32(add32(add32(p, r[0]), r[1]), r[2])
	}
	return p
}

type AuctionMailboxAttachment struct {
	ID              uint64
	Template, Count uint32
	Gold            uint32
	ItemRecord      *[CurrentItemRecordSize]byte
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
		if x.ItemRecord != nil {
			item = *x.ItemRecord
			item[0], item[1] = 0, 0
		}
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
