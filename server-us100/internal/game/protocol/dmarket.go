package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	CmdDMarketGoodsList   uint16 = 1727 // 0x6bf PB_ENUM_CMDPACKET_GOODS_LIST_DMARKET
	CmdDMarketGoodsProc   uint16 = 1728 // 0x6c0 PB_ENUM_CMDPACKET_GOODS_DMARKET_PROC
	CmdDMarketGiveLike    uint16 = 1729 // 0x6c1 PB_ENUM_CMDPACKET_DMARKET_GIVE_LIKE_POINT
	CmdDMarketCheckRegCnt uint16 = 1730 // 0x6c2 PB_ENUM_CMDPACKET_CHECK_REG_GOODS_CNT_BY_USER
	CmdDMarketFindData    uint16 = 1731 // 0x6c3 PB_ENUM_CMDPACKET_DMARKET_FIND_DATA

	NotiDMarketDPAvatar      uint16 = 1775 // 0x6ef PB_ENUM_NOTIPACKET_DP_AVATAR_DMARKET
	NotiDMarketWeeklyRankTop uint16 = 1777 // 0x6f1 PB_ENUM_NOTIPACKET_LOBBY_AVATAR_WEEKLY_RANK_TOP_DMARKET
	NotiDMarketInterestList  uint16 = 1778 // 0x6f2 PB_ENUM_NOTIPACKET_DMARKET_INTEREST_GOODS_LIST
	NotiDMarketRegItemHash   uint16 = 1779 // 0x6f3 PB_ENUM_NOTIPACKET_PSTAGE_REGISTERED_ITEM_HASH_DMARKET
	NotiDMarketGoodsExpired  uint16 = 1780 // 0x6f4 PB_ENUM_NOTIPACKET_DMARKET_GOODS_EXPIRED_NOTI
)

const (
	DMarketMarketAvatar    uint32 = 1
	DMarketMarketHall      uint32 = 2
	DMarketMarketWishlist  uint32 = 6
	DMarketProcBuy         uint32 = 1
	DMarketProcRegister    uint32 = 2
	DMarketProcCancel      uint32 = 3
	DMarketProcExtend      uint32 = 4
	DMarketLikeActionAdd   uint32 = 1
	DMarketLikeActionClear uint32 = 2
)

type DMarketEmblemInfo struct {
	SocketColors []uint32
	EmblemIDs    []uint32
}

type DMarketOptionInfo struct {
	Options []uint32
}

type DMarketAvatarItem struct {
	ItemID        uint32
	OptionVal     uint32
	Emblems       *DMarketEmblemInfo
	Options       *DMarketOptionInfo
	SlotOrCloneID uint32
	DyeColor      uint32
	Flags         uint32
}

type DMarketDPAvatar struct {
	GoodsID     uint32
	Items       []DMarketAvatarItem
	Job         uint32
	Name        string
	LikeOrPrice uint32
	RankOrSlot  uint32
	GrowType    uint32
}

type DMarketReturnData struct {
	GoodsID         uint32
	SellerCharacID  uint32
	SellerName      string
	CategoryTag     uint32 // f4: 1..20 from dmarket/hashtag.etc
	ThemeTag        uint32 // f5: 1..23 from dmarket/hashtag.etc
	Price           uint32 // f6
	ExpireTime      uint32 // f7
	SaleOrTradeTime uint32 // f8: sale timestamp for market price tab (fallback RegTime)
	RegTime         uint32 // f9
	LikeCount       uint32 // f10: verified at rsi+0x620 -> 0x10e2d10
	EmblemGrade     uint32 // f11: must be in {0, 1, 2, 3, 4, 99}
	Items           []DMarketAvatarItem
	TitleID         uint32 // f13: +0x70
	Title           string // f14
	Job             uint32 // f15: +0x74
	RankOrTier      uint32 // f16: +0x78 -> 0x10e4a40
	State           uint32 // f17: must be in 0..7
	LastUpdateTime  uint32 // f18
}

