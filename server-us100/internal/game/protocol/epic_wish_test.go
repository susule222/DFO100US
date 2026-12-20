package protocol

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"testing"
)

func TestEpicWishSaveCaptured(t *testing.T) {
	raw, err := hex.DecodeString("010556cef605a954f8059991f70575dbf9051118f90500000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeEpicWishSave(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint32{100060758, 100160681, 100110745, 100260725, 100210705}
	if got.List != 1 || !reflect.DeepEqual(got.Items, want) {
		t.Fatalf("got=%+v want list=1 items=%v", got, want)
	}
}

func TestEpicWishSaveRejections(t *testing.T) {
	cases := []struct {
		name string
		hex  string
	}{
		{"short", "01"},
		{"list_2", "0200"},
		{"count_6", "0006010000000200000003000000040000000500000006000000"},
		{"duplicate", "000256cef60556cef605"},
		{"zero_item", "000100000000"},
		{"nonzero_tail", "00000001"},
		{"truncated", "000256cef605"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := hex.DecodeString(tc.hex)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeEpicWishSave(b); err == nil {
				t.Fatalf("expected error for %s (%s)", tc.name, tc.hex)
			}
		})
	}
}

func TestEpicWishResponses(t *testing.T) {
	noti, err := EpicWishList([EpicWishLists][]uint32{nil, {100060758}})
	if err != nil {
		t.Fatal(err)
	}
	wantNoti, _ := hex.DecodeString("020000010156cef605")
	if !bytes.Equal(noti, wantNoti) {
		t.Fatalf("NOTI 1280 = %x, want %x", noti, wantNoti)
	}
	if !bytes.Equal(EpicWishSaveSuccess(), []byte{1}) {
		t.Fatalf("success = %x", EpicWishSaveSuccess())
	}
	if !bytes.Equal(EpicWishSaveRefusal(), []byte{0, 1, 0}) {
		t.Fatalf("refusal = %x", EpicWishSaveRefusal())
	}
	if _, err := EpicWishList([EpicWishLists][]uint32{{1, 2, 3, 4, 5, 6}, nil}); err == nil {
		t.Fatal("accepted >5 items in NOTI 1280")
	}
}
