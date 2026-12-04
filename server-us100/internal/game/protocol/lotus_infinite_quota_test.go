package protocol

import "testing"

func TestLotusInfiniteQuotaTouchesOnlyVerifiedNativeField(t *testing.T) {
	var sides [6]byte
	sides[0] = 1
	var marks [6][2]bool
	marks[0][1] = true
	p, err := LotusProgress(2, 1, sides, marks)
	if err != nil {
		t.Fatal(err)
	}
	got, err := LotusProgressWithInfiniteQuota(p, 50)
	if err != nil {
		t.Fatal(err)
	}
	for i, b := range p {
		if i == 26 {
			b = 50
		}
		if got[i] != b {
			t.Fatalf("byte %d = %d, expected %d", i, got[i], b)
		}
	}
	if _, err = LotusProgressWithInfiniteQuota(got, 10); err == nil {
		t.Fatal("overwrote an existing infinite status projection")
	}
	if _, err = LotusProgressWithInfiniteQuota(p, 51); err == nil {
		t.Fatal("accepted a quota outside the source")
	}
}
