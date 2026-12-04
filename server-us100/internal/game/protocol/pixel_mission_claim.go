package protocol

import (
	"encoding/binary"
	"fmt"
	"math"
)

type PixelMissionClaimRequest struct {
	Lane     PixelMissionLane
	RecordID uint32
}

// DecodePixelMissionClaim follows 0x14042F44E / 0x14042F4F1 into
// 0x140424330: CMD680 [617, lane, client EVT record ID].
// Record ID is an explicit numeric field in the client record. It is not
// the display row, snapshot index, reward template, or a grant instruction.
func DecodePixelMissionClaim(cmd uint16, p []byte) (PixelMissionClaimRequest, error) {
	if cmd != CmdEventAction || !legacyEventSize(p, 12) || binary.LittleEndian.Uint32(p) != EventIDPixelWarrior {
		return PixelMissionClaimRequest{}, fmt.Errorf("invalid Pixel mission claim envelope")
	}
	lane, id := binary.LittleEndian.Uint32(p[4:]), binary.LittleEndian.Uint32(p[8:])
	if lane < uint32(PixelDailyMission) || lane > uint32(PixelFieldMission) || id > math.MaxInt32 {
		return PixelMissionClaimRequest{}, fmt.Errorf("invalid Pixel mission lane or record ID")
	}
	return PixelMissionClaimRequest{PixelMissionLane(lane), id}, nil
}
