package protocol

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestEmptyEventClearRewardRetainsNativeResultShape(t *testing.T) {
	if _, err := ClearRewardUS224(ClearRewardUS224State{}); err == nil {
		t.Fatal("ordinary committed reward accepted without base EXP")
	}
	baseline, err := ClearRewardUS224(ClearRewardUS224State{BaseExperience: 1})
	if err != nil {
		t.Fatal(err)
	}
	clear(baseline[:4])
	empty, err := EmptyEventClearRewardUS224()
	if err != nil || !bytes.Equal(empty, baseline) {
		t.Fatalf("event no-EXP result changed layout (got %d, expected %d): %v", len(empty), len(baseline), err)
	}
}

func TestCurrentNativeSettlementPackets(t *testing.T) {
	for _, name := range []string{"play_result", "clear_reward"} {
		file := "testdata/native_" + name + "_current.json"
		if name == "play_result" {
			file = "testdata/native_play_result_record30.json"
		}
		b, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		var f struct {
			Payload   string `json:"payload_hex"`
			Consumed  int
			Truncated string `json:"truncation_failure"`
		}
		if e = json.Unmarshal(b, &f); e != nil {
			t.Fatal(e)
		}
		var p []byte
		if name == "play_result" {
			p, e = PlayResultNotice(3, 50, 50, 60000, true)
		} else {
			p, e = ClearReward(ClearRewardState{BaseExperience: 500, ScoreExperience: 50, MonsterExperience: 1234})
		}
		if e != nil || hex.EncodeToString(p) != f.Payload || len(p) != f.Consumed || f.Truncated == "" {
			t.Fatal(name, "native current result mismatch", e)
		}
	}
	b, e := os.ReadFile("testdata/native_play_result_request.json")
	if e != nil {
		t.Fatal(e)
	}
	var f struct {
		Payload string `json:"payload_hex"`
	}
	if e = json.Unmarshal(b, &f); e != nil {
		t.Fatal(e)
	}
	p, e := hex.DecodeString(f.Payload)
	if e != nil {
		t.Fatal(e)
	}
	r, e := DecodePlayResult(p)
	if e != nil || r.Actor != 3 || r.RankPoint != 50 {
		t.Fatal(r, e)
	}
	full := append(append(append([]byte{}, p...), requestDigest(p)...), make([]byte, 128-len(p)-4)...)
	if _, e = DecodePlayResult(full); e != nil {
		t.Fatal(e)
	}
	if _, e = DecodePlayResult(p[:len(p)-1]); e == nil {
		t.Fatal("truncated result accepted")
	}
	p[75]++
	if _, e = DecodePlayResult(p); e == nil {
		t.Fatal("conflicting solo rank accepted")
	}
}

func TestDecodePlayResultPartyRows(t *testing.T) {
	// Exact 128-byte 2-member live capture from runtime/interactive/events.jsonl line [595].
	raw2, err := hex.DecodeString("000000020a000000000063524e000000003211020000df00000014020000dd000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000630200000000000000000000006077010082ef0000607701009af300000900000000000000000847bcac00000000")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := DecodePlayResult(raw2)
	if err != nil {
		t.Fatalf("DecodePlayResult(2-member capture): %v", err)
	}
	if len(r2.Participants) != 2 {
		t.Fatalf("expected 2 participants, got %d", len(r2.Participants))
	}
	if rank, ok := r2.RankForActor(0x000a); !ok || rank != 0x63 {
		t.Fatalf("actor 0x000a rank mismatch: got (%d,%v) want (99,true)", rank, ok)
	}
	if rank, ok := r2.RankForActor(0x4e52); !ok || rank != 0x32 {
		t.Fatalf("actor 0x4e52 rank mismatch: got (%d,%v) want (50,true)", rank, ok)
	}
	if _, ok := r2.RankForActor(0x1234); ok {
		t.Fatal("unknown actor should not match")
	}

	// Synthetic 3-member and 4-member (144B padded) play-result packets.
	for _, count := range []int{3, 4} {
		bodyLen := 106 + 7*count
		body := make([]byte, bodyLen)
		body[3] = byte(count)
		for i := 0; i < count; i++ {
			off := 4 + i*7
			body[off] = byte(10 + i)
			body[off+6] = byte(80 - i*5)
		}
		body[4+7*count+64] = 80
		paddedLen := ((bodyLen + 4 + 15) / 16) * 16
		pkt := append(append(append([]byte{}, body...), requestDigest(body)...), make([]byte, paddedLen-bodyLen-4)...)
		r, err := DecodePlayResult(pkt)
		if err != nil {
			t.Fatalf("count=%d DecodePlayResult failed: %v", count, err)
		}
		if len(r.Participants) != count {
			t.Fatalf("count=%d participants=%d", count, len(r.Participants))
		}
		if rank, ok := r.RankForActor(uint16(10 + count - 1)); !ok || rank != byte(80-(count-1)*5) {
			t.Fatalf("count=%d last actor rank mismatch: (%d,%v)", count, rank, ok)
		}
		// Conflicting summary rank must be rejected.
		badBody := append([]byte(nil), body...)
		badBody[4+7*count+64] = 1
		badPkt := append(append(append([]byte{}, badBody...), requestDigest(badBody)...), make([]byte, paddedLen-bodyLen-4)...)
		if _, err := DecodePlayResult(badPkt); err == nil {
			t.Fatalf("count=%d accepted conflicting summary rank", count)
		}
	}
}
