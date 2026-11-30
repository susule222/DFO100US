package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	CmdExpertExtraction = 408
	ExpertJobAnimator   = 4
)

type SoulExtractionRequest struct {
	ToolSlot uint16
	ItemSlot uint16
}

// The native sender (0x143b2840e) sends one equipment per frame:
// u8 expert job, u16 extractor slot, u8 target space, u16 target slot.
// This handler implements Animator with targets in the ordinary bag only.
func DecodeSoulExtraction(p []byte) (SoulExtractionRequest, error) {
	var req SoulExtractionRequest
	if len(p) != 6 && len(p) != 16 {
		return req, fmt.Errorf("invalid expert extraction request length %d", len(p))
	}
	for _, b := range p[6:] {
		if b != 0 {
			return req, fmt.Errorf("nonzero expert extraction padding")
		}
	}
	if p[0] != ExpertJobAnimator || p[3] != 0 {
		return req, fmt.Errorf("unsupported expert extraction job/space %d/%d", p[0], p[3])
	}
	req.ToolSlot = binary.LittleEndian.Uint16(p[1:3])
	req.ItemSlot = binary.LittleEndian.Uint16(p[4:6])
	if req.ToolSlot == 0 || req.ItemSlot == 0 || req.ToolSlot == req.ItemSlot {
		return SoulExtractionRequest{}, fmt.Errorf("invalid expert extraction slots")
	}
	return req, nil
}

type SoulExtractionReward struct {
	Slot     uint16
	Template uint32
	Total    uint32
}

// The ACK 408 reader (0x1434a9950) reads the target bag space and removed
// equipment slot, then (slot, template, absolute stack total) for each reward.
func SoulExtractionSuccess(req SoulExtractionRequest, reward SoulExtractionReward) []byte {
	p := add16([]byte{1, 0}, req.ItemSlot)
	p = add16(append(p, 1), reward.Slot)
	return add32(add32(p, reward.Template), reward.Total)
}
