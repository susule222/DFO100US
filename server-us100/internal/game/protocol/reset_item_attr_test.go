package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDecodeResetItemAttr(t *testing.T) {
	raw := make([]byte, 11)
	binary.LittleEndian.PutUint16(raw[0:2], 14)
	binary.LittleEndian.PutUint32(raw[2:6], 10012345)
	raw[6] = 0
	binary.LittleEndian.PutUint16(raw[7:9], 121)
	binary.LittleEndian.PutUint16(raw[9:11], 1)

	got, err := DecodeResetItemAttr(raw)
	if err != nil {
		t.Fatalf("decode 11-byte failed: %v", err)
	}
	want := ResetItemAttrRequest{Slot: 14, Template: 10012345, Space: 0, MaterialSlot: 121, Mode: 1}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}

	padded := append(append([]byte(nil), raw...), 0, 0, 0, 0, 0)
	got, err = DecodeResetItemAttr(padded)
	if err != nil || got != want {
		t.Fatalf("decode 16-byte failed: got=%+v err=%v", got, err)
	}

	badPad := append(append([]byte(nil), raw...), 0, 0, 0, 0, 1)
	if _, err := DecodeResetItemAttr(badPad); err == nil {
		t.Fatal("expected non-zero padding to be rejected")
	}
	if _, err := DecodeResetItemAttr(raw[:10]); err == nil {
		t.Fatal("expected short payload to be rejected")
	}
}

func TestEncodeResetItemAttr(t *testing.T) {
	ack := ResetItemAttrSuccess(121, 5, 1)
	want := []byte{1, 121, 0, 5, 0, 0, 0, 1, 0}
	if !bytes.Equal(ack, want) {
		t.Fatalf("success ACK got %x want %x", ack, want)
	}
	ref := ResetItemAttrRefused(0x16)
	if !bytes.Equal(ref, []byte{0, 0x16, 0}) {
		t.Fatalf("refused ACK got %x want 001600", ref)
	}
}
