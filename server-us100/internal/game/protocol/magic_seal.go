package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// CmdUnsealMagicSeal is CMD 393 (0x189), sent by DFO_unpacked.exe (0x143b2d310)
	// when right-clicking Magic Sealed equipment to unseal it:
	//   u16 targetSlot
	//   u16 scrollSlot (0xffff for direct right-click unseal without scroll)
	// Live captures also include 4 trailing zero padding bytes (total 8 bytes).
	CmdUnsealMagicSeal uint16 = 393

	MagicSealScrollNone uint16 = 0xffff

	// US224 0xb1-byte equipment row Magic Seal offsets (0x1433f55e0, 0x143b41b60).
	MagicSealOptionCountOffset  = 0x3c
	MagicSealOptionIDsOffset    = 0x3d
	MagicSealOptionRatio1Offset = 0x40
	MagicSealOptionRatio2Offset = 0x43
	MagicSealRerollCountOffset  = 0x46
	MagicSealExtraIndexOffset   = 0x47
	MagicSealExtraNone          = byte(0xff)
)

type UnsealMagicSealRequest struct {
	TargetSlot uint16
	ScrollSlot uint16
}

func DecodeUnsealMagicSealRequest(p []byte) (UnsealMagicSealRequest, error) {
	if len(p) != 4 && len(p) != 8 {
		return UnsealMagicSealRequest{}, fmt.Errorf("invalid unseal magic seal payload length: got %d, want 4 or 8", len(p))
	}
	return UnsealMagicSealRequest{
		TargetSlot: binary.LittleEndian.Uint16(p[0:2]),
		ScrollSlot: binary.LittleEndian.Uint16(p[2:4]),
	}, nil
}