type DMarketGoodsListRequest struct {
	ListType           uint32
	GoodsIDs           []uint32
	HasJob             bool
	Job                uint32
	ValF5              uint32
	OutfitKind         uint32   // f6: 1=Custom/普通搭配, 2=Set/套装
	RarityFilter       uint32   // f7: 1=普通, 2=稀有, 4=混合
	FilterF8           uint32   // f8
	TitleIDs           []uint32 // f10: repeated avatar set/look title IDs
	HasEmblemGrade     bool
	EmblemGrade        uint32 // f11: 1=青铜, 2=银色, 3=金币, 4=白金, 99=混合
	HasCategoryTag     bool
	CategoryTag        uint32 // f12: 1..20 from dmarket/hashtag.etc
	HasThemeTag        bool
	ThemeTag           uint32     // f13: 1..23 from dmarket/hashtag.etc
	SortType           uint32     // f14: 1/2=latest, 4=price ASC, 5=price DESC, 7=expire ASC, 10=last traded
	FlagF15            bool       // f15
	SlotItemIDs        [10]uint32 // f16..f25
	HasPieceCountRange bool       // f26
	MinPieces          uint32     // f27
	MaxPieces          uint32     // f28
	HasPriceRange      bool       // f29
	PriceMin           uint32     // f30
	PriceMax           uint32     // f31
	ValF32             uint32     // f32
	ValF33             uint32     // f33
	SearchText         string     // f34
	Page               uint32     // f35
	HasEmblemFilter    bool       // f36
	EmblemIDs          []uint32   // f37
	HasAvatarFilter    bool       // f38
	AvatarItemIDs      []uint32   // f39
	Extra              uint32     // f40
}

type DMarketGoodsListResponse struct {
	Result      uint32
	ListType    uint32 // Must be in 0..8
	Items       []DMarketReturnData
	TotalCount  uint32 // field 4: total matching item count; DFO.exe computes ceil(TotalCount/6)
	CurrentPage uint32
}

type DMarketProcItemEntry struct {
	SlotOrIndex uint32
	ItemID      uint32
	CountOrFlag uint32
	Values      []uint32
}

type DMarketGoodsProcRequest struct {
	MarketType uint32
	ProcType   uint32
	GoodsID    uint32
	Price      uint32
	StateOrF6  uint32
	ValF7      uint32
	ValF8      uint32
	Job        uint32
	GrowType   uint32
	ValF11     uint32
	ValF12     uint32
	Grade      uint32
	Items      []DMarketProcItemEntry
	ExpireTime uint32
	Title      string
	TagStr1    string
	TagStr2    string
	JobOrFlag  uint32
}

type DMarketGoodsProcResponse struct {
	Result      uint32
	ProcType    uint32 // Must be in 0..8
	GoodsID     uint32
	Extra       uint32
	MarketType  uint32 // Must be in 0..8
	PriceOrGold uint32
	FeeOrCount  uint32
}

type DMarketGiveLikeRequest struct {
	GoodsID uint32
	Action  uint32
	Extra   uint32
}

type DMarketFindDataRequest struct {
	ListType uint32
	GoodsIDs []uint32
}

type DMarketFindDataPair struct {
	GoodsID   uint32
	LikeCount uint32
}

// --- Framing helpers ---

func unwrapDMarketProto(p []byte) ([]byte, error) {
	if len(p) == 0 {
		return nil, nil
	}
	if len(p) < 4 {
		return nil, fmt.Errorf("dmarket packet too short: %d bytes", len(p))
	}
	n := int(binary.LittleEndian.Uint32(p[:4]))
	if n < 0 || 4+n > len(p) {
		return nil, fmt.Errorf("dmarket proto length %d exceeds payload %d", n, len(p)-4)
	}
	return p[4 : 4+n], nil
}

func frameDMarketCMD(ok bool, pb []byte) []byte {
	status := byte(0)
	if ok {
		status = 1
	}
	out := make([]byte, 0, 5+len(pb))
	out = append(out, status)
	out = add32(out, uint32(len(pb)))
	return append(out, pb...)
}

