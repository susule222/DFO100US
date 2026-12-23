package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestPassMailboxFullSnapshotV224(t *testing.T) {
	first := PassMailboxListEntry{ID: 0x0102030405060708, Template: 10338219, Amount: 2, Label: "Arad Pass", Body: "Reward attached."}
	second := PassMailboxListEntry{ID: 0x1020304050607080, Template: 590704065, Amount: 1, Label: "Blitz Pass", Body: "Check your attachment."}
	p, err := PassMailboxFullList([]PassMailboxListEntry{first, second})
	if err != nil {
		t.Fatal(err)
	}
	r := bytes.NewReader(p)
	read := func(dst any) {
		t.Helper()
		if err := binary.Read(r, binary.LittleEndian, dst); err != nil {
			t.Fatal(err)
		}
	}
	var counted, reset byte
	read(&counted)
	read(&reset)
	if counted != 2 || reset != 0 {
		t.Fatalf("invalid snapshot preamble: %d, %d", counted, reset)
	}
	str := func(max uint32) string {
		t.Helper()
		var n uint32
		read(&n)
		if n == 0 || n >= max || int(n) > r.Len() {
			t.Fatalf("wrong reader string length: %d", n)
		}
		b := make([]byte, n)
		read(b)
		return string(b)
	}
	for _, x := range []PassMailboxListEntry{first, second} {
		var id, receiverID uint64
		var gold, template, amount, warning uint32
		var kind, state byte
		var reserved [11]byte
		var item [177]byte
		read(&id)
		if str(30) != x.Label {
			t.Fatal("wrong attachment label")
		}
		for _, v := range []any{&gold, &template, &kind, &amount, &reserved, &item, &warning, &receiverID, &state} {
			read(v)
		}
		if id != x.ID || receiverID != x.ID || gold != 0 || template != x.Template || amount != x.Amount || warning != 0 || kind != 0 ||
			reserved != [11]byte{} || state != 1 || binary.LittleEndian.Uint16(item[:2]) != 0 ||
			binary.LittleEndian.Uint32(item[2:6]) != x.Template || binary.LittleEndian.Uint32(item[6:10]) != x.Amount {
			t.Fatal("native-sized stackable attachment or row key shifted")
		}
	}
	var overflow, textRows uint16
	read(&overflow)
	read(&textRows)
	if overflow != 0 || textRows != 2 {
		t.Fatalf("wrong overflow or text count: %d %d", overflow, textRows)
	}
	for _, x := range []PassMailboxListEntry{first, second} {
		var id uint64
		var leading, warning, trailing uint32
		var typ uint16
		var state byte
		read(&id)
		read(&leading)
		label, body := str(30), str(513)
		read(&warning)
		read(&typ)
		read(&state)
		read(&trailing)
		if id != x.ID || leading != 0 || label != x.Label || body != x.Body || warning != 0 || typ != 1 || state != 1 || trailing != 0 {
			t.Fatal("supplemental body did not join to the same attachment")
		}
	}
	if r.Len() != 0 || !bytes.Equal(PassMailboxOpenOK(), []byte{1, 0, 0}) {
		t.Fatal("trailing NOTI97 bytes or wrong ACK96 overflow")
	}
	for _, bad := range []PassMailboxListEntry{
		{ID: 4, Template: 1, Amount: 1, Label: "通行证", Body: "Body."},
		{ID: 4, Template: 1, Amount: 1, Label: "Pass", Body: "@1,101@"},
		{ID: 4, Template: 1, Amount: 1, Label: string(bytes.Repeat([]byte{'X'}, 30)), Body: "Body."},
		first,
	} {
		if out, err := PassMailboxFullList([]PassMailboxListEntry{first, bad}); err == nil || out != nil {
			t.Fatal("unsupported source text encoding, limits or duplicate key passed")
		}
	}
}

