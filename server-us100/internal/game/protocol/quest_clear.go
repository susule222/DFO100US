package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// Client -> Server (CMD, kind = 1) verified in DFO.exe:
	// - 1422 (0x58e): pre-clear check (u32; sender 0x1431B4870 writes 0 for the
	//   clear/skip modes and the ticket item id for mode 0). ACK handler
	//   0x1434a0d90 reads u8 status; dl != 0 invokes 0x14318f940, which then
	//   sends 1449 (mode 1) or 1726 (mode 3).
	// - 1423 (0x58f): batched pre-clear check (sender 0x143186C7A): u8 count,
	//   then count x (u32, u32). Same ACK handler as 1422.
	// - 1449 (0x5a9): ENUM_CDMPACKET_QUEST_CLEAR_BY_BUTTON (0 bytes).
	// - 1706 (0x6aa): ENUM_CMDPACKET_QUEST_QUICK_CLEAR: u32 questID
	//   (0x1431B4C91 writes [questRecord+4]; questRecord+4 is the quest id key).
	// - 1726 (0x6be): ENUM_CMDPACKET_QUEST_SKIP_BY_BUTTON: u32 questID
	//   ([rec+4]), u32 [rec+0x13c], u32 [rec+0x140] (0x14318F9F3..0x14318FA16).
	// - 1745 (0x6d1): ENUM_CMDPACKET_EPISODE_QUEST_CLEAR_BUTTON (u32 episodeID, u32 questID).
	// No ACK handler is registered for 1449/1706/1726; ACK 1745 is a no-op (0x1400fd0e0).
	CmdQuestClearCheck         uint16 = 1422
	CmdQuestClearCheckAlt      uint16 = 1423
	CmdQuestClearByButton      uint16 = 1449
	CmdQuestQuickClear         uint16 = 1706
	CmdQuestSkipByButton       uint16 = 1726
	CmdEpisodeQuestClearButton uint16 = 1745
)

// QuestSkipByButtonRequest is the decoded 12-byte body of CMD 1726.
// QuestID is [questRecord+4]; Arg1/Arg2 are [questRecord+0x13c]/[+0x140].
type QuestSkipByButtonRequest struct {
	QuestID uint32
	Arg1    uint32
	Arg2    uint32
}

// QuestClearCheckEntry is one (u32, u32) pair in a CMD 1423 batch.
type QuestClearCheckEntry struct {
	A, B uint32
}

// EpisodeQuestClearRequest is the decoded 8-byte body of CMD 1745.
type EpisodeQuestClearRequest struct {
	EpisodeID uint32
	QuestID   uint32
}

// DecodeQuestClearCheck decodes CMD 1422 / 1423 (0 or >=4 bytes).
func DecodeQuestClearCheck(body []byte) (uint32, error) {
	if len(body) == 0 {
		return 0, nil
	}
	if len(body) < 4 {
		return 0, fmt.Errorf("invalid quest clear check length: %d", len(body))
	}
	return binary.LittleEndian.Uint32(body[0:4]), nil
}

// DecodeQuestClearCheckBatch decodes CMD 1423: u8 count, count x (u32, u32).
// Trailing cipher padding is ignored.
func DecodeQuestClearCheckBatch(body []byte) ([]QuestClearCheckEntry, error) {
	if len(body) == 0 {
		return nil, nil
	}
	n := int(body[0])
	if len(body) < 1+n*8 {
		return nil, fmt.Errorf("invalid quest clear check batch length: %d for %d entries", len(body), n)
	}
	out := make([]QuestClearCheckEntry, n)
	for i := 0; i < n; i++ {
		off := 1 + i*8
		out[i] = QuestClearCheckEntry{
			A: binary.LittleEndian.Uint32(body[off:]),
			B: binary.LittleEndian.Uint32(body[off+4:]),
		}
	}
	return out, nil
}

// DecodeQuestQuickClear decodes CMD 1706 (>=4 bytes: questID).
func DecodeQuestQuickClear(body []byte) (uint32, error) {
	if len(body) < 4 {
		return 0, fmt.Errorf("invalid quest quick clear length: %d", len(body))
	}
	return binary.LittleEndian.Uint32(body[0:4]), nil
}

// DecodeQuestSkipByButton decodes CMD 1726 (>=12 bytes: questID, arg1, arg2).
func DecodeQuestSkipByButton(body []byte) (QuestSkipByButtonRequest, error) {
	if len(body) < 12 {
		return QuestSkipByButtonRequest{}, fmt.Errorf("invalid quest skip by button length: %d", len(body))
	}
	return QuestSkipByButtonRequest{
		QuestID: binary.LittleEndian.Uint32(body[0:4]),
		Arg1:    binary.LittleEndian.Uint32(body[4:8]),
		Arg2:    binary.LittleEndian.Uint32(body[8:12]),
	}, nil
}

// DecodeEpisodeQuestClearButton decodes CMD 1745 (>=8 bytes: episodeID, questID).
func DecodeEpisodeQuestClearButton(body []byte) (EpisodeQuestClearRequest, error) {
	if len(body) < 8 {
		return EpisodeQuestClearRequest{}, fmt.Errorf("invalid episode quest clear length: %d", len(body))
	}
	return EpisodeQuestClearRequest{
		EpisodeID: binary.LittleEndian.Uint32(body[0:4]),
		QuestID:   binary.LittleEndian.Uint32(body[4:8]),
	}, nil
}

// QuestClearCheckAck encodes the 1-byte ACK body for CMD 1422 / 1423.
func QuestClearCheckAck(ok bool) []byte {
	if ok {
		return []byte{1}
	}
	return []byte{0}
}

// EpisodeQuestClearAck encodes the 1-byte ACK body for CMD 1745.
func EpisodeQuestClearAck() []byte {
	return []byte{1}
}
