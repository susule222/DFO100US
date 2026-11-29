package dnfpb

import "fmt"

// PacketKind distinguishes server notification streams from client command/ack streams.
type PacketKind byte

const (
	KindNoti PacketKind = 0
	KindCmd  PacketKind = 1
)

// Verified US100 notification packet IDs (NotiPackets.pb / PacketHeaders.pb).
const (
	NotiChannelInfo          uint16 = 1  // PB_ENUM_NOTIPACKET_CHANNELINFO
	NotiAcceptableQuestList  uint16 = 21 // PB_ENUM_NOTIPACKET_ACCEPTABLE_QUEST_LIST
)

// Verified US100 client command / server ACK IDs (CmdPackets.pb / PacketHeaders.pb).
const (
	CmdLogin                 uint16 = 1    // PB_ENUM_CMDPACKET_LOGIN
	CmdSelectCharacterList   uint16 = 8    // PB_ENUM_CMDPACKET_SELECT_CHARACTER / roster query
	CmdDeleteItem            uint16 = 18   // PB_ENUM_CMDPACKET_DELETE_ITEM
	CmdSortItems             uint16 = 20   // PB_ENUM_CMDPACKET_SORT_ITEMS
	CmdCheckCharacterName    uint16 = 684  // character name check during creation
	CmdPrecheck              uint16 = 1554 // US100 session precheck before login
)

var notiNames = map[uint16]string{
	NotiChannelInfo:         "PB_ENUM_NOTIPACKET_CHANNELINFO",
	NotiAcceptableQuestList: "PB_ENUM_NOTIPACKET_ACCEPTABLE_QUEST_LIST",
}

var cmdNames = map[uint16]string{
	CmdLogin:               "PB_ENUM_CMDPACKET_LOGIN",
	CmdSelectCharacterList: "PB_ENUM_CMDPACKET_SELECT_CHARACTER_LIST",
	CmdDeleteItem:          "PB_ENUM_CMDPACKET_DELETE_ITEM",
	CmdSortItems:           "PB_ENUM_CMDPACKET_SORT_ITEMS",
	CmdCheckCharacterName:  "PB_ENUM_CMDPACKET_CHECK_CHARACTER_NAME",
	CmdPrecheck:            "PB_ENUM_CMDPACKET_PRECHECK",
}

// PacketName returns the canonical PacketHeaders enum name when known.
func PacketName(kind PacketKind, id uint16) string {
	switch kind {
	case KindNoti:
		if s, ok := notiNames[id]; ok {
			return s
		}
		return fmt.Sprintf("NOTI_%d", id)
	case KindCmd:
		if s, ok := cmdNames[id]; ok {
			return s
		}
		return fmt.Sprintf("CMD_%d", id)
	default:
		return fmt.Sprintf("KIND%d_%d", kind, id)
	}
}
