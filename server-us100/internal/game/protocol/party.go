package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	NotiPeerRequest  uint16 = 7
	NotiPartyP2PInfo uint16 = 11

	CmdPartyKick         uint16 = 14
	CmdPartyLeaderChange uint16 = 121
	CmdPartyP2PRefresh   uint16 = 166

	PeerReqPartyInvite0 byte = 0x00
	PeerReqTrade        byte = 0x01
	PeerReqPartyInvite2 byte = 0x02
	PeerReqPartyDecline byte = 0x0a
	PeerReqInspect      byte = 0x0f
	PeerReqPartyJoin    byte = 0x11
	PeerReqSquadInvite  byte = 0x12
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

// PartyDisbandInfoContext encodes the 11-byte US100 NOTI 9 disband/leave frame
// (DFO.exe 0x143500d60..0x143504ee7, updateType bytes[9] == 3):
//   - [0:2]: partyCount = 1
//   - [2:4]: 0
//   - [4:6]: partyID
//   - [6], [7]: serverID, channelID
//   - [8]: 0
//   - [9]: updateType = 3 (clear slots 0..7 -> ResetAllChannels, ResetToSolo, HidePartyHUD, ErasePartyEntry)
//   - [10]: 0
func PartyDisbandInfoContext(partyID uint16, context [2]byte) ([]byte, error) {
	if partyID == 0 {
		return nil, fmt.Errorf("invalid party id")
	}
	var p [11]byte
	binary.LittleEndian.PutUint16(p[0:2], 1)
	binary.LittleEndian.PutUint16(p[4:6], partyID)
	p[6], p[7] = context[0], context[1]
	p[9] = 3
	return p[:], nil
}

// PartyInfoContext encodes NOTI 9 (DFO_unpacked.exe 0x143500d60..0x14350388d)
// for 1..4 party members on the local [serverID, channelID] channel:
//   - [0:2]: partyCount = 1 (0x143500dc2)
//   - [4:6]: partyID (0x143500eb6)
//   - [6], [7]: serverID, channelID (0x143500ec3 / 0x143500ed0)
//   - [13:17]: u32 partyTitleLen = 0 (0x1435010f1)
//   - [19]: u8 maxMembers = capacity -> [partyInfo+0x54] / [CParty+0x5C] (0x14350111d..0x1435011fb)
//   - [51]: u8 memberCount = len(members) (0x14350143b)
//   - [52 + i*9]: u8 slot + u16 actorID + 6 zero tail bytes (0x14350149b..0x143501b89)
//   - trailing 15 zero bytes so [rsp+0x60] at 0x1435022e6 == 0 and jumps to 0x14350388d.
//
// Total length is 67 + 9*len(members) bytes.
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
	if capacity == 0 {
		capacity = 4
	}
	seen := make(map[uint16]bool, len(members))
	for _, m := range members {
		if m == 0 || m == 65535 || seen[m] {
			return nil, fmt.Errorf("invalid party member %d", m)
		}
		seen[m] = true
	}
	p := make([]byte, 52+9*len(members)+15)
	binary.LittleEndian.PutUint16(p[0:2], 1)
	binary.LittleEndian.PutUint16(p[4:6], partyID)
	p[6], p[7] = context[0], context[1]
	p[19] = capacity
	p[51] = byte(len(members))
	for i, actor := range members {
		row := 52 + i*9
		p[row] = byte(i)
		binary.LittleEndian.PutUint16(p[row+1:row+3], actor)
	}
	return p, nil
}

// PeerRequestInspectReady encodes NOTI 7 (0x143525eb0) acknowledging a peer
// inspect request (`reqType == 0x0f`) so InspectUI::OnReady (0x144b4d0b0)
// opens the target's info/equipment window once NOTI 2 Mode 1 is loaded.
func PeerRequestInspectReady(targetActor, requesterActor uint16) ([]byte, error) {
	if targetActor == 0 || targetActor == 0xffff {
		return nil, fmt.Errorf("invalid inspect target actor %d", targetActor)
	}
	if requesterActor == 0 || requesterActor == 0xffff {
		return nil, fmt.Errorf("invalid inspect requester actor %d", requesterActor)
	}
	p := make([]byte, 11)
	binary.LittleEndian.PutUint16(p[0:2], targetActor)
	p[2] = PeerReqInspect
	binary.LittleEndian.PutUint32(p[3:7], 0)
	binary.LittleEndian.PutUint16(p[7:9], 0xffff)
	binary.LittleEndian.PutUint16(p[9:11], requesterActor)
	return p, nil
}

