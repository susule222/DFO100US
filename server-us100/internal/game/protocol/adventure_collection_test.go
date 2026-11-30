package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestAdventureCollectionNativeRecordLayouts(t *testing.T) {
	e := AdventureCollectionEntry{Job: 0, GrowType: 5, Level: 32, CharID: 48, Name: "BladeOne", Awakening: 2, Expertise: 7}
	candidate := AdventureCollectionQueryAck(1, []AdventureCollectionEntry{e})
	if len(candidate) != 56 || !bytes.Equal(candidate[:4], []byte{1, 1, 1, 1}) {
		t.Fatalf("candidate header/layout = %x", candidate)
	}
	row := candidate[4:]
	if binary.LittleEndian.Uint32(row[4:]) != 7 ||
		binary.LittleEndian.Uint32(row[8:]) != 32 ||
		binary.LittleEndian.Uint32(row[12:]) != 48 ||
		!bytes.HasPrefix(row[20:], []byte("BladeOne\x00")) {
		t.Fatalf("candidate row = %x", row)
	}

	overview := EncodeAdventurerInfoBlob(AdventureOverview{Collection: []AdventureCollectionEntry{e}, CollectionServer: 1})
	representative := overview[0x48 : 0x48+52]
	if representative[0] != 0 || representative[1] != 5 ||
		binary.LittleEndian.Uint32(representative[4:]) != 7 ||
		binary.LittleEndian.Uint32(representative[8:]) != 48 ||
		!bytes.HasPrefix(representative[12:], []byte("BladeOne\x00")) ||
		representative[42] != 1 ||
		binary.LittleEndian.Uint16(representative[44:]) != 2 ||
		binary.LittleEndian.Uint32(representative[48:]) != 32 {
		t.Fatalf("representative row = %x", representative)
	}
	updated := AdventureCollectionUpdateAck([3]byte{27, 0, 1}, e, 1)
	if !bytes.Equal(updated[:12], []byte{1, 3, 0, 0, 0, 27, 0, 1, 52, 0, 0, 0}) || !bytes.Equal(updated[12:], representative) {
		t.Fatalf("ACK 1469 = %x", updated)
	}
	if p := AdventureCollectionQueryAck(7, nil); !bytes.Equal(p, []byte{1, 0}) {
		t.Fatalf("empty ACK 1468 = %x", p)
	}
}

func TestAdventureCollectionNativeRequestLayouts(t *testing.T) {
	req := make([]byte, 16)
	got, err := DecodeAdventureCollectionQuery(req) // captured old 0,0 payload
	if err != nil || got != (AdventureCollectionClass{}) {
		t.Fatalf("old query = %+v %v", got, err)
	}
	req[1] = 0x25
	got, err = DecodeAdventureCollectionQuery(req)
	want := AdventureCollectionClass{Job: 0, Grow: 5}
	if err != nil || got != want {
		t.Fatalf("packed query = %+v %v", got, err)
	}
	if got, err := DecodeAdventureCollectionClear(req); err != nil || got != want {
		t.Fatalf("packed clear = %+v %v", got, err)
	}
	p := []byte{7, 48, 0, 0, 0, 0, 0x25, 0}
	sel, err := DecodeAdventureCollectionUpdate(p)
	if err != nil || sel != (AdventureCollectionSelection{ServerID: 7, CharID: 48, Class: want}) {
		t.Fatalf("packed selection = %+v %v", sel, err)
	}
	for _, bad := range [][]byte{p[:6], {0, 48, 0, 0, 0, 0, 0x25}, {7, 48, 0, 0, 0, 0, 5}, {7, 48, 0, 0, 0, 0, 0x25, 1}} {
		if _, err := DecodeAdventureCollectionUpdate(bad); err == nil {
			t.Fatalf("accepted invalid selection %x", bad)
		}
	}
}
