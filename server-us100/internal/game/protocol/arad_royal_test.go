package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDecodeAradRoyalSelectionFromNativePopup(t *testing.T) {
	mk := func(values ...uint32) (b []byte) {
		for _, n := range values {
			b = binary.LittleEndian.AppendUint32(b, n)
		}
		return b
	}
	for _, b := range [][]byte{mk(516, 1, 47), mk(516, 1, 47, 0)} {
		if sel, err := DecodeAradRoyalSelection(681, b); err != nil || sel != 47 {
			t.Fatalf("native selector %d, %v", sel, err)
		}
	}
	if sel, err := DecodeAradRoyalSelection(681, mk(516, 1, 0)); err != nil || sel != 0 {
		t.Fatal("zero opaque selector prematurely treated as an invalid role ID")
	}
	for _, c := range []struct {
		cmd uint16
		b   []byte
	}{
		{680, mk(516, 1, 47)}, {681, mk(516, 1)}, {681, mk(516, 1, 0xffffffff)},
		{681, mk(475, 1, 47)}, {681, mk(4165, 1, 47)}, {681, mk(516, 5)}, {681, mk(516, 6)},
		{681, mk(516, 1, 47, 1)}, {681, mk(516, 1, 47, 0, 0)}, {681, mk(516, 1, 47)[:11]},
	} {
		if _, err := DecodeAradRoyalSelection(c.cmd, c.b); err == nil {
			t.Fatalf("accepted bad Royal selector (%d, %x)", c.cmd, c.b)
		}
	}
	if _, err := DecodeAradPassUIAction(681, mk(516, 3)); err == nil {
		t.Fatal("CMD680 action 3 was confused with CMD681")
	}
}

func TestAradRoyalAuxOnlyChangesRosterSelector(t *testing.T) {
	// Sentinels prove the unrelated fields have not been reinterpreted as
	// purchase, availability or callback state. Not a real captured frame.
	pl := []byte{71, 62, 53, 44, 47, 0, 0, 0, 9, 7}
	a, err := DecodeAradPassAux(pl)
	if err != nil || a.RoyalSelector() != 47 {
		t.Fatalf("Royal selector was not read at +4: %+v %v", a, err)
	}
	for _, v := range []uint32{0, 79, AradRoyalNoSelector} {
		out := a.WithRoyalSelector(v)
		if !bytes.Equal(out[:4], pl[:4]) || !bytes.Equal(out[8:], pl[8:]) || binary.LittleEndian.Uint32(out[4:8]) != v {
			t.Fatalf("Royal selector projection wrote outside +4: %x", out)
		}
	}
}
