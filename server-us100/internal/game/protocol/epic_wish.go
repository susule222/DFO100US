package protocol

import "fmt"

// Epic Wish (史诗祈愿):
//   - CMD 1346 (0x542): u8 list (0 or 1; 2 returns early in client), u8 count (0..5),
//     count * u32 LE item template, zero padding. No request digest.
//   - ACK 1346 (0x142043540): u8 ok (nonzero -> DSTR 0xa6bb success, 0 -> DSTR 0xa6bc fail).
//   - NOTI 1280 (0x500, 0x142043580): u8 groupCount (2 clears full map),
//     then groupCount * [u8 key, u8 itemCount, itemCount * u32 LE template].
const (
	CmdEpicWishSave  uint16 = 1346
	NotiEpicWishList uint16 = 1280
	EpicWishLists           = 2
	EpicWishMaxItems        = 5
)

type EpicWishSave struct {
	List  byte
	Items []uint32
}

func DecodeEpicWishSave(p []byte) (EpicWishSave, error) {
	var r EpicWishSave
	if len(p) < 2 {
		return r, fmt.Errorf("short epic wish save request")
	}
	r.List = p[0]
	if r.List >= EpicWishLists {
		return r, fmt.Errorf("invalid epic wish list %d", r.List)
	}
	count := int(p[1])
	if count > EpicWishMaxItems {
		return r, fmt.Errorf("too many epic wish items %d", count)
	}
	end := 2 + 4*count
	if len(p) < end {
		return r, fmt.Errorf("truncated epic wish save request")
	}
	for _, b := range p[end:] {
		if b != 0 {
			return r, fmt.Errorf("nonzero epic wish save padding")
		}
	}
	if count > 0 {
		r.Items = make([]uint32, 0, count)
		seen := make(map[uint32]bool, count)
		for i := 0; i < count; i++ {
			off := 2 + 4*i
			id := uint32(p[off]) | uint32(p[off+1])<<8 | uint32(p[off+2])<<16 | uint32(p[off+3])<<24
			if id == 0 {
				return EpicWishSave{}, fmt.Errorf("zero epic wish item")
			}
			if seen[id] {
				return EpicWishSave{}, fmt.Errorf("duplicate epic wish item %d", id)
			}
			seen[id] = true
			r.Items = append(r.Items, id)
		}
	}
	return r, nil
}

func EpicWishSaveSuccess() []byte { return []byte{1} }
func EpicWishSaveRefusal() []byte { return Refusal(1) }

func EpicWishList(lists [EpicWishLists][]uint32) ([]byte, error) {
	p := []byte{EpicWishLists}
	for k := 0; k < EpicWishLists; k++ {
		if len(lists[k]) > EpicWishMaxItems {
			return nil, fmt.Errorf("epic wish list %d exceeds %d items", k, EpicWishMaxItems)
		}
		p = append(p, byte(k), byte(len(lists[k])))
		for _, id := range lists[k] {
			p = add32(p, id)
		}
	}
	return p, nil
}