func frameDMarketNoti(pb []byte) []byte {
	out := make([]byte, 0, 4+len(pb))
	out = add32(out, uint32(len(pb)))
	return append(out, pb...)
}

// --- Minimal protobuf wire encoder/decoder ---

func pbAppendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbAppendTag(b []byte, field uint32, wireType uint32) []byte {
	return pbAppendVarint(b, uint64((field<<3)|wireType))
}

func pbAppendUint32(b []byte, field uint32, v uint32) []byte {
	b = pbAppendTag(b, field, 0)
	return pbAppendVarint(b, uint64(v))
}

func pbAppendUint32IfNonZero(b []byte, field uint32, v uint32) []byte {
	if v == 0 {
		return b
	}
	return pbAppendUint32(b, field, v)
}

func pbAppendBytes(b []byte, field uint32, data []byte) []byte {
	b = pbAppendTag(b, field, 2)
	b = pbAppendVarint(b, uint64(len(data)))
	return append(b, data...)
}

func pbAppendString(b []byte, field uint32, s string) []byte {
	if s == "" {
		return b
	}
	return pbAppendBytes(b, field, []byte(s))
}

func pbConsumeVarint(b []byte) (uint64, int, bool) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1, true
		}
	}
	return 0, 0, false
}

func pbConsumeBytes(b []byte) ([]byte, int, bool) {
	l, n, ok := pbConsumeVarint(b)
	if !ok || uint64(n)+l > uint64(len(b)) {
		return nil, 0, false
	}
	end := n + int(l)
	return b[n:end], end, true
}

func pbSkipField(b []byte, wireType uint32) (int, bool) {
	switch wireType {
	case 0:
		_, n, ok := pbConsumeVarint(b)
		return n, ok
	case 1:
		if len(b) < 8 {
			return 0, false
		}
		return 8, true
	case 2:
		_, n, ok := pbConsumeBytes(b)
		return n, ok
	case 5:
		if len(b) < 4 {
			return 0, false
		}
		return 4, true
	default:
		return 0, false
	}
}

func pbParsePackedUint32(b []byte) ([]uint32, bool) {
	var out []uint32
	for len(b) > 0 {
		v, n, ok := pbConsumeVarint(b)
		if !ok {
			return nil, false
		}
		out = append(out, uint32(v))
		b = b[n:]
	}
	return out, true
}

// --- Enum sanitizers matching DFO.exe MergePartial validators ---

func sanitizeDMarketListType(v uint32) uint32 {
	if v > 8 {
		return 0
	}
	return v
}

func sanitizeDMarketGrade(v uint32) uint32 {
	switch v {
	case 0, 1, 2, 3, 4, 99:
		return v
	default:
		return 0
	}
}

func sanitizeDMarketState(v uint32) uint32 {
	if v > 7 {
		return 0
	}
	return v
}

// --- Sub-message encoders ---

func encodeDMarketEmblemInfo(e *DMarketEmblemInfo) []byte {
	var b []byte
	for _, c := range e.SocketColors {
		b = pbAppendUint32(b, 1, c)
	}
	for _, id := range e.EmblemIDs {
		b = pbAppendUint32(b, 2, id)
	}
	return b
}

func encodeDMarketOptionInfo(o *DMarketOptionInfo) []byte {
	var b []byte
	for _, v := range o.Options {
		b = pbAppendUint32(b, 1, v)
	}
	return b
}

func encodeDMarketAvatarItem(it DMarketAvatarItem) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, it.ItemID)
	b = pbAppendUint32IfNonZero(b, 2, it.OptionVal)
	if it.Emblems != nil && (len(it.Emblems.SocketColors) > 0 || len(it.Emblems.EmblemIDs) > 0) {
		b = pbAppendBytes(b, 3, encodeDMarketEmblemInfo(it.Emblems))
	}
	if it.Options != nil && len(it.Options.Options) > 0 {
		b = pbAppendBytes(b, 4, encodeDMarketOptionInfo(it.Options))
	}
	b = pbAppendUint32IfNonZero(b, 5, it.SlotOrCloneID)
	b = pbAppendUint32IfNonZero(b, 6, it.DyeColor)
	b = pbAppendUint32IfNonZero(b, 7, it.Flags)
	return b
}

