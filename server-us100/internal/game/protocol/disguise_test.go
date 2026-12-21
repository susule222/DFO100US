package protocol

import (
	"encoding/hex"
	"testing"
)

func TestDecodeDisguise(t *testing.T) {
	t.Run("live creature capture", func(t *testing.T) {
		raw, err := hex.DecodeString("03b208000013c09d0000000000000000")
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeDisguise(raw)
		if err != nil {
			t.Fatalf("DecodeDisguise failed: %v", err)
		}
		want := DisguiseRequest{
			Type:         3,
			Index:        2226,
			ItemTemplate: 10338323,
		}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("clear request", func(t *testing.T) {
		raw := make([]byte, 9)
		got, err := DecodeDisguise(raw)
		if err != nil {
			t.Fatalf("DecodeDisguise clear failed: %v", err)
		}
		if got != (DisguiseRequest{}) {
			t.Fatalf("got %+v, want zero", got)
		}
	})

	t.Run("truncated", func(t *testing.T) {
		if _, err := DecodeDisguise(make([]byte, 8)); err == nil {
			t.Fatal("expected error for truncated payload")
		}
	})

	t.Run("invalid type", func(t *testing.T) {
		raw := []byte{4, 1, 0, 0, 0, 0, 0, 0, 0}
		if _, err := DecodeDisguise(raw); err == nil {
			t.Fatal("expected error for invalid disguise type")
		}
	})

	t.Run("non-zero type with zero index", func(t *testing.T) {
		raw := []byte{3, 0, 0, 0, 0, 0x13, 0xc0, 0x9d, 0x00}
		if _, err := DecodeDisguise(raw); err == nil {
			t.Fatal("expected error for non-zero disguise type with zero index")
		}
	})
}
