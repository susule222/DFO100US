package network

import (
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/wire"
	"encoding/binary"
	"fmt"
	"time"
)

// BuildChannelInfoFrame generates the US100 NOTI 1 (PB_ENUM_NOTIPACKET_CHANNELINFO)
// banner frame carrying the 1024-byte session key table and channel metadata.
// If keys is nil, a fresh CSPRNG 1024-byte 0x01..0x7f key table is generated.
func BuildChannelInfoFrame(serverID, channelID uint32, channelName string, keys []byte) ([]byte, []byte, error) {
	var err error
	if keys == nil {
		keys, err = wire.GenerateSessionKeys()
		if err != nil {
			return nil, nil, err
		}
	} else {
		if err := wire.ValidateSessionKeys(keys); err != nil {
			return nil, nil, fmt.Errorf("invalid channel banner keys: %w", err)
		}
		keys = append([]byte(nil), keys...)
	}
	pb := dnfpb.ChannelInfo{
		Accept:      1,
		Keys:        keys,
		ChannelName: channelName,
		ServerID:    serverID,
		ChannelID:   channelID,
	}.MarshalPB()
	frame, err := wire.EncodeChannelInfoBanner(pb)
	if err != nil {
		return nil, nil, err
	}
	return frame, keys, nil
}

// BuildPrecheckAck returns the US100 ACK 1554 precheck OK response payload.
func BuildPrecheckAck() []byte {
	return dnfpb.PrecheckResponse(1)
}

// BuildLoginAckForChannel returns the 40-byte flat US100 ACK 1 login response
// with live server time and the session's channel type in buf[3].
func BuildLoginAckForChannel(now time.Time, channelType uint8) []byte {
	if now.IsZero() {
		now = time.Now()
	}
	return dnfpb.LoginAckPayloadWithChannelType(uint32(now.Unix()), channelType)
}

// BuildLoginAck returns the 40-byte flat US100 ACK 1 login response with live server time.
func BuildLoginAck(now time.Time) []byte {
	return BuildLoginAckForChannel(now, 0)
}

// RegisterDefaultHandshake registers live US100 pre-character handshake handlers
// (CMD 1554 precheck and CMD 1 login) on r so the core TCP pipeline no longer
// depends on static .bin fixture files.
func RegisterDefaultHandshake(r *Router, nowFn func() time.Time) {
	if nowFn == nil {
		nowFn = time.Now
	}
	r.HandleCmd(dnfpb.CmdPrecheck, func(s *Session, pkt Packet) error {
		return s.Send(KindCmd, dnfpb.CmdPrecheck, BuildPrecheckAck())
	})
	r.HandleCmd(dnfpb.CmdLogin, func(s *Session, pkt Packet) error {
		ack := BuildLoginAckForChannel(nowFn(), s.ChannelType)
		if len(ack) >= 8 {
			s.SetLoginCipherKey(binary.LittleEndian.Uint32(ack[4:8]))
		}
		return s.Send(KindCmd, dnfpb.CmdLogin, ack)
	})
}
