package main

import (
	"dfolan/internal/game/wire"
	"dfolan/internal/network"
	"fmt"
)

const channelBannerKeyBytes = wire.ChannelBannerKeyBytes

// buildChannelInfoFrame builds the initial PB_ENUM_NOTIPACKET_CHANNELINFO
// server frame (kind=0, id=1) via internal/network.BuildChannelInfoFrame.
func buildChannelInfoFrame(serverID, channelID uint32, channelName string, keys []byte) ([]byte, error) {
	if serverID == 0 || channelID == 0 {
		return nil, fmt.Errorf("channel banner requires positive server_id (%d) and channel_id (%d)", serverID, channelID)
	}
	frame, _, err := network.BuildChannelInfoFrame(serverID, channelID, channelName, keys)
	return frame, err
}
