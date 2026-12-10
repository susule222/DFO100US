package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestCurrentDropRecordsAgainstNativeReader(t *testing.T) {
	b, e := os.ReadFile("testdata/native_drop_items.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Payload  string `json:"payload_hex"`
		Consumed int
		Fields   struct {
			Scene, Template uint32
			Owner           uint16
		} `json:"native_item_fields"`
	}
	if e = json.Unmarshal(b, &cases); e != nil {
		t.Fatal(e)
	}
	if len(cases) != 2 {
		t.Fatal("missing ordinary/gold native rows")
	}
	for i, tc := range cases {
		d := SceneDrop{Object: 12345, Owner: 3, Sentinel: 65535}
		binary.LittleEndian.PutUint16(d.Item[:], 120)
		binary.LittleEndian.PutUint32(d.Item[2:], tc.Fields.Template)
		amount := uint32(34)
		if i == 1 {
			amount = 2
		}
		binary.LittleEndian.PutUint32(d.Item[6:], amount)
		p, e := OrdinarySceneDropRecord(d)
		if e != nil || len(p) != tc.Consumed || hex.EncodeToString(p) != tc.Payload {
			t.Fatal("native drop row mismatch", e)
		}
	}
}

func TestUS224SceneDropRecordAndMultiDropNoti38(t *testing.T) {
	gearItem := OrdinaryItem(15, 37010, 0)
	binary.LittleEndian.PutUint16(gearItem[11:], 45) // durability at +0x0b

	drops := []SceneDrop{
		{Object: 0x1043, Item: OrdinaryItem(13, 0, 380), Sentinel: 65535, Owner: 10},
		{Object: 0x1044, Item: OrdinaryItem(14, 6012, 1), Sentinel: 65535, Owner: 10},
		{Object: 0x1045, Item: gearItem, Sentinel: 65535, Owner: 10},
	}

	pkt, err := MonsterDeathDrops(0x103e, drops)
	if err != nil {
		t.Fatalf("MonsterDeathDrops failed: %v", err)
	}
	wantLen := 4 + 3*US224SceneDropRecordSize + 4
	if wantLen != 563 || len(pkt) != wantLen {
		t.Fatalf("NOTI 38 len = %d, want %d", len(pkt), wantLen)
	}
	if entity := binary.LittleEndian.Uint16(pkt[0:2]); entity != 0x103e {
		t.Fatalf("entity = %#x, want 0x103e", entity)
	}
	if count := binary.LittleEndian.Uint16(pkt[2:4]); count != 3 {
		t.Fatalf("count = %d, want 3", count)
	}

	// Simulate exact DFO.exe NOTI 38 (0x1434e68b0) cursor:
	//   u32 Object, 0xb1 (177) byte item block, u16 Sentinel, u16 Owner.
	off := 4
	wantObjects := []uint32{0x1043, 0x1044, 0x1045}
	wantTemplates := []uint32{0, 6012, 37010}
	wantAmounts := []uint32{380, 1, 0}
	for i := 0; i < 3; i++ {
		obj := binary.LittleEndian.Uint32(pkt[off : off+4])
		item := pkt[off+4 : off+4+US224ItemRecordSize]
		sentinel := binary.LittleEndian.Uint16(pkt[off+4+US224ItemRecordSize : off+4+US224ItemRecordSize+2])
		owner := binary.LittleEndian.Uint16(pkt[off+4+US224ItemRecordSize+2 : off+US224SceneDropRecordSize])
		off += US224SceneDropRecordSize

		tmpl := binary.LittleEndian.Uint32(item[2:6])
		amt := binary.LittleEndian.Uint32(item[6:10])
		dur := binary.LittleEndian.Uint16(item[11:13])
		if obj != wantObjects[i] || tmpl != wantTemplates[i] || amt != wantAmounts[i] || sentinel != 65535 || owner != 10 {
			t.Fatalf("drop[%d] decoded obj=%#x tmpl=%d amt=%d sentinel=%#x owner=%d", i, obj, tmpl, amt, sentinel, owner)
		}
		if i == 2 && dur != 45 {
			t.Fatalf("drop[2] durability = %d, want 45", dur)
		}
	}
	if !bytes.Equal(pkt[off:], []byte{0, 0, 255, 0}) {
		t.Fatalf("trailer = %x, want 0000ff00", pkt[off:])
	}

	// Non-zero bytes beyond US224ItemRecordSize must be rejected.
	bad := SceneDrop{Object: 1, Item: OrdinaryItem(1, 0, 100), Sentinel: 65535, Owner: 10}
	bad.Item[US224ItemRecordSize] = 1
	if _, err := US224SceneDropRecord(bad); err == nil {
		t.Fatalf("expected error for non-zero bytes beyond US224ItemRecordSize")
	}
}