func encodeDMarketDPAvatar(av DMarketDPAvatar) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, av.GoodsID)
	for _, it := range av.Items {
		b = pbAppendBytes(b, 2, encodeDMarketAvatarItem(it))
	}
	b = pbAppendUint32(b, 3, av.Job)
	b = pbAppendString(b, 4, av.Name)
	b = pbAppendUint32IfNonZero(b, 5, av.LikeOrPrice)
	b = pbAppendUint32IfNonZero(b, 6, av.RankOrSlot)
	b = pbAppendUint32IfNonZero(b, 7, av.GrowType)
	return b
}

func encodeDMarketReturnData(d DMarketReturnData) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, d.GoodsID)
	b = pbAppendUint32(b, 2, d.SellerCharacID)
	b = pbAppendString(b, 3, d.SellerName)
	b = pbAppendUint32(b, 4, d.CategoryTag)
	b = pbAppendUint32(b, 5, d.ThemeTag)
	b = pbAppendUint32(b, 6, d.Price)
	b = pbAppendUint32(b, 7, d.ExpireTime)
	saleTime := d.SaleOrTradeTime
	if saleTime == 0 {
		saleTime = d.RegTime
	}
	b = pbAppendUint32(b, 8, saleTime)
	b = pbAppendUint32(b, 9, d.RegTime)
	b = pbAppendUint32IfNonZero(b, 10, d.LikeCount)
	b = pbAppendUint32(b, 11, sanitizeDMarketGrade(d.EmblemGrade))
	for _, it := range d.Items {
		b = pbAppendBytes(b, 12, encodeDMarketAvatarItem(it))
	}
	b = pbAppendUint32IfNonZero(b, 13, d.TitleID)
	b = pbAppendString(b, 14, d.Title)
	b = pbAppendUint32IfNonZero(b, 15, d.Job)
	b = pbAppendUint32IfNonZero(b, 16, d.RankOrTier)
	b = pbAppendUint32(b, 17, sanitizeDMarketState(d.State))
	b = pbAppendUint32IfNonZero(b, 18, d.LastUpdateTime)
	return b
}

// --- CMD 1727: GOODS_LIST_DMARKET ---

