package protocol

import "fmt"

type CardSelection struct{ Side, Index byte }

// Current146ab9103/8f47 write two u8 values. Transport pads to a block.
func DecodeCardSelection(p []byte) (CardSelection, error) {
	if len(p) != 2 && len(p) != 8 && len(p) != 16 {
		return CardSelection{}, fmt.Errorf("invalid card request size")
	}
	for _, b := range p[2:] {
		if b != 0 {
			return CardSelection{}, fmt.Errorf("nonzero card padding")
		}
	}
	if p[0] > 1 || p[1] > 3 {
		return CardSelection{}, fmt.Errorf("invalid card side/index")
	}
	return CardSelection{p[0], p[1]}, nil
}
func CardLayout() []byte {
	return CardLayoutForParty(1)
}

func CardLayoutForParty(memberCount int) []byte {
	if memberCount < 1 {
		memberCount = 1
	}
	if memberCount > 8 {
		memberCount = 8
	}
	p := []byte{1}
	for i := 0; i < 8; i++ {
		n := uint16(65535)
		if i < memberCount {
			n = 1
		}
		p = add16(p, n)
	}
	return p
}

// CMD71's native handler unconditionally reads all eight rows. A short
// generic refusal would overrun the packet; return a full owned snapshot.
func CardSelected(index int) ([]byte, error) {
	return CardSelectedWithExtra(index, false)
}

// CardSelectedWithExtra sets the participant-0 Neo/PC-Bang extra-card reveal
// flag (byte 3 -> 0x144bb2ad0) when neoExtra is true and a card has been picked.
func CardSelectedWithExtra(index int, neoExtra bool) ([]byte, error) {
	return CardSelectedFull(index, -1, neoExtra)
}

// CardSelectedFull encodes the 8-card CMD 71 snapshot with participant 0's free
// card index, optional paid gold card index, and Neo/PC-Bang extra reveal flag.
func CardSelectedFull(freeIndex, paidIndex int, neoExtra bool) ([]byte, error) {
	return CardSelectedWithPaidRewards(freeIndex, paidIndex, neoExtra, nil)
}

// CardSelectedWithPaidRewards encodes the 8-card CMD 71 snapshot and appends
// the paid gold card reward tuples (u32 template, u32 amount) for the selected
// paid card slot so DFO_unpacked.exe (0x143481670..0x1434817e0) populates
// vec[paidOwner][side=3] and renders the bottom-row gold card icon and tooltip.
func CardSelectedWithPaidRewards(freeIndex, paidIndex int, neoExtra bool, paidRewards []CardReward) ([]byte, error) {
	return CardSelectedParty(freeIndex, paidIndex, 1, neoExtra, paidRewards)
}

// CardSelectedParty encodes the 8-card CMD 71 snapshot for 1..4 party members.
// When memberCount > 1 and freeIndex >= 0, AI teammates (slots 1..memberCount-1)
// are assigned sequentially to the remaining unpicked cards in 0..3 so the
// party result screen flips AI cards immediately without waiting for peers.
func CardSelectedParty(freeIndex, paidIndex, memberCount int, neoExtra bool, paidRewards []CardReward) ([]byte, error) {
	if freeIndex < -1 || freeIndex > 3 || paidIndex < -1 || paidIndex > 3 {
		return nil, fmt.Errorf("invalid selected card")
	}
	if len(paidRewards) > 255 {
		return nil, fmt.Errorf("too many paid card rewards")
	}
	if memberCount < 1 {
		memberCount = 1
	}
	if memberCount > 4 {
		memberCount = 4
	}
	var freeOwners [8]byte
	for i := range freeOwners {
		freeOwners[i] = 255
	}
	if freeIndex >= 0 {
		freeOwners[freeIndex] = 0
		nextOwner := byte(1)
		for card := 0; card < 4 && int(nextOwner) < memberCount; card++ {
			if card == freeIndex {
				continue
			}
			freeOwners[card] = nextOwner
			nextOwner++
		}
	}
	p := make([]byte, 0, 33+len(paidRewards)*8)
	p = append(p, 1)
	for i := 0; i < 8; i++ {
		freeOwner := freeOwners[i]
		paidOwner := byte(255)
		if i == paidIndex {
			paidOwner = 0
		}
		extra := byte(0)
		if neoExtra && freeIndex >= 0 && i == 0 {
			extra = 1
		}
		var paidCount byte
		if i == paidIndex && len(paidRewards) > 0 {
			paidCount = byte(len(paidRewards))
		}
		p = append(p, freeOwner, paidOwner, paidCount)
		if paidCount > 0 {
			for _, rw := range paidRewards {
				p = add32(add32(p, rw.Template), rw.Amount)
			}
		}
		p = append(p, extra)
	}
	return p, nil
}

// CardSelectedPartyMulti encodes the 8-card ACK 71 snapshot when multiple real
// human players independently pick cards. Each entry in freeOwners/paidOwners
// is a party slot (0..3) or 255 if unpicked.
func CardSelectedPartyMulti(freeOwners, paidOwners [8]byte, neoExtras [8]bool, paidRewards [8][]CardReward) ([]byte, error) {
	p := make([]byte, 0, 64)
	p = append(p, 1)
	for i := 0; i < 8; i++ {
		if len(paidRewards[i]) > 255 {
			return nil, fmt.Errorf("too many paid card rewards at card %d", i)
		}
		var paidCount byte
		if paidOwners[i] != 255 && len(paidRewards[i]) > 0 {
			paidCount = byte(len(paidRewards[i]))
		}
		p = append(p, freeOwners[i], paidOwners[i], paidCount)
		for j := 0; j < int(paidCount); j++ {
			rw := paidRewards[i][j]
			p = add32(add32(p, rw.Template), rw.Amount)
		}
		extra := byte(0)
		if neoExtras[i] {
			extra = 1
		}
		p = append(p, extra)
	}
	return p, nil
}

type SettlementExit struct{ State, Option byte }

func DecodeSettlementExit(p []byte) (SettlementExit, error) {
	if len(p) != 3 && len(p) != 8 && len(p) != 16 {
		return SettlementExit{}, fmt.Errorf("invalid exit body")
	}
	// Current146ab8b43/54/63 writes state, option, literal1.
	if p[2] != 1 {
		return SettlementExit{}, fmt.Errorf("unsupported exit source")
	}
	for _, b := range p[3:] {
		if b != 0 {
			return SettlementExit{}, fmt.Errorf("nonzero exit padding")
		}
	}
	if (p[0] != 1 && p[0] != 2) || p[1] > 3 {
		return SettlementExit{}, fmt.Errorf("unsupported exit action")
	}
	return SettlementExit{p[0], p[1]}, nil
}
func SettlementExitSuccess(r SettlementExit) []byte { return []byte{1, r.State, r.Option} }
func SettlementExitRefused(option byte) []byte      { return append(Refusal(4), option) }
