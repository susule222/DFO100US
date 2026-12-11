package protocol

import (
	"encoding/binary"
	"fmt"
)

// SoloPartyInfo is v2.24 NOTI9 for a member on the local gateway's own
// channel with zero context bytes.
func SoloPartyInfo(actor uint16) ([]byte, error) {
	return SoloPartyInfoContext(actor, [2]byte{})
}

// SoloPartyInfoContext is v2.24 NOTI9 for a member on the local gateway's
// [serverID, channelID] channel. Bytes 6 and 7 are read into [rsp+0x65]
// (serverID) and [rsp+0x64] (channelID) at 143500ec3/143500ed0 and compared
// against g_curServerID/g_curChannelID at 143501509/143501561. The ordinary
// block's count, slot and actor are read at 14350143b, 14350149b and
// 1435014b0. The local-member branch ends at byte 72.
func SoloPartyInfoContext(actor uint16, context [2]byte) ([]byte, error) {
	if actor == 0 || actor == 65535 {
		return nil, fmt.Errorf("invalid solo party actor")
	}
	p := make([]byte, 72)
	binary.LittleEndian.PutUint16(p, 1)
	binary.LittleEndian.PutUint16(p[4:], 1)
	p[6], p[7] = context[0], context[1]
	p[15] = 1 // one-player capacity
	p[47] = 1 // one member, slot 0 at offset 48
	binary.LittleEndian.PutUint16(p[49:], actor)
	return p, nil
}

// PartyInfoContext encodes NOTI 9 (0x143500d60) for 1..4 party members on the
// local channel. For a single member and capacity 1, this produces the exact
// 72-byte SoloPartyInfoContext layout.
func PartyInfoContext(partyID uint16, members []uint16, capacity byte, context [2]byte) ([]byte, error) {
	if partyID == 0 {
		return nil, fmt.Errorf("invalid party id")
	}
	if len(members) == 0 || len(members) > 4 {
		return nil, fmt.Errorf("invalid party member count %d", len(members))
	}
	if capacity < byte(len(members)) {
		return nil, fmt.Errorf("party capacity %d smaller than member count %d", capacity, len(members))
	}
	seen := make(map[uint16]bool, len(members))
	for _, m := range members {
		if m == 0 || m == 65535 || seen[m] {
			return nil, fmt.Errorf("invalid party member %d", m)
		}
		seen[m] = true
	}
	p := make([]byte, 47+1+9*len(members)+15)
	binary.LittleEndian.PutUint16(p[0:2], partyID)
	binary.LittleEndian.PutUint16(p[4:6], partyID)
	p[6], p[7] = context[0], context[1]
	p[15] = capacity
	p[47] = byte(len(members))
	for i, actor := range members {
		row := 48 + i*9
		p[row] = byte(i)
		binary.LittleEndian.PutUint16(p[row+1:row+3], actor)
	}
	return p, nil
}

// PartyJoinNotice encodes NOTI 8 (0x143526780): u16 actorID + u8(0) + u32(0).
func PartyJoinNotice(actor uint16) ([]byte, error) {
	if actor == 0 || actor == 65535 {
		return nil, fmt.Errorf("invalid join actor")
	}
	p := make([]byte, 7)
	binary.LittleEndian.PutUint16(p[0:2], actor)
	return p, nil
}

// PartyMemberEvent encodes NOTI 10 (0x143513320): u8 slot + u8 reason (0=left, 1=kicked).
func PartyMemberEvent(slot, reason byte) []byte {
	return []byte{slot, reason}
}

// PeerRequest decodes CMD 10 (0x1403e4eae): u16 targetActor + u8 reqType [+ u32 param].
type PeerRequest struct {
	TargetActor uint16
	Type        byte
	Param       uint32
}

func DecodePeerRequest(p []byte) (PeerRequest, error) {
	if len(p) < 3 {
		return PeerRequest{}, fmt.Errorf("peer request too short: %d", len(p))
	}
	req := PeerRequest{
		TargetActor: binary.LittleEndian.Uint16(p[0:2]),
		Type:        p[2],
	}
	if len(p) >= 7 {
		req.Param = binary.LittleEndian.Uint32(p[3:7])
	}
	return req, nil
}

// PeerResponse decodes CMD 11 (0x1403e5102): u16 targetActor + u8 reqType [+ u32 answer].
type PeerResponse struct {
	TargetActor uint16
	Type        byte
	Answer      uint32
}

func DecodePeerResponse(p []byte) (PeerResponse, error) {
	if len(p) < 3 {
		return PeerResponse{}, fmt.Errorf("peer response too short: %d", len(p))
	}
	resp := PeerResponse{
		TargetActor: binary.LittleEndian.Uint16(p[0:2]),
		Type:        p[2],
	}
	if len(p) >= 7 {
		resp.Answer = binary.LittleEndian.Uint32(p[3:7])
	}
	return resp, nil
}

// DecodePartyLeaveOrKick decodes CMD 13 (0x1406fe94d): 0 = self leave, otherwise target actor ID.
func DecodePartyLeaveOrKick(p []byte) (uint32, error) {
	switch {
	case len(p) == 0:
		return 0, nil
	case len(p) >= 4:
		return binary.LittleEndian.Uint32(p[0:4]), nil
	case len(p) >= 2:
		return uint32(binary.LittleEndian.Uint16(p[0:2])), nil
	default:
		return uint32(p[0]), nil
	}
}
