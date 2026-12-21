package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestDecodeDisjointAvatar(t *testing.T) {
	// Live capture from events.jsonl: 0000fd9800000000 (slot=0, template=39165).
	raw, err := hex.DecodeString("0000fd9800000000")
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeDisjointAvatar(raw)
	if err != nil {
		t.Fatalf("decode live capture failed: %v", err)
	}
	if got.Slot != 0 || got.Template != 39165 {
		t.Fatalf("got %+v want {Slot:0 Template:39165}", got)
	}
	if _, err := DecodeDisjointAvatar(raw[:6]); err != nil {
		t.Fatalf("decode 6-byte failed: %v", err)
	}
	if _, err := DecodeDisjointAvatar(append(append([]byte(nil), raw...), make([]byte, 8)...)); err != nil {
		t.Fatalf("decode 16-byte failed: %v", err)
	}
	bad := append([]byte(nil), raw...)
	bad[7] = 1
	if _, err := DecodeDisjointAvatar(bad); err == nil {
		t.Fatal("expected non-zero padding error")
	}
	if _, err := DecodeDisjointAvatar(raw[:5]); err == nil {
		t.Fatal("expected short payload error")
	}
}

func TestEncodeDisjointAvatar(t *testing.T) {
	ack := DisjointAvatarSuccess(3, []DisjointAvatarReward{
		{Slot: 289, Template: 2500020, Count: 1},
		{Slot: 290, Template: 2500033, Count: 2},
	})
	if len(ack) != 5+20 || ack[0] != 1 {
		t.Fatalf("unexpected ACK length/status: %x", ack)
	}
	if binary.LittleEndian.Uint16(ack[1:3]) != 3 || binary.LittleEndian.Uint16(ack[3:5]) != 2 {
		t.Fatalf("unexpected ACK header: %x", ack[:5])
	}
	if binary.LittleEndian.Uint16(ack[5:7]) != 289 || binary.LittleEndian.Uint32(ack[7:11]) != 2500020 || binary.LittleEndian.Uint32(ack[11:15]) != 1 {
		t.Fatalf("unexpected reward 0: %x", ack[5:15])
	}
	if !bytes.Equal(DisjointAvatarRefused(0xd6), []byte{0, 0xd6, 0}) {
		t.Fatalf("unexpected refusal: %x", DisjointAvatarRefused(0xd6))
	}
}

func TestDecodeAndEncodeCompoundEmblem(t *testing.T) {
	for count := 2; count <= 5; count++ {
		need := 2 + count*6
		aligned := ((need + 7) / 8) * 8
		buf := make([]byte, aligned)
		buf[0] = byte(count)
		for i := 0; i < count; i++ {
			off := 1 + i*6
			binary.LittleEndian.PutUint32(buf[off:off+4], 2500020+uint32(i))
			binary.LittleEndian.PutUint16(buf[off+4:off+6], 289+uint16(i))
		}
		buf[1+count*6] = 1
		got, err := DecodeCompoundEmblem(buf)
		if err != nil {
			t.Fatalf("count=%d decode failed: %v", count, err)
		}
		if len(got.Inputs) != count || got.Flag != 1 {
			t.Fatalf("count=%d got %+v", count, got)
		}
		if got.Inputs[0].Template != 2500020 || got.Inputs[0].Slot != 289 {
			t.Fatalf("count=%d bad input 0: %+v", count, got.Inputs[0])
		}
		// Unaligned exact length also accepted.
		if _, err := DecodeCompoundEmblem(buf[:need]); err != nil {
			t.Fatalf("count=%d exact decode failed: %v", count, err)
		}
		// Non-zero padding rejected when padded.
		if aligned > need {
			bad := append([]byte(nil), buf...)
			bad[aligned-1] = 0x55
			if _, err := DecodeCompoundEmblem(bad); err == nil {
				t.Fatalf("count=%d expected padding error", count)
			}
		}
	}
	if _, err := DecodeCompoundEmblem([]byte{1, 0, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("expected count=1 error")
	}
	if _, err := DecodeCompoundEmblem([]byte{6, 0, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("expected count=6 error")
	}

	ack := CompoundEmblemSuccess([]CompoundEmblemResult{{Template: 2500033, Count: 1}})
	want := make([]byte, 10)
	want[0], want[1] = 1, 1
	binary.LittleEndian.PutUint32(want[2:6], 2500033)
	binary.LittleEndian.PutUint32(want[6:10], 1)
	if !bytes.Equal(ack, want) {
		t.Fatalf("ACK 256 got %x want %x", ack, want)
	}
	if !bytes.Equal(CompoundEmblemRefused(0xd9), []byte{0, 0xd9, 0}) {
		t.Fatalf("unexpected refusal: %x", CompoundEmblemRefused(0xd9))
	}
}
