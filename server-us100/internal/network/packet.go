// Package network provides the refactored US100 (DFO v2.24.0.124) TCP session,
// routing, handshake, and socket tuning core built over internal/game/wire and
// internal/game/dnfpb.
package network

import (
	"dfolan/internal/game/wire"
	"encoding/binary"
	"fmt"
	"io"
)

const (
	KindNoti = wire.PacketKindNoti
	KindCmd  = wire.PacketKindCmd
)

// OutboundPacket is an unencrypted server packet queued for transmission.
type OutboundPacket struct {
	Name    string
	Kind    byte
	ID      uint16
	Payload []byte
}

// PreparedPacket holds an encrypted, framed US100 server packet ready for writev/copy.
type PreparedPacket struct {
	Name    string
	Kind    byte
	ID      uint16
	Payload []byte
	Frame   []byte
}

// Packet represents a received client frame and its optional decrypted plaintext.
type Packet struct {
	Kind         byte
	ID           uint16
	Seq          uint16
	Raw          []byte
	Payload      []byte
	Decrypted    bool
	Verified     bool
	DecryptError error
}

// PreparePackets encrypts and frames outbound packets with the session key table.
func PreparePackets(keys []byte, packets []OutboundPacket) ([]PreparedPacket, error) {
	if len(packets) == 0 {
		return nil, nil
	}
	prepared := make([]PreparedPacket, 0, len(packets))
	for _, pkt := range packets {
		raw, err := wire.EncodeServerFrame(keys, pkt.Kind, pkt.ID, pkt.Payload)
		if err != nil {
			return nil, fmt.Errorf("prepare %s (kind=%d id=%d): %w", pkt.Name, pkt.Kind, pkt.ID, err)
		}
		prepared = append(prepared, PreparedPacket{
			Name:    pkt.Name,
			Kind:    pkt.Kind,
			ID:      pkt.ID,
			Payload: pkt.Payload,
			Frame:   raw,
		})
	}
	return prepared, nil
}

// WritePrepared coalesces prepared frames into a single Write call and invokes sent after writing.
func WritePrepared(w io.Writer, packets []PreparedPacket, sent func(PreparedPacket)) error {
	switch len(packets) {
	case 0:
		return nil
	case 1:
		if _, err := w.Write(packets[0].Frame); err != nil {
			return err
		}
		if sent != nil {
			sent(packets[0])
		}
		return nil
	default:
		total := 0
		for _, pkt := range packets {
			total += len(pkt.Frame)
		}
		buf := make([]byte, 0, total)
		for _, pkt := range packets {
			buf = append(buf, pkt.Frame...)
		}
		if _, err := w.Write(buf); err != nil {
			return err
		}
		if sent != nil {
			for _, pkt := range packets {
				sent(pkt)
			}
		}
		return nil
	}
}

// DecodeFrame converts a wire.Frame into a Packet and optionally decrypts its body.
func DecodeFrame(keys []byte, frame wire.Frame, decrypt bool) Packet {
	pkt := Packet{
		Kind: frame.Type,
		ID:   frame.ID,
		Raw:  frame.Raw,
	}
	if len(frame.Raw) >= wire.ClientHeaderSize {
		pkt.Seq = binary.LittleEndian.Uint16(frame.Raw[11:13])
	}
	if !decrypt || len(frame.Raw) < wire.ClientHeaderSize {
		return pkt
	}
	plain, ok, err := wire.DecryptClientFrame(keys, frame)
	if err != nil {
		pkt.DecryptError = err
		return pkt
	}
	pkt.Payload = plain
	pkt.Decrypted = true
	pkt.Verified = ok
	return pkt
}
