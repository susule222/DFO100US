package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// NotiNPCFavorList pushes per-NPC favor points, daily gift counts, and outfit colors on entry.
	NotiNPCFavorList uint16 = 733
	// CmdNPCFavorAction handles NPC favor gifting (cube/bag) and outfit coloring requests.
	CmdNPCFavorAction uint16 = 806
	// CmdNPCFavorBookmark adds or removes a favorite/starred NPC.
	CmdNPCFavorBookmark uint16 = 1704
	// NotiNPCFavorBookmarks pushes the complete list of bookmarked NPC IDs.
	NotiNPCFavorBookmarks uint16 = 1725
)

const (
	NPCFavorActionCube  byte = 0
	NPCFavorActionColor byte = 1
	NPCFavorActionBag   byte = 2
)

const (
	// NPCFavorInvSpaceCube identifies the client account-cube tab sent by CMD 806 Mode 0.
	NPCFavorInvSpaceCube byte = 0x23
	// NPCFavorInvSpaceBag identifies the ordinary inventory tab sent by CMD 806 Mode 2.
	NPCFavorInvSpaceBag byte = 0
)

// NPCFavorColorPart stores a single dyed costume part and palette color index.
type NPCFavorColorPart struct {
	Part  byte
	Color byte
}

// NPCFavorEntry describes one NPC's persisted favor state encoded in NOTI 733.
type NPCFavorEntry struct {
	NPCID          uint32
	FavorPoints    uint32
	DailyGiftCount byte
	Colors         []NPCFavorColorPart
}

// NPCFavorActionRequest decodes CMD 806 payloads for gifting and dyeing.
type NPCFavorActionRequest struct {
	Mode     byte
	NPCID    uint32
	InvSpace byte
	Slot     uint16
	Colors   []NPCFavorColorPart
}

// NPCFavorBookmarkRequest decodes CMD 1704 payloads for starring/unstarring an NPC.
type NPCFavorBookmarkRequest struct {
	Add   bool
	NPCID uint32
}

// DecodeNPCFavorBookmark decodes a CMD 1704 request (5 unpadded bytes, or 8/16 Blowfish-padded bytes).
func DecodeNPCFavorBookmark(payload []byte) (NPCFavorBookmarkRequest, error) {
	if len(payload) != 5 && len(payload) != 8 && len(payload) != 16 {
		return NPCFavorBookmarkRequest{}, fmt.Errorf("invalid npc favor bookmark payload length %d", len(payload))
	}
	if payload[0] > 1 {
		return NPCFavorBookmarkRequest{}, fmt.Errorf("invalid npc favor bookmark flag %d", payload[0])
	}
	for _, b := range payload[5:] {
		if b != 0 {
			return NPCFavorBookmarkRequest{}, fmt.Errorf("non-zero padding in npc favor bookmark payload")
		}
	}
	return NPCFavorBookmarkRequest{
		Add:   payload[0] == 1,
		NPCID: binary.LittleEndian.Uint32(payload[1:5]),
	}, nil
}

// DecodeNPCFavorAction decodes a CMD 806 request for gifting (Modes 0/2) or dyeing (Mode 1).
func DecodeNPCFavorAction(payload []byte) (NPCFavorActionRequest, error) {
	if len(payload) < 7 {
		return NPCFavorActionRequest{}, fmt.Errorf("npc favor action payload too short: %d", len(payload))
	}
	mode := payload[0]
	npcID := binary.LittleEndian.Uint32(payload[1:5])

	switch mode {
	case NPCFavorActionCube, NPCFavorActionBag:
		if len(payload) != 8 && len(payload) != 16 {
			return NPCFavorActionRequest{}, fmt.Errorf("invalid npc favor gift payload length %d", len(payload))
		}
		for _, b := range payload[8:] {
			if b != 0 {
				return NPCFavorActionRequest{}, fmt.Errorf("non-zero padding in npc favor gift payload")
			}
		}
		return NPCFavorActionRequest{
			Mode:     mode,
			NPCID:    npcID,
			InvSpace: payload[5],
			Slot:     binary.LittleEndian.Uint16(payload[6:8]),
		}, nil
	case NPCFavorActionColor:
		count := int(payload[5])
		if count < 1 || count > 4 {
			return NPCFavorActionRequest{}, fmt.Errorf("invalid npc favor color count %d", count)
		}
		expected := 6 + count*2
		if len(payload) != expected && len(payload) != 8 && len(payload) != 16 {
			return NPCFavorActionRequest{}, fmt.Errorf("invalid npc favor color payload length %d for count %d", len(payload), count)
		}
		if len(payload) < expected {
			return NPCFavorActionRequest{}, fmt.Errorf("truncated npc favor color payload: %d < %d", len(payload), expected)
		}
		for _, b := range payload[expected:] {
			if b != 0 {
				return NPCFavorActionRequest{}, fmt.Errorf("non-zero padding in npc favor color payload")
			}
		}
		colors := make([]NPCFavorColorPart, count)
		for i := 0; i < count; i++ {
			off := 6 + i*2
			part := payload[off]
			if part >= 4 {
				return NPCFavorActionRequest{}, fmt.Errorf("invalid npc favor color part %d", part)
			}
			colors[i] = NPCFavorColorPart{
				Part:  part,
				Color: payload[off+1],
			}
		}
		return NPCFavorActionRequest{
			Mode:   mode,
			NPCID:  npcID,
			Colors: colors,
		}, nil
	default:
		return NPCFavorActionRequest{}, fmt.Errorf("unsupported npc favor action mode %d", mode)
	}
}

