package main

import (
	"os"
	"testing"
)

func TestWisdomPreviewRejectsSharedProfilesAndRemoteBind(t *testing.T) {
	if err := validateWisdomPreviewIsolation("127.0.0.1:39165", "", false); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"0.0.0.0:39165", "localhost:39165", "[::1]:39165", "127.0.0.1:0", "127.0.0.1:invalid", "127.0.0.1:65536"} {
		if err := validateWisdomPreviewIsolation(addr, "", false); err == nil {
			t.Fatalf("profile accepted non-explicit local bind %q", addr)
		}
	}
	if validateWisdomPreviewIsolation("127.0.0.1:39165", "main.json", false) == nil ||
		validateWisdomPreviewIsolation("127.0.0.1:39165", "", true) == nil {
		t.Fatal("preview accepted existing database or account mode")
	}
	if !wisdomPreviewOptionalLoopback("", "127.0.0.1:0") || wisdomPreviewOptionalLoopback("127.0.0.1:0", "0.0.0.0:10001") {
		t.Fatal("incorrect companion listener guard")
	}
}

func TestWisdomPreviewLoadsRoomAndShopMatchedAcrossCandidateRevision(t *testing.T) {
	path := os.Getenv("US100_TEST_WISDOM_PREVIEW_PROFILE")
	if path == "" {
		t.Skip("paired Wisdom preview artifact not supplied")
	}
	rt, err := loadWisdomPreview(path)
	if err != nil || len(rt.offers) != 11 || rt.offers[50051695].Cost != 30 ||
		rt.base[8] != 0 || rt.base[12] != 0 || rt.payout.SliversPerBreak == 0 {
		t.Fatalf("mismatched room/source preview profile: %v", err)
	}
}
