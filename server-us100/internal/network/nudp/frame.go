// Package nudp implements the US100 combat/dungeon UDP framing, reliable
// peer ordering (NUDPPeer::ProcessIncomingReliable), and NAT relay core.
package nudp

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

const (
	HeaderSize      = 16
	MaxDatagramSize = 1400
)

// Datagram types handled by NUDPCore / NUDPPeer.
const (
	TypeUnreliable byte = 0x00
	TypeReliable   byte = 0x01
	TypeAck        byte = 0x02
	TypePing       byte = 0x03
	TypeRegister   byte = 0x04
)

// Frame represents a serialized NUDP datagram header and payload.
type Frame struct {
	Type    byte
	Flags   byte
	PeerID  uint16
	Seq     uint32
	Ack     uint32
	Payload []byte
}

func computeFrameCRC16(buf []byte) uint16 {
	// Derive a fast CRC-16 from IEEE CRC-32 with checksum bytes [14:16] zeroed.
	tmp := make([]byte, len(buf))
	copy(tmp, buf)
	tmp[14] = 0
	tmp[15] = 0
	sum := crc32.ChecksumIEEE(tmp)
	return uint16((sum >> 16) ^ sum)
}

// MarshalBinary encodes Frame into wire bytes with a validated 16-byte header.
func (f Frame) MarshalBinary() ([]byte, error) {
	if HeaderSize+len(f.Payload) > MaxDatagramSize {
		return nil, fmt.Errorf("nudp payload too large: %d", len(f.Payload))
	}
	raw := make([]byte, HeaderSize+len(f.Payload))
	raw[0] = f.Type
	raw[1] = f.Flags
	binary.LittleEndian.PutUint16(raw[2:4], f.PeerID)
	binary.LittleEndian.PutUint32(raw[4:8], f.Seq)
	binary.LittleEndian.PutUint32(raw[8:12], f.Ack)
	binary.LittleEndian.PutUint16(raw[12:14], uint16(len(f.Payload)))
	copy(raw[HeaderSize:], f.Payload)
	csum := computeFrameCRC16(raw)
	binary.LittleEndian.PutUint16(raw[14:16], csum)
	return raw, nil
}

// Deserialize parses and validates an incoming NUDPCore datagram buffer.
func Deserialize(raw []byte) (Frame, error) {
	if len(raw) < HeaderSize || len(raw) > MaxDatagramSize {
		return Frame{}, fmt.Errorf("invalid nudp datagram length %d", len(raw))
	}
	payloadLen := int(binary.LittleEndian.Uint16(raw[12:14]))
	if HeaderSize+payloadLen != len(raw) {
		return Frame{}, fmt.Errorf("nudp length mismatch: header=%d actual=%d", payloadLen, len(raw)-HeaderSize)
	}
	wantCsum := binary.LittleEndian.Uint16(raw[14:16])
	if got := computeFrameCRC16(raw); got != wantCsum {
		return Frame{}, fmt.Errorf("nudp checksum mismatch: got=0x%04x want=0x%04x", got, wantCsum)
	}
	var payload []byte
	if payloadLen > 0 {
		payload = append([]byte(nil), raw[HeaderSize:]...)
	}
	return Frame{
		Type:    raw[0],
		Flags:   raw[1],
		PeerID:  binary.LittleEndian.Uint16(raw[2:4]),
		Seq:     binary.LittleEndian.Uint32(raw[4:8]),
		Ack:     binary.LittleEndian.Uint32(raw[8:12]),
		Payload: payload,
	}, nil
}