// NPCFavorListNoti encodes NOTI 733 for character entry synchronization.
func NPCFavorListNoti(entries []NPCFavorEntry) ([]byte, error) {
	if len(entries) > 0xff {
		return nil, fmt.Errorf("too many npc favor entries: %d", len(entries))
	}
	size := 1
	for _, entry := range entries {
		if len(entry.Colors) > 4 {
			return nil, fmt.Errorf("too many npc favor colors for npc %d: %d", entry.NPCID, len(entry.Colors))
		}
		size += 10 + len(entry.Colors)*2
	}
	out := make([]byte, 0, size)
	out = append(out, byte(len(entries)))
	for _, entry := range entries {
		out = binary.LittleEndian.AppendUint32(out, entry.NPCID)
		out = binary.LittleEndian.AppendUint32(out, entry.FavorPoints)
		out = append(out, entry.DailyGiftCount)
		out = append(out, byte(len(entry.Colors)))
		for _, c := range entry.Colors {
			if c.Part >= 4 {
				return nil, fmt.Errorf("invalid npc favor color part %d for npc %d", c.Part, entry.NPCID)
			}
			out = append(out, c.Part, c.Color)
		}
	}
	return out, nil
}

// NPCFavorBookmarksNoti encodes NOTI 1725 with the active list of bookmarked NPC IDs.
func NPCFavorBookmarksNoti(npcIDs []uint32) []byte {
	out := make([]byte, 0, 4+len(npcIDs)*4)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(npcIDs)))
	for _, id := range npcIDs {
		out = binary.LittleEndian.AppendUint32(out, id)
	}
	return out
}

// NPCFavorGiftAck encodes ACK 806 for a successful gift (Mode 0 or 2).
func NPCFavorGiftAck(mode byte, npcID uint32, gainedPoints uint16, totalPoints uint32, dailyGiftCount byte) []byte {
	out := make([]byte, 13)
	out[0] = 1
	out[1] = mode
	binary.LittleEndian.PutUint32(out[2:6], npcID)
	binary.LittleEndian.PutUint16(out[6:8], gainedPoints)
	binary.LittleEndian.PutUint32(out[8:12], totalPoints)
	out[12] = dailyGiftCount
	return out
}

// NPCFavorColorAck encodes ACK 806 for a successful outfit dye (Mode 1).
func NPCFavorColorAck(npcID uint32, colors []NPCFavorColorPart) ([]byte, error) {
	if len(colors) < 1 || len(colors) > 4 {
		return nil, fmt.Errorf("invalid npc favor color count %d", len(colors))
	}
	out := make([]byte, 0, 7+len(colors)*2)
	out = append(out, 1, NPCFavorActionColor)
	out = binary.LittleEndian.AppendUint32(out, npcID)
	out = append(out, byte(len(colors)))
	for _, c := range colors {
		if c.Part >= 4 {
			return nil, fmt.Errorf("invalid npc favor color part %d", c.Part)
		}
		out = append(out, c.Part, c.Color)
	}
	return out, nil
}

// NPCFavorActionRefused encodes ACK 806 failure payload.
func NPCFavorActionRefused(errCode uint16) []byte {
	out := make([]byte, 3)
	out[0] = 0
	binary.LittleEndian.PutUint16(out[1:3], errCode)
	return out
}

// NPCFavorBookmarkAck encodes ACK 1704 success payload.
func NPCFavorBookmarkAck() []byte {
	return []byte{1}
}

// NPCFavorBookmarkRefused encodes ACK 1704 failure payload.
func NPCFavorBookmarkRefused(errCode uint16) []byte {
	out := make([]byte, 3)
	out[0] = 0
	binary.LittleEndian.PutUint16(out[1:3], errCode)
	return out
}
