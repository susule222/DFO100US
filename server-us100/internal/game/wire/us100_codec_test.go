package wire

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestGenerateSessionKeys(t *testing.T) {
	k1, err := GenerateSessionKeys()
	if err != nil {
		t.Fatalf("GenerateSessionKeys: %v", err)
	}
	if err := ValidateSessionKeys(k1); err != nil {
		t.Fatalf("ValidateSessionKeys: %v", err)
	}
	k2, err := GenerateSessionKeys()
	if err != nil {
		t.Fatalf("GenerateSessionKeys second call: %v", err)
	}
	if bytes.Equal(k1, k2) {
		t.Fatalf("two CSPRNG key tables should not match")
	}
	if _, err := CipherKeys(k1); err != nil {
		t.Fatalf("CipherKeys(1024): %v", err)
	}
	if _, err := CipherKeys(k1[:SessionKeyBytes]); err != nil {
		t.Fatalf("CipherKeys(334): %v", err)
	}
}

func TestChannelInfoBannerRoundTrip(t *testing.T) {
	pb := []byte{0x10, 0x01, 0x1a, 0x04, 'a', 'b', 'c', 'd'}
	frameRaw, err := EncodeChannelInfoBanner(pb)
	if err != nil {
		t.Fatalf("EncodeChannelInfoBanner: %v", err)
	}
	decoded, err := DecodeChannelInfoBanner(frameRaw)
	if err != nil {
		t.Fatalf("DecodeChannelInfoBanner: %v", err)
	}
	if !bytes.Equal(decoded, pb) {
		t.Fatalf("decoded mismatch: got %x want %x", decoded, pb)
	}
}

func TestAllCipherSlotsRoundTrip(t *testing.T) {
	keys, err := GenerateSessionKeys()
	if err != nil {
		t.Fatalf("GenerateSessionKeys: %v", err)
	}
	payload := []byte("us100-codec-roundtrip-payload-0123456789")
	for slot := uint16(0); slot < 14; slot++ {
		id := slot + 14*3
		raw, err := BuildClientFrame(keys, PacketKindCmd, id, slot+1, payload)
		if err != nil {
			t.Fatalf("BuildClientFrame(slot=%d): %v", slot, err)
		}
		frame, err := ReadClient(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("ReadClient(slot=%d): %v", slot, err)
		}
		plain, ok, err := DecryptClientFrame(keys, frame)
		if err != nil {
			t.Fatalf("DecryptClientFrame(slot=%d): %v", slot, err)
		}
		if !ok {
			t.Fatalf("checksum verification failed on slot %d", slot)
		}
		if !bytes.HasPrefix(plain, payload) {
			t.Fatalf("slot %d plain mismatch: %x", slot, plain)
		}

		srvRaw, err := EncodeServerFrame(keys, PacketKindNoti, id, payload)
		if err != nil {
			t.Fatalf("EncodeServerFrame(slot=%d): %v", slot, err)
		}
		if err := ValidateServer(srvRaw); err != nil {
			t.Fatalf("ValidateServer(slot=%d): %v", slot, err)
		}
		ck, _ := CipherKeys(keys)
		if Checksum(srvRaw[ServerHeaderSize:]) != srvRaw[11] {
			t.Fatalf("server checksum mismatch on slot %d", slot)
		}
		srvPlain, err := DecryptPayload(ck, id, srvRaw[ServerHeaderSize:])
		if err != nil || !bytes.HasPrefix(srvPlain, payload) {
			t.Fatalf("server payload decrypt mismatch on slot %d: %v", slot, err)
		}
	}

	// Empty client frame body (e.g., parameterless command).
	rawEmpty, err := BuildClientFrame(keys, PacketKindCmd, 7, 42, nil)
	if err != nil {
		t.Fatalf("BuildClientFrame empty: %v", err)
	}
	if binary.LittleEndian.Uint32(rawEmpty[3:7]) != ClientHeaderSize {
		t.Fatalf("expected bare header size %d, got %d", ClientHeaderSize, binary.LittleEndian.Uint32(rawEmpty[3:7]))
	}
	frameEmpty, err := ReadClient(bytes.NewReader(rawEmpty))
	if err != nil {
		t.Fatalf("ReadClient empty: %v", err)
	}
	plainEmpty, ok, err := DecryptClientFrame(keys, frameEmpty)
	if err != nil || !ok || len(plainEmpty) != 0 {
		t.Fatalf("empty frame decrypt: len=%d ok=%v err=%v", len(plainEmpty), ok, err)
	}
}
