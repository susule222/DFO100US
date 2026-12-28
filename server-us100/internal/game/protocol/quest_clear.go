package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// Client -> Server (CMD, kind = 1) verified in DFO.exe:
	// - 1422/1423 (0x58e/0x58f): pre-clear check (u32), ACK handler 0x1434a0d90
	//   reads u8 status (dl != 0 invokes 0x14318f940).
	// - 1449 (0x5a9): ENUM_CDMPACKET_QUEST_CLEAR_BY_BUTTON (0 bytes).
	// - 1706 (0x6aa): ENUM_CMDPACKET_QUEST_QUICK_CLEAR (u32 scenarioID).
	// - 1726 (0x6be): ENUM_CMDPACKET_QUEST_SKIP_BY_BUTTON (u32 scenarioID, u32 targetQuestID, u32 param3).
	// - 1745 (0x6d1): ENUM_CMDPACKET_EPISODE_QUEST_CLEAR_BUTTON (u32 episodeID, u32 questID).
	CmdQuestClearCheck         uint16 = 1422
	CmdQuestClearCheckAlt      uint16 = 1423
	CmdQuestClearByButton      uint16 = 1449
	CmdQuestQuickClear         uint16 = 1706
	CmdQuestSkipByButton       uint16 = 1726
	CmdEpisodeQuestClearButton uint16 = 1745
)

// QuestSkipByButtonRequest is the decoded 12-byte body of CMD 1726.
type QuestSkipByButtonRequest struct {
	ScenarioID    uint32
	TargetQuestID uint32
	Param3        uint32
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

// DecodeQuestQuickClear decodes CMD 1706 (>=4 bytes: scenarioID).
func DecodeQuestQuickClear(body []byte) (uint32, error) {
	if len(body) < 4 {
		return 0, fmt.Errorf("invalid quest quick clear length: %d", len(body))
	}
	return binary.LittleEndian.Uint32(body[0:4]), nil
}

// DecodeQuestSkipByButton decodes CMD 1726 (>=12 bytes: scenarioID, targetQuestID, param3).
func DecodeQuestSkipByButton(body []byte) (QuestSkipByButtonRequest, error) {
	if len(body) < 12 {
		return QuestSkipByButtonRequest{}, fmt.Errorf("invalid quest skip by button length: %d", len(body))
	}
	return QuestSkipByButtonRequest{
		ScenarioID:    binary.LittleEndian.Uint32(body[0:4]),
		TargetQuestID: binary.LittleEndian.Uint32(body[4:8]),
		Param3:        binary.LittleEndian.Uint32(body[8:12]),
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