// PeerRequestPartyInvite encodes the 19-byte US100 NOTI 7 party invite frame
// (DFO_unpacked.exe 0x143525eb0..0x1435261df, reqType == 0x00):
//   - [0:2]: u16 LE senderActor
//   - [2]:   u8 reqType (0x00 = PeerReqPartyInvite0)
//   - [3:7]: u32 LE partyID
//   - [7:9]: u16 LE minLv
//   - [9:11]: u16 LE maxLv
//   - [11:15]: u32 LE dungeonID
//   - [15:19]: u32 LE extraFlag (0 = never auto-rejected)
func PeerRequestPartyInvite(senderActor uint16, partyID uint32, minLv, maxLv uint16, dungeonID uint32) ([]byte, error) {
	if senderActor == 0 || senderActor == 0xffff {
		return nil, fmt.Errorf("invalid invite sender actor %d", senderActor)
	}
	if maxLv == 0 {
		maxLv = 100
	}
	p := make([]byte, 19)
	binary.LittleEndian.PutUint16(p[0:2], senderActor)
	p[2] = PeerReqPartyInvite0
	binary.LittleEndian.PutUint32(p[3:7], partyID)
	binary.LittleEndian.PutUint16(p[7:9], minLv)
	binary.LittleEndian.PutUint16(p[9:11], maxLv)
	binary.LittleEndian.PutUint32(p[11:15], dungeonID)
	binary.LittleEndian.PutUint32(p[15:19], 0)
	return p, nil
}

// PartyCreateRequest holds parsed CMD 12 fields (DFO_unpacked.exe 0x140f33c3b..0x140f33d73).
type PartyCreateRequest struct {
	PartyType byte
	SubType   byte
	Title     string
	Capacity  byte
	LootRule  byte
	MinLevel  uint16
	DungeonID uint16
}

// DecodePartyCreate gracefully parses CMD 12 payloads (empty or short payloads
// return sensible defaults so existing callers and minimal frames never fail).
func DecodePartyCreate(p []byte) PartyCreateRequest {
	req := PartyCreateRequest{
		Capacity: 4,
	}
	if len(p) < 2 {
		return req
	}
	req.PartyType = p[0]
	req.SubType = p[1]
	off := 2
	if len(p) >= off+4 {
		titleLen := int(binary.LittleEndian.Uint32(p[off : off+4]))
		off += 4
		if titleLen >= 0 && titleLen <= 128 && len(p) >= off+titleLen {
			req.Title = string(p[off : off+titleLen])
			off += titleLen
		} else {
			return req
		}
	}
	if len(p) > off {
		capVal := p[off]
		if capVal >= 1 && capVal <= 4 {
			req.Capacity = capVal
		}
		off++
	}
	if len(p) >= off+4 {
		// u32 pad/option at 0x140f33cac
		off += 4
	}
	if len(p) > off {
		req.LootRule = p[off]
		off++
	}
	if len(p) >= off+2 {
		req.MinLevel = binary.LittleEndian.Uint16(p[off : off+2])
		off += 2
	}
	if len(p) > off {
		// u8 extra at 0x140f33d00
		off++
	}
	if len(p) > off {
		req.DungeonID = uint16(p[off])
	}
	return req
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

// DecodePartySlotArg decodes single-byte party slot arguments used by
// CMD 14 (party kick) and CMD 121 (promote party leader).
func DecodePartySlotArg(p []byte) (byte, error) {
	if len(p) < 1 {
		return 0, fmt.Errorf("party slot argument too short: %d", len(p))
	}
	return p[0], nil
}

// PartyP2PPeer encodes one 22-byte peer record inside NOTI 11 (0x143529510).
type PartyP2PPeer struct {
	ActorID    uint16
	ExternalIP [4]byte
	InternalIP [4]byte
	UDPPort    uint16
	CipherKey  uint32
	NATFlag    byte
	Bandwidth  uint32
	QualityPct byte
}

// PartyP2PInfo encodes NOTI 11 (0x143529510):
// u8 count, then 22 bytes per peer:
//
//	u16 LE actorID, [4]u8 extIP, [4]u8 intIP, u16 BE udpPort (client 0x1435295f0 applies ntohs, ws2_32 IAT 0x1464a1238),
//	u32 LE cipherKey, u8 natFlag, u32 LE bandwidth, u8 qualityPct (100 = full HUD bar).
func PartyP2PInfo(peers []PartyP2PPeer) ([]byte, error) {
	if len(peers) > 255 {
		return nil, fmt.Errorf("too many p2p peers: %d", len(peers))
	}
	p := make([]byte, 1+22*len(peers))
	p[0] = byte(len(peers))
	for i, peer := range peers {
		if peer.ActorID == 0 || peer.ActorID == 0xffff {
			return nil, fmt.Errorf("invalid p2p peer actor %d", peer.ActorID)
		}
		bw := peer.Bandwidth
		if bw == 0 {
			bw = 512
		}
		off := 1 + i*22
		binary.LittleEndian.PutUint16(p[off:off+2], peer.ActorID)
		copy(p[off+2:off+6], peer.ExternalIP[:])
		copy(p[off+6:off+10], peer.InternalIP[:])
		binary.BigEndian.PutUint16(p[off+10:off+12], peer.UDPPort)
		binary.LittleEndian.PutUint32(p[off+12:off+16], peer.CipherKey)
		p[off+16] = peer.NATFlag
		binary.LittleEndian.PutUint32(p[off+17:off+21], bw)
		p[off+21] = peer.QualityPct
	}
	return p, nil
}
