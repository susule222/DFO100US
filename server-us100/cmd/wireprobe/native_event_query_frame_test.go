package main

import (
	"bytes"
	"testing"

	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
)

// Use the actual client frame codec, not naked sender words, to exercise the
// zero padding still present when the world dispatcher receives CMD681.
func nativeEventQueryPlain(t *testing.T, body []byte) []byte {
	t.Helper()
	const cmd = protocol.CmdEventQuery
	keys := bytes.Repeat([]byte{0x51}, wire.SessionKeyBytes)
	raw, err := wire.BuildClientFrame(keys, wire.PacketKindCmd, cmd, 1, body)
	if err != nil {
		t.Fatal(err)
	}
	p, verified, err := wire.DecryptClientFrame(keys, wire.Frame{ID: cmd, Raw: raw})
	size := (len(body) + 15) &^ 15
	if err != nil || !verified || len(p) != size || !bytes.Equal(body, p[:len(body)]) ||
		!bytes.Equal(p[len(body):], make([]byte, size-len(body))) {
		t.Fatalf("CMD681 encrypted fixture: size=%d want %d verified=%v err=%v", len(p), size, verified, err)
	}
	return p
}

func TestPixelNativeEventQueryEncryptedFrameLongAction(t *testing.T) {
	valid := nativeEventQueryPlain(t, makeEventCMD(617, 7, 8123, 0, 0, 5))
	got, err := protocol.DecodePixelUIAction(valid)
	if err != nil || got.Action != 7 || got.Count != 4 || got.Args != [4]uint32{8123, 0, 0, 5} {
		t.Fatalf("native 24-byte Pixel action: %+v %v", got, err)
	}
	bad := bytes.Clone(valid)
	bad[len(bad)-1] = 0xff
	for _, body := range [][]byte{bad, append(valid, make([]byte, 16)...)} {
		if _, err := protocol.DecodePixelUIAction(nativeEventQueryPlain(t, body)); err == nil {
			t.Fatal("accepted invalid but checksum-valid Pixel tail")
		}
	}
}