func TestPassMailboxFitsAllFourPreviewSources(t *testing.T) {
	var rows []PassMailboxListEntry
	for _, fam := range []struct {
		count int
		label string
		body  string
	}{
		{55, "Arad Pass Rewards", "Your Arad Pass level rewards are attached."},
		{80, "Blitz Pass Rewards", "Your Blitz Pass level rewards are attached."},
		{20, "Summer Attendance", "Your Summer Attendance reward is attached."},
		{17, "Welcome Mining", "Your mining reward is attached."},
	} {
		for range fam.count {
			rows = append(rows, PassMailboxListEntry{ID: uint64(len(rows) + 1), Template: 50081863, Amount: 1,
				Label: fam.label, Body: fam.body})
		}
	}
	out, err := PassMailboxFullList(rows)
	if err != nil || len(out) <= 48*1024 || len(out) > 56*1024 || out[0] != 172 || out[1] != 0 {
		t.Fatalf("unexpected full inbox envelope: %d bytes, %v", len(out), err)
	}
	if _, err := PassMailboxFullList(append(rows, PassMailboxListEntry{ID: 173, Template: 50081863, Amount: 1, Label: "Mining", Body: "Reward."})); err == nil {
		t.Fatal("accepted more than the isolated source row bound")
	}
	for i := range 40 {
		rows = append(rows, PassMailboxListEntry{ID: uint64(173 + i), Template: 50051693, Amount: 1500,
			Label: "Wisdom Simulator", Body: "Quest reward attached."})
	}
	rows = append(rows, PassMailboxListEntry{ID: 213, Template: 50081934, Amount: 1, Label: "Arcade Legend Online", Body: "Reward."})
	for i := range rows {
		rows[i].Body = "Reward."
		switch rows[i].Label {
		case "Arad Pass Rewards":
			rows[i].Label = "Arad Pass"
		case "Blitz Pass Rewards":
			rows[i].Label = "Blitz Pass"
		}
	}
	out, err = WisdomPreviewMailboxFullList(rows)
	if err != nil || len(out) > 63*1024 || out[0] != 213 || out[1] != 0 {
		t.Fatalf("six ledgers do not fit one bounded inbox: %d bytes, %v", len(out), err)
	}
	extra := rows[0]
	extra.ID = 214
	if _, err := WisdomPreviewMailboxFullList(append(rows, extra)); err == nil {
		t.Fatal("4165 expanded preview accepted an unbounded row count")
	}
}

func TestMailboxReceiveCMD95AndACK95(t *testing.T) {
	// Exact live capture from events.jsonl: 2 mail IDs padded to 24 bytes.
	raw := []byte{
		0x02, 0x00, 0x00, 0x00,
		0xb4, 0x07, 0x36, 0x8a, 0x19, 0xc5, 0x55, 0x53,
		0xed, 0x4a, 0x52, 0x63, 0x3c, 0x4d, 0xbe, 0x1f,
		0x00, 0x00, 0x00, 0x00,
	}
	ids, err := DecodeMailboxReceive(raw)
	if err != nil {
		t.Fatalf("DecodeMailboxReceive: %v", err)
	}
	if len(ids) != 2 || ids[0] != 6004922391652075444 || ids[1] != 2287350582510504685 {
		t.Fatalf("unexpected decoded IDs: %v", ids)
	}

	ack, err := MailboxReceiveCollected(ids)
	if err != nil {
		t.Fatalf("MailboxReceiveCollected: %v", err)
	}
	if len(ack) != 1+4+2*20 || ack[0] != 1 || binary.LittleEndian.Uint32(ack[1:5]) != 2 {
		t.Fatalf("unexpected ACK 95 frame header: len=%d bytes=%x", len(ack), ack[:5])
	}
	for i, want := range ids {
		off := 5 + i*20
		if gotLetter := binary.LittleEndian.Uint64(ack[off:]); gotLetter != want {
			t.Fatalf("entry %d letterID = %d, want %d", i, gotLetter, want)
		}
		if gotAttach := binary.LittleEndian.Uint64(ack[off+8:]); gotAttach != want {
			t.Fatalf("entry %d attachID = %d, want %d", i, gotAttach, want)
		}
		if gotErr := binary.LittleEndian.Uint32(ack[off+16:]); gotErr != 0 {
			t.Fatalf("entry %d errCode = %d, want 0", i, gotErr)
		}
	}
	if ref := MailboxReceiveRefused(3); !bytes.Equal(ref, []byte{0, 3, 0}) {
		t.Fatalf("unexpected ACK 95 refused bytes: %x", ref)
	}
}

func TestNewMailNotify(t *testing.T) {
	cases := []struct {
		count int
		want  []byte
	}{
		{0, []byte{0x00, 0x00}},
		{-5, []byte{0x00, 0x00}},
		{1, []byte{0x01, 0x00}},
		{42, []byte{0x2a, 0x00}},
		{40000, []byte{0xff, 0x7f}},
	}
	for _, tc := range cases {
		got := NewMailNotify(tc.count)
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("NewMailNotify(%d) = %x, want %x", tc.count, got, tc.want)
		}
	}
}