func DecodeDMarketGoodsListRequest(p []byte) (DMarketGoodsListRequest, error) {
	pb, err := unwrapDMarketProto(p)
	if err != nil {
		return DMarketGoodsListRequest{}, err
	}
	var req DMarketGoodsListRequest
	for len(pb) > 0 {
		tag, n, ok := pbConsumeVarint(pb)
		if !ok {
			return req, fmt.Errorf("dmarket 1727 invalid tag")
		}
		pb = pb[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if fnum == 2 && wtype == 2 {
			sub, sn, ok := pbConsumeBytes(pb)
			if !ok {
				return req, fmt.Errorf("dmarket 1727 invalid filter submessage")
			}
			pb = pb[sn:]
			if err := decodeDMarketGoodsListFilter(sub, &req); err != nil {
				return req, err
			}
			continue
		}
		sk, ok := pbSkipField(pb, wtype)
		if !ok {
			return req, fmt.Errorf("dmarket 1727 skip field %d failed", fnum)
		}
		pb = pb[sk:]
	}
	return req, nil
}

func decodeDMarketGoodsListFilter(b []byte, req *DMarketGoodsListRequest) error {
	for len(b) > 0 {
		tag, n, ok := pbConsumeVarint(b)
		if !ok {
			return fmt.Errorf("dmarket 1727 filter invalid tag")
		}
		b = b[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if wtype == 0 {
			v, vn, ok := pbConsumeVarint(b)
			if !ok {
				return fmt.Errorf("dmarket 1727 filter invalid varint for f%d", fnum)
			}
			b = b[vn:]
			switch fnum {
			case 2:
				req.ListType = uint32(v)
			case 3:
				req.GoodsIDs = append(req.GoodsIDs, uint32(v))
			case 4:
				req.HasJob = true
				req.Job = uint32(v)
			case 5:
				req.ValF5 = uint32(v)
			case 6:
				req.OutfitKind = uint32(v)
			case 7:
				req.RarityFilter = uint32(v)
			case 8:
				req.FilterF8 = uint32(v)
			case 10:
				req.TitleIDs = append(req.TitleIDs, uint32(v))
			case 11:
				req.HasEmblemGrade = true
				req.EmblemGrade = uint32(v)
			case 12:
				req.HasCategoryTag = true
				req.CategoryTag = uint32(v)
			case 13:
				req.HasThemeTag = true
				req.ThemeTag = uint32(v)
			case 14:
				req.SortType = uint32(v)
			case 15:
				req.FlagF15 = v != 0
			case 16, 17, 18, 19, 20, 21, 22, 23, 24, 25:
				req.SlotItemIDs[fnum-16] = uint32(v)
			case 26:
				req.HasPieceCountRange = v != 0
			case 27:
				req.MinPieces = uint32(v)
			case 28:
				req.MaxPieces = uint32(v)
			case 29:
				req.HasPriceRange = v != 0
			case 30:
				req.PriceMin = uint32(v)
			case 31:
				req.PriceMax = uint32(v)
			case 32:
				req.ValF32 = uint32(v)
			case 33:
				req.ValF33 = uint32(v)
			case 35:
				req.Page = uint32(v)
			case 36:
				req.HasEmblemFilter = v != 0
			case 37:
				req.EmblemIDs = append(req.EmblemIDs, uint32(v))
			case 38:
				req.HasAvatarFilter = v != 0
			case 39:
				req.AvatarItemIDs = append(req.AvatarItemIDs, uint32(v))
			case 40:
				req.Extra = uint32(v)
			}
			continue
		}
		if wtype == 2 {
			raw, rn, ok := pbConsumeBytes(b)
			if !ok {
				return fmt.Errorf("dmarket 1727 filter invalid bytes for f%d", fnum)
			}
			b = b[rn:]
			switch fnum {
			case 3:
				req.GoodsIDs = append(req.GoodsIDs, decodeDMarketGoodsIDBox(raw)...)
			case 34:
				req.SearchText = string(raw)
			case 10:
				if vals, ok := pbParsePackedUint32(raw); ok {
					req.TitleIDs = append(req.TitleIDs, vals...)
				}
			case 37:
				if vals, ok := pbParsePackedUint32(raw); ok {
					req.EmblemIDs = append(req.EmblemIDs, vals...)
				}
			case 39:
				if vals, ok := pbParsePackedUint32(raw); ok {
					req.AvatarItemIDs = append(req.AvatarItemIDs, vals...)
				}
			}
			continue
		}
		sk, ok := pbSkipField(b, wtype)
		if !ok {
			return fmt.Errorf("dmarket 1727 filter skip f%d failed", fnum)
		}
		b = b[sk:]
	}
	return nil
}

func decodeDMarketGoodsIDBox(b []byte) []uint32 {
	var out []uint32
	for len(b) > 0 {
		tag, n, ok := pbConsumeVarint(b)
		if !ok {
			break
		}
		b = b[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if fnum == 1 && wtype == 0 {
			v, vn, ok := pbConsumeVarint(b)
			if !ok {
				break
			}
			b = b[vn:]
			out = append(out, uint32(v))
			continue
		}
		if fnum == 1 && wtype == 2 {
			raw, rn, ok := pbConsumeBytes(b)
			if !ok {
				break
			}
			b = b[rn:]
			if vals, ok := pbParsePackedUint32(raw); ok {
				out = append(out, vals...)
			}
			continue
		}
		sk, ok := pbSkipField(b, wtype)
		if !ok {
			break
		}
		b = b[sk:]
	}
	return out
}

func EncodeDMarketGoodsListResponse(ok bool, resp DMarketGoodsListResponse) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, resp.Result)
	b = pbAppendUint32(b, 2, sanitizeDMarketListType(resp.ListType))
	for _, it := range resp.Items {
		b = pbAppendBytes(b, 3, encodeDMarketReturnData(it))
	}
	b = pbAppendUint32(b, 4, resp.TotalCount)
	b = pbAppendUint32(b, 5, resp.CurrentPage)
	return frameDMarketCMD(ok, b)
}

// --- CMD 1728: GOODS_DMARKET_PROC ---

func DecodeDMarketGoodsProcRequest(p []byte) (DMarketGoodsProcRequest, error) {
	pb, err := unwrapDMarketProto(p)
	if err != nil {
		return DMarketGoodsProcRequest{}, err
	}
	var req DMarketGoodsProcRequest
	for len(pb) > 0 {
		tag, n, ok := pbConsumeVarint(pb)
		if !ok {
			return req, fmt.Errorf("dmarket 1728 invalid tag")
		}
		pb = pb[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if fnum == 2 && wtype == 2 {
			sub, sn, ok := pbConsumeBytes(pb)
			if !ok {
				return req, fmt.Errorf("dmarket 1728 invalid submessage")
			}
			pb = pb[sn:]
			if err := decodeDMarketGoodsProcSub(sub, &req); err != nil {
				return req, err
			}
			continue
		}
		sk, ok := pbSkipField(pb, wtype)
		if !ok {
			return req, fmt.Errorf("dmarket 1728 skip f%d failed", fnum)
		}
		pb = pb[sk:]
	}
	return req, nil
}

func decodeDMarketGoodsProcSub(b []byte, req *DMarketGoodsProcRequest) error {
	for len(b) > 0 {
		tag, n, ok := pbConsumeVarint(b)
		if !ok {
			return fmt.Errorf("dmarket 1728 sub invalid tag")
		}
		b = b[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if wtype == 0 {
			v, vn, ok := pbConsumeVarint(b)
			if !ok {
				return fmt.Errorf("dmarket 1728 sub invalid varint f%d", fnum)
			}
			b = b[vn:]
			switch fnum {
			case 2:
				req.MarketType = uint32(v)
			case 3:
				req.ProcType = uint32(v)
			case 4:
				req.GoodsID = uint32(v)
			case 5:
				req.Price = uint32(v)
			case 6:
				req.StateOrF6 = uint32(v)
			case 7:
				req.ValF7 = uint32(v)
			case 8:
				req.ValF8 = uint32(v)
			case 9:
				req.Job = uint32(v)
			case 10:
				req.GrowType = uint32(v)
			case 11:
				req.ValF11 = uint32(v)
			case 12:
				req.ValF12 = uint32(v)
			case 13:
				req.Grade = uint32(v)
			case 15:
				req.ExpireTime = uint32(v)
			case 19:
				req.JobOrFlag = uint32(v)
			}
			continue
		}
		if wtype == 2 {
			raw, rn, ok := pbConsumeBytes(b)
			if !ok {
				return fmt.Errorf("dmarket 1728 sub invalid bytes f%d", fnum)
			}
			b = b[rn:]
			switch fnum {
			case 14:
				req.Items = append(req.Items, decodeDMarketProcItemsBox(raw)...)
			case 16:
				req.Title = string(raw)
			case 17:
				req.TagStr1 = string(raw)
			case 18:
				req.TagStr2 = string(raw)
			}
			continue
		}
		sk, ok := pbSkipField(b, wtype)
		if !ok {
			return fmt.Errorf("dmarket 1728 sub skip f%d failed", fnum)
		}
		b = b[sk:]
	}
	return nil
}

func decodeDMarketProcItemsBox(b []byte) []DMarketProcItemEntry {
	var out []DMarketProcItemEntry
	for len(b) > 0 {
		tag, n, ok := pbConsumeVarint(b)
		if !ok {
			break
		}
		b = b[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if fnum == 1 && wtype == 2 {
			raw, rn, ok := pbConsumeBytes(b)
			if !ok {
				break
			}
			b = b[rn:]
			out = append(out, decodeDMarketProcItemEntry(raw))
			continue
		}
		sk, ok := pbSkipField(b, wtype)
		if !ok {
			break
		}
		b = b[sk:]
	}
	return out
}

func decodeDMarketProcItemEntry(b []byte) DMarketProcItemEntry {
	var e DMarketProcItemEntry
	for len(b) > 0 {
		tag, n, ok := pbConsumeVarint(b)
		if !ok {
			break
		}
		b = b[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if wtype == 0 {
			v, vn, ok := pbConsumeVarint(b)
			if !ok {
				break
			}
			b = b[vn:]
			switch fnum {
			case 1:
				e.SlotOrIndex = uint32(v)
			case 2:
				e.ItemID = uint32(v)
			case 3:
				e.CountOrFlag = uint32(v)
			case 4:
				e.Values = append(e.Values, uint32(v))
			}
			continue
		}
		if wtype == 2 && fnum == 4 {
			raw, rn, ok := pbConsumeBytes(b)
			if !ok {
				break
			}
			b = b[rn:]
			if vals, ok := pbParsePackedUint32(raw); ok {
				e.Values = append(e.Values, vals...)
			}
			continue
		}
		sk, ok := pbSkipField(b, wtype)
		if !ok {
			break
		}
		b = b[sk:]
	}
	return e
}

func EncodeDMarketGoodsProcResponse(ok bool, resp DMarketGoodsProcResponse) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, resp.Result)
	b = pbAppendUint32(b, 2, sanitizeDMarketListType(resp.ProcType))
	b = pbAppendUint32(b, 3, resp.GoodsID)
	b = pbAppendUint32IfNonZero(b, 4, resp.Extra)
	b = pbAppendUint32(b, 5, sanitizeDMarketListType(resp.MarketType))
	b = pbAppendUint32IfNonZero(b, 6, resp.PriceOrGold)
	b = pbAppendUint32IfNonZero(b, 7, resp.FeeOrCount)
	return frameDMarketCMD(ok, b)
}

// --- CMD 1729: DMARKET_GIVE_LIKE_POINT ---

func DecodeDMarketGiveLikeRequest(p []byte) (DMarketGiveLikeRequest, error) {
	pb, err := unwrapDMarketProto(p)
	if err != nil {
		return DMarketGiveLikeRequest{}, err
	}
	var req DMarketGiveLikeRequest
	for len(pb) > 0 {
		tag, n, ok := pbConsumeVarint(pb)
		if !ok {
			return req, fmt.Errorf("dmarket 1729 invalid tag")
		}
		pb = pb[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if wtype == 0 {
			v, vn, ok := pbConsumeVarint(pb)
			if !ok {
				return req, fmt.Errorf("dmarket 1729 invalid varint f%d", fnum)
			}
			pb = pb[vn:]
			switch fnum {
			case 2:
				req.GoodsID = uint32(v)
			case 3:
				req.Action = uint32(v)
			case 4:
				req.Extra = uint32(v)
			}
			continue
		}
		sk, ok := pbSkipField(pb, wtype)
		if !ok {
			return req, fmt.Errorf("dmarket 1729 skip f%d failed", fnum)
		}
		pb = pb[sk:]
	}
	return req, nil
}

func EncodeDMarketGiveLikeResponse(ok bool, goodsID, newLikes uint32) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, goodsID)
	b = pbAppendUint32(b, 2, newLikes)
	return frameDMarketCMD(ok, b)
}

// --- CMD 1730: CHECK_REG_GOODS_CNT_BY_USER ---

func EncodeDMarketCheckRegCntResponse(ok bool, regCount, maxCount uint32) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, 0)
	b = pbAppendUint32(b, 2, regCount)
	b = pbAppendUint32(b, 4, maxCount)
	return frameDMarketCMD(ok, b)
}

