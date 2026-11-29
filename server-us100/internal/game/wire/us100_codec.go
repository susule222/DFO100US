package wire

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
)

// PacketKind distinguishes client commands from server notifications on the TCP wire.
const (
	PacketKindNoti byte = 0
	PacketKindCmd  byte = 1
)

// GenerateSessionKeys generates a 1024-byte US100 session key table where every
// byte is constrained to 0x01..0x7f (non-NUL 7-bit ASCII) as required by the
// protobuf string field in ChannelInfo.
func GenerateSessionKeys() ([]byte, error) {
	return GenerateSessionKeysFrom(rand.Reader)
}

// GenerateSessionKeysFrom generates a 1024-byte US100 key table from r using
// rejection sampling so every byte in 0x01..0x7f is uniformly distributed.
func GenerateSessionKeysFrom(r io.Reader) ([]byte, error) {
	out := make([]byte, ChannelBannerKeyBytes)
	buf := make([]byte, 2048)
	filled := 0
	for filled < ChannelBannerKeyBytes {
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("read session key entropy: %w", err)
		}
		for _, b := range buf {
			// Accept 0..253 and map mod 127 + 1 -> 0x01..0x7f (254 = 2 * 127, zero modulo bias).
			if b >= 254 {
				continue
			}
			out[filled] = (b % 127) + 1
			filled++
			if filled == ChannelBannerKeyBytes {
				break
			}
		}
	}
	return out, nil
}

// ValidateSessionKeys verifies that keys is a 1024-byte table with every byte
// in 0x01..0x7f.
func ValidateSessionKeys(keys []byte) error {
	if len(keys) != ChannelBannerKeyBytes {
		return fmt.Errorf("session key table must be %d bytes, got %d", ChannelBannerKeyBytes, len(keys))
	}
	for i, b := range keys {
		if b < 0x01 || b > 0x7f {
			return fmt.Errorf("session key byte[%d]=0x%02x outside 0x01..0x7f", i, b)
		}
	}
	return nil
}

// CipherKeys returns the 334-byte block cipher key slice derived from either a
// 1024-byte banner key table or an already-sliced 334-byte cipher key buffer.
func CipherKeys(keys []byte) ([]byte, error) {
	switch len(keys) {
	case ChannelBannerKeyBytes:
		return keys[:SessionKeyBytes], nil
	case SessionKeyBytes:
		return keys, nil
	default:
		return nil, fmt.Errorf("cipher keys length %d: need %d or %d", len(keys), SessionKeyBytes, ChannelBannerKeyBytes)
	}
}

// DecryptClientFrame decrypts a client TCP frame body and verifies the US100
// client header checksum (covering header bytes 11..12 plus decrypted payload
// against header byte 7).
func DecryptClientFrame(keys []byte, frame Frame) (plaintext []byte, verified bool, err error) {
	if len(frame.Raw) < ClientHeaderSize {
		return nil, false, fmt.Errorf("client frame too short: %d", len(frame.Raw))
	}
	ckeys, err := CipherKeys(keys)
	if err != nil {
		return nil, false, err
	}
	plain, err := DecryptPayload(ckeys, frame.ID, frame.Raw[ClientHeaderSize:])
	if err != nil {
		return nil, false, err
	}
	checkBuf := make([]byte, 2+len(plain))
	copy(checkBuf[:2], frame.Raw[11:13])
	copy(checkBuf[2:], plain)
	return plain, Checksum(checkBuf) == frame.Raw[7], nil
}

// EncodeServerFrame encrypts payload with the per-packet US100 cipher slot and
// wraps it into a 16-byte server TCP frame.
func EncodeServerFrame(keys []byte, kind byte, id uint16, payload []byte) ([]byte, error) {
	ckeys, err := CipherKeys(keys)
	if err != nil {
		return nil, err
	}
	ciphertext, err := EncryptPayload(ckeys, id, payload)
	if err != nil {
		return nil, err
	}
	return ServerFrame(kind, id, ciphertext)
}

// BuildClientFrame builds a valid client-formatted TCP frame (for testing and
// loopback simulation), including the 13-byte header checksum at byte 7.
func BuildClientFrame(keys []byte, kind byte, id uint16, seq uint16, payload []byte) ([]byte, error) {
	if kind > 1 {
		return nil, fmt.Errorf("invalid frame type %d", kind)
	}
	ckeys, err := CipherKeys(keys)
	if err != nil {
		return nil, err
	}
	ciphertext, err := EncryptPayload(ckeys, id, payload)
	if err != nil {
		return nil, err
	}
	b, align, err := packetCipher(ckeys, id)
	if err != nil {
		return nil, err
	}
	_ = b
	paddedLen := (len(payload) + align - 1) / align * align
	paddedPlain := make([]byte, paddedLen)
	copy(paddedPlain, payload)

	raw := make([]byte, ClientHeaderSize+len(ciphertext))
	raw[0] = kind
	binary.LittleEndian.PutUint16(raw[1:3], id)
	binary.LittleEndian.PutUint32(raw[3:7], uint32(len(raw)))
	binary.LittleEndian.PutUint16(raw[11:13], seq)

	checkBuf := make([]byte, 2+len(paddedPlain))
	copy(checkBuf[:2], raw[11:13])
	copy(checkBuf[2:], paddedPlain)
	raw[7] = Checksum(checkBuf)
	copy(raw[ClientHeaderSize:], ciphertext)
	return raw, nil
}

// EncodeChannelInfoBanner applies the initial ChannelInfo banner cipher
// (u32le(len(pb)) || pb, followed by bytewise XOR 0xb5 and ROL2) and wraps it
// as NOTI 1 (PacketKindNoti, id=1).
func EncodeChannelInfoBanner(pb []byte) ([]byte, error) {
	plain := make([]byte, 4+len(pb))
	binary.LittleEndian.PutUint32(plain[:4], uint32(len(pb)))
	copy(plain[4:], pb)
	cipher := make([]byte, len(plain))
	for i, b := range plain {
		x := b ^ 0xb5
		cipher[i] = (x << 2) | (x >> 6)
	}
	return ServerFrame(PacketKindNoti, 1, cipher)
}

// DecodeChannelInfoBanner unwraps a NOTI 1 server frame and decodes its
// XOR 0xb5 / ROR2 banner payload back into raw protobuf bytes.
func DecodeChannelInfoBanner(frameRaw []byte) ([]byte, error) {
	if err := ValidateServer(frameRaw); err != nil {
		return nil, err
	}
	if frameRaw[0] != PacketKindNoti || binary.LittleEndian.Uint16(frameRaw[1:3]) != 1 {
		return nil, fmt.Errorf("unexpected banner header kind=%d id=%d", frameRaw[0], binary.LittleEndian.Uint16(frameRaw[1:3]))
	}
	cipher := frameRaw[ServerHeaderSize:]
	if len(cipher) < 4 {
		return nil, fmt.Errorf("channel banner payload too short: %d", len(cipher))
	}
	if Checksum(cipher) != frameRaw[11] {
		return nil, fmt.Errorf("channel banner checksum mismatch")
	}
	plain := make([]byte, len(cipher))
	for i, c := range cipher {
		plain[i] = ((c >> 2) | (c << 6)) ^ 0xb5
	}
	pbLen := int(binary.LittleEndian.Uint32(plain[:4]))
	if pbLen != len(plain)-4 {
		return nil, fmt.Errorf("channel banner protobuf length %d != payload %d", pbLen, len(plain)-4)
	}
	return plain[4:], nil
}
