package protocol

import (
	"encoding/binary"
	"fmt"
	"math"
)

type PixelNormalShopWire struct {
	LocalItem uint32
	Quantity  uint16
	Shop      uint32
	SourceNPC uint32
}

// The normal shop's panel (mode 0) sends 681 action 7 via
// 0x1404528C0 -> 0x140424420. The first and third words are the authored
// item and shop IDs copied from their records (+8), not list offsets.
// The last word is the source NPC's authored ID: the dialogue opener
// attaches the initiating object at panel+0x20, and the shop copies its
// +0x68 into the outgoing selection. IDs are claims, not authorization.
func DecodePixelNormalShopWire(cmd uint16, body []byte) (PixelNormalShopWire, error) {
	a, err := DecodePixelUIAction(body)
	if err != nil || cmd != CmdEventQuery || a.Action != 7 || a.Args[1] == 0 || a.Args[1] > math.MaxUint16 ||
		a.Args[3] > math.MaxInt32 {
		return PixelNormalShopWire{}, fmt.Errorf("invalid Pixel normal shop packet")
	}
	return PixelNormalShopWire{a.Args[0], uint16(a.Args[1]), a.Args[2], a.Args[3]}, nil
}

// PixelNormalShopACK invokes the action-7 success callback at 0x140423F80.
// It refreshes panel 4 and consumes no additional words. Send only after
// the committed NOTI2157 state so the refresh sees the new wallet.
func PixelNormalShopACK() []byte {
	return EventActionSuccess(EventIDPixelWarrior, [10]uint32{7})
}

// SetCandidateMaterialWallet exposes a committed grade-zero stock purchase
// in NOTI2157. It uses only the known gold and inventory rows. Keep unknown
// bytes, and don't write daily counters for source items with no daily cap.
func (s *PixelSnapshot) SetCandidateMaterialWallet(gold uint32, bought [4]uint16) error {
	const seed, price = 500, 125
	var spent uint32
	for _, n := range bought {
		spent += uint32(n) * price
	}
	if !s.OpenRefreshEnabled() || spent > seed || gold != seed-spent || s.Gold() > seed || gold > s.Gold() {
		return fmt.Errorf("candidate Pixel material wallet conflicts with the active base")
	}
	next := *s
	rows := s.Stacks()
	count := len(rows)
	var matched [4]bool
	for i, row := range rows {
		if row.Item < 2 || row.Item > 5 {
			continue
		}
		j := row.Item - 2
		if matched[j] || row.Amount == 0 || row.Amount > bought[j] {
			return fmt.Errorf("ambiguous or newer Pixel material stack")
		}
		matched[j] = true
		binary.LittleEndian.PutUint16(next.raw[pixelStacksOffset+4*i+2:], bought[j])
	}
	for i, amount := range bought {
		if amount == 0 || matched[i] {
			continue
		}
		if count >= pixelStackCapacity {
			return fmt.Errorf("Pixel material purchase exceeds native stack capacity")
		}
		p := next.raw[pixelStacksOffset+4*count:]
		if binary.LittleEndian.Uint32(p) != 0 {
			return fmt.Errorf("Pixel material purchase would overwrite a nonempty dormant stack")
		}
		binary.LittleEndian.PutUint16(p, uint16(i+2))
		binary.LittleEndian.PutUint16(p[2:], amount)
		count++
	}
	binary.LittleEndian.PutUint32(next.raw[pixelGoldOffset:], gold)
	binary.LittleEndian.PutUint16(next.raw[pixelStackCountOffset:], uint16(count))
	*s = next
	return nil
}