// --- CMD 1731: DMARKET_FIND_DATA ---

func DecodeDMarketFindDataRequest(p []byte) (DMarketFindDataRequest, error) {
	pb, err := unwrapDMarketProto(p)
	if err != nil {
		return DMarketFindDataRequest{}, err
	}
	var req DMarketFindDataRequest
	for len(pb) > 0 {
		tag, n, ok := pbConsumeVarint(pb)
		if !ok {
			return req, fmt.Errorf("dmarket 1731 invalid tag")
		}
		pb = pb[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if fnum == 2 && wtype == 0 {
			v, vn, ok := pbConsumeVarint(pb)
			if !ok {
				return req, fmt.Errorf("dmarket 1731 invalid f2")
			}
			pb = pb[vn:]
			req.ListType = uint32(v)
			continue
		}
		if fnum == 3 && wtype == 0 {
			v, vn, ok := pbConsumeVarint(pb)
			if !ok {
				return req, fmt.Errorf("dmarket 1731 invalid f3 varint")
			}
			pb = pb[vn:]
			req.GoodsIDs = append(req.GoodsIDs, uint32(v))
			continue
		}
		if fnum == 3 && wtype == 2 {
			raw, rn, ok := pbConsumeBytes(pb)
			if !ok {
				return req, fmt.Errorf("dmarket 1731 invalid f3 packed")
			}
			pb = pb[rn:]
			if vals, ok := pbParsePackedUint32(raw); ok {
				req.GoodsIDs = append(req.GoodsIDs, vals...)
			}
			continue
		}
		sk, ok := pbSkipField(pb, wtype)
		if !ok {
			return req, fmt.Errorf("dmarket 1731 skip f%d failed", fnum)
		}
		pb = pb[sk:]
	}
	return req, nil
}

func EncodeDMarketFindDataResponse(ok bool, listType uint32, pairs []DMarketFindDataPair) []byte {
	var b []byte
	b = pbAppendUint32(b, 1, 0)
	b = pbAppendUint32(b, 2, sanitizeDMarketListType(listType))
	for _, pair := range pairs {
		var sub []byte
		sub = pbAppendUint32(sub, 1, pair.GoodsID)
		sub = pbAppendUint32(sub, 2, pair.LikeCount)
		b = pbAppendBytes(b, 3, sub)
	}
	b = pbAppendUint32(b, 4, 0)
	return frameDMarketCMD(ok, b)
}

// --- NOTIs 1775, 1777, 1778, 1779, 1780 (no leading status byte) ---

func EncodeDMarketDPAvatarNoti(avatars []DMarketDPAvatar) []byte {
	var b []byte
	for _, av := range avatars {
		b = pbAppendBytes(b, 2, encodeDMarketDPAvatar(av))
	}
	return frameDMarketNoti(b)
}

func EncodeDMarketWeeklyRankTopNoti(avatars []DMarketDPAvatar) []byte {
	var b []byte
	for _, av := range avatars {
		b = pbAppendBytes(b, 2, encodeDMarketDPAvatar(av))
	}
	return frameDMarketNoti(b)
}

func EncodeDMarketInterestListNoti(goodsIDs []uint32) []byte {
	var b []byte
	for _, id := range goodsIDs {
		b = pbAppendUint32(b, 2, id)
	}
	return frameDMarketNoti(b)
}

func EncodeDMarketRegItemHashNoti(f2, f3, f4, f5 uint32, hashes1, hashes2 []uint32) []byte {
	var b []byte
	b = pbAppendUint32IfNonZero(b, 2, f2)
	b = pbAppendUint32IfNonZero(b, 3, f3)
	b = pbAppendUint32IfNonZero(b, 4, f4)
	b = pbAppendUint32IfNonZero(b, 5, f5)
	for _, h := range hashes1 {
		b = pbAppendUint32(b, 6, h)
	}
	for _, h := range hashes2 {
		b = pbAppendUint32(b, 7, h)
	}
	return frameDMarketNoti(b)
}

func EncodeDMarketGoodsExpiredNoti(expiredCount uint32) []byte {
	var b []byte
	b = pbAppendUint32(b, 2, expiredCount)
	return frameDMarketNoti(b)
}
