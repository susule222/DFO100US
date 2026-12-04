package protocol

import (
	"encoding/binary"
	"testing"
)

func TestPixelNormalShopWireKeepsFullWidthItemShopAndNPC(t *testing.T) {
	var b [24]byte
	for i, v := range []uint32{617, 7, 0xffffffff, 2, 811, 0x100f0} {
		binary.LittleEndian.PutUint32(b[4*i:], v)
	}
	got, err := DecodePixelNormalShopWire(CmdEventQuery, b[:])
	if err != nil || got != (PixelNormalShopWire{LocalItem: 0xffffffff, Quantity: 2, Shop: 811, SourceNPC: 0x100f0}) {
		t.Fatalf("native shop request fields drifted: %+v %v", got, err)
	}
	for _, bad := range []struct {
		offset int
		value  uint32
	}{{4, 6}, {12, 0}, {12, 65536}, {20, 0xffffffff}} {
		a := b
		binary.LittleEndian.PutUint32(a[bad.offset:], bad.value)
		if _, err := DecodePixelNormalShopWire(CmdEventQuery, a[:]); err == nil {
			t.Fatalf("invalid shop panel fields accepted: %x", a)
		}
	}
	if _, err := DecodePixelNormalShopWire(CmdEventAction, b[:]); err == nil {
		t.Fatal("normal shop request was accepted on the wrong command")
	}
	for _, bad := range [][]byte{b[:23], append(b[:], 0), append(b[:], 1)} {
		if _, err := DecodePixelNormalShopWire(CmdEventQuery, bad); err == nil {
			t.Fatalf("mis-sized request accepted: %x", bad)
		}
	}
}

func TestPixelNormalShopACKIsPanelRefreshOnly(t *testing.T) {
	ack := PixelNormalShopACK()
	var want [45]byte
	want[0] = 1
	binary.LittleEndian.PutUint32(want[1:], 617)
	want[5] = 7
	if string(ack) != string(want[:]) {
		t.Fatalf("wrong ACK681 action-7 vector: %x", ack)
	}
}
