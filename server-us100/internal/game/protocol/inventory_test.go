package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestNonzeroGoldNoticeUsesNativeOverheadBranch(t *testing.T) {
	p, e := GoldPickupConfirmed(0x11223344, 3, 31)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(p[6:], nativeInventoryFixture(t, "gold_pickup30")) {
		t.Fatal("gold branch cursor mismatch")
	}
	if _, e = GoldPickupConfirmed(1, 3, 0); e == nil {
		t.Fatal("zero award accepted")
	}
}

func nativeInventoryFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile("testdata/native_" + name + ".json")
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
	return p
}
func TestCurrentInventoryNativeFixtures(t *testing.T) {
	refused, e := PickupRefused(0x11223344)
	wantRefusal := append([]byte{0, 4, 0}, nativeInventoryFixture(t, "pickup_ack_0")...)
	if e != nil || string(refused) != string(wantRefusal) {
		t.Fatal("pickup refusal mismatch", e)
	}
	if len(nativeInventoryFixture(t, "pickup_ack_1")) != 0 {
		t.Fatal("success ACK unexpectedly consumes a body")
	}
	for n := 0; n <= 2; n++ {
		var rows [][CurrentItemRecordSize]byte
		if n > 0 {
			rows = append(rows, OrdinaryItem(0, 0, 123))
		}
		if n > 1 {
			rows = append(rows, OrdinaryItem(65, 3327, 123))
		}
		got, e := InventoryRestore(rows)
		want := nativeInventoryFixture(t, fmt.Sprintf("inventory_restore_%d", n))
		if e != nil || string(got) != string(want) {
			t.Fatalf("native inventory count%d: %v", n, e)
		}
	}
	for _, id := range []uint32{0, 3327} {
		slot := uint16(0)
		if id != 0 {
			slot = 57
		}
		got, e := InventoryUpdate([][CurrentItemRecordSize]byte{OrdinaryItem(slot, id, 123)})
		want := nativeInventoryFixture(t, fmt.Sprintf("item_update_%d", id))
		if e != nil || string(got) != string(want) {
			t.Fatalf("native item update%d: %v", id, e)
		}
	}
	for _, gold := range []bool{false, true} {
		slot := uint16(57)
		n := 0
		if gold {
			slot = 0
			n = 1
		}
		got, e := PickupConfirmed(0x11223344, 3, slot, gold)
		want := append([]byte{0x44, 0x33, 0x22, 0x11, 3, 0}, nativeInventoryFixture(t, fmt.Sprintf("pickup_tail_%d", n))...)
		if e != nil || string(got) != string(want) {
			t.Fatal("pickup native branch mismatch", e)
		}
	}
	p := nativeInventoryFixture(t, "pickup_request")
	r, e := DecodePickup(p)
	if e != nil || r.Object != 0x11223344 || r.ActorX != 500 || r.ActorY != 250 || r.DropX != 500 || r.DropY != 250 {
		t.Fatal(r, e)
	}
	if _, e = DecodePickup(append(p, make([]byte, 32-len(p))...)); e != nil {
		t.Fatal(e)
	}
	if _, e = DecodePickup(p[:20]); e == nil {
		t.Fatal("short pickup accepted")
	}
	p[4] = 1
	if _, e = DecodePickup(p); e == nil {
		t.Fatal("unsupported pickup mode accepted")
	}
}

func TestUS224InventoryOrdinaryCursor(t *testing.T) {
	rows := [][CurrentItemRecordSize]byte{OrdinaryItem(0, 0, 1383), OrdinaryItem(65, 590005784, 1), OrdinaryItem(177, 10165055, 3)}
	for _, restore := range []bool{true, false} {
		header := 3
		f := US224InventoryUpdate
		if restore {
			header = 5
			f = US224InventoryRestore
		}
		p, err := f(rows)
		if err != nil || len(p) != header+3*177 {
			t.Fatalf("ordinary inventory header=%d len=%d: %v", header, len(p), err)
		}
		for i, r := range rows {
			if !bytes.Equal(r[:10], p[header+i*177:header+i*177+10]) {
				t.Fatalf("row %d not client-aligned", i)
			}
		}
		if _, err = f(append(rows, rows[1])); err == nil {
			t.Fatal("duplicate slot")
		}
	}
}

func TestUS224InventoryExpansionProtocol(t *testing.T) {
	rows := [][CurrentItemRecordSize]byte{OrdinaryItem(0, 0, 500)}
	p, err := US224InventoryRestoreWithExpansion(8, rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 5+177 || p[0] != 0 || p[1] != 8 || p[2] != 0 || p[3] != 1 || p[4] != 0 {
		t.Fatalf("unexpected NOTI13 expanded header: %x", p[:5])
	}
	noti := InventoryExpandNoti(16)
	if !bytes.Equal(noti, []byte{12, 0, 16, 0}) {
		t.Fatalf("unexpected NOTI66 subType=12 payload: %x", noti)
	}
	slot, err := DecodeExpandInventory([]byte{70, 0, 0, 0, 0, 0, 0, 0})
	if err != nil || slot != 70 {
		t.Fatalf("DecodeExpandInventory failed: slot=%d err=%v", slot, err)
	}
	if _, err := DecodeExpandInventory([]byte{70, 0, 1, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("accepted nonzero CMD 422 padding")
	}
}

func TestLevelUpTicketProtocol(t *testing.T) {
	// Live US100 capture: CMD 410 slot=74 (0x004a), container=0, 16-byte padded.
	req, err := DecodeLevelUpTicket([]byte{0x4a, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil || req.Slot != 74 || req.Container != 0 {
		t.Fatalf("DecodeLevelUpTicket failed: req=%+v err=%v", req, err)
	}
	if _, err := DecodeLevelUpTicket([]byte{0x4a, 0x00, 0x00, 1, 0, 0, 0, 0}); err == nil {
		t.Fatal("accepted nonzero CMD 410 padding")
	}
	ack := LevelUpTicketSuccess(74, 0, 123456, 150, 2)
	if len(ack) != 16 || ack[0] != 1 || binary.LittleEndian.Uint16(ack[1:3]) != 74 || ack[3] != 0 ||
		binary.LittleEndian.Uint64(ack[4:12]) != 123456 ||
		binary.LittleEndian.Uint16(ack[12:14]) != 150 ||
		binary.LittleEndian.Uint16(ack[14:16]) != 2 {
		t.Fatalf("unexpected ACK 410 success payload: %x", ack)
	}
	ref := LevelUpTicketRefused(3)
	if !bytes.Equal(ref, []byte{0, 3, 0}) {
		t.Fatalf("unexpected ACK 410 refusal payload: %x", ref)
	}
}
