package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	CmdDisguise    uint16 = 211 // 0xd3 (0x143fffe40): u8 disguiseType, u32 disguiseIndex, u32 itemIndex
	CmdDisguiseEnd uint16 = 212 // 0xd4 (0x142720831 / 0x143c1381c): empty body
)

// DisguiseRequest is the client payload for CMD 211 (0xd3).
// Live wire packets are block-padded to 16 bytes; only the first 9 bytes carry fields.
type DisguiseRequest struct {
	Type         byte   // 0=none/clear, 1=monster, 2=npc, 3=creature
	Index        uint32 // disguise target index (e.g. 2226 for creature 10338323)
	ItemTemplate uint32 // triggering stackable template ID (may be 0 / 0xffffffff)
}

func DecodeDisguise(p []byte) (DisguiseRequest, error) {
	if len(p) < 9 {
		return DisguiseRequest{}, fmt.Errorf("disguise payload too short: got %d, want >= 9", len(p))
	}
	req := DisguiseRequest{
		Type:         p[0],
		Index:        binary.LittleEndian.Uint32(p[1:5]),
		ItemTemplate: binary.LittleEndian.Uint32(p[5:9]),
	}
	if req.Type > 3 {
		return DisguiseRequest{}, fmt.Errorf("invalid disguise type %d", req.Type)
	}
	if req.Type != 0 && req.Index == 0 {
		return DisguiseRequest{}, fmt.Errorf("disguise type %d requires non-zero index", req.Type)
	}
	return req, nil
}
