package protocol

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func TestEncodeLiveMailboxListVariantsAndOverflow(t *testing.T) {
	entries := []LiveMailboxEntry{
		{
			ID:         101,
			Label:      "系统管理员",
			Body:       "纯文本测试内容",
			State:      2,
			MailType:   2,
			RemainDays: 29,
		},
		{
			ID:         102,
			Gold:       50000,
			Label:      "Auction",
			Body:       "拍卖行金币到账",
			State:      1,
			RemainDays: 15,
		},
		{
			ID:         103,
			Template:   3037,
			Amount:     5,
			Gold:       1234,
			Label:      "玩家甲",
			Body:       "附件和金币混发测试",
			State:      1,
			RemainDays: 30,
		},
		{
			ID:         104,
			Template:   50000001,
			Amount:     1,
			Label:      "宠物测试",
			Body:       "附带宠物",
			IsCreature: true,
			State:      1,
			RemainDays: 10,
		},
	}

	payload, ov, err := EncodeLiveMailboxList(entries)
	if err != nil {
		t.Fatalf("EncodeLiveMailboxList failed: %v", err)
	}
	if ov != 0 {
		t.Fatalf("overflow = %d, want 0", ov)
	}
	// Attachment section should only hold 3 items (ID 101 is pure text).
	if payload[0] != 3 || payload[1] != 0 {
		t.Fatalf("header = (%d, %d), want (3, 0)", payload[0], payload[1])
	}

	// Verify wire parsing matches 0x1435221c0 exactly including creature 6B field.
	off := 2
	for i := 0; i < 3; i++ {
		id := binary.LittleEndian.Uint64(payload[off : off+8])
		off += 8
		ln := int(binary.LittleEndian.Uint32(payload[off : off+4]))
		off += 4 + ln
		gold := binary.LittleEndian.Uint32(payload[off : off+4])
		tmpl := binary.LittleEndian.Uint32(payload[off+4 : off+8])
		amt := binary.LittleEndian.Uint32(payload[off+9 : off+13])
		off += 13 + 11
		if id == 104 {
			// Creature 6B extension: u32(0), u8(0), u8(0)
			if payload[off+5] != 0 {
				t.Fatalf("creature extra flag should be 0")
			}
			off += 6
		}
		if id == 102 && gold != 50000 {
			t.Fatalf("ID 102 gold = %d, want 50000", gold)
		}
		if id == 103 && (tmpl != 3037 || amt != 5 || gold != 1234) {
			t.Fatalf("ID 103 mismatch: tmpl=%d amt=%d gold=%d", tmpl, amt, gold)
		}
		off += 0xb1 // mail item record size
		off += 4    // warning
		id2 := binary.LittleEndian.Uint64(payload[off : off+8])
		if id2 != id {
			t.Fatalf("ID echo mismatch: %d vs %d", id2, id)
		}
		off += 9 // id + state
	}
	gotOv := int16(binary.LittleEndian.Uint16(payload[off : off+2]))
	textCount := binary.LittleEndian.Uint16(payload[off+2 : off+4])
	off += 4
	if gotOv != 0 || textCount != 4 {
		t.Fatalf("text header = (ov=%d, count=%d), want (0, 4)", gotOv, textCount)
	}
	var seenRead bool
	for i := 0; i < int(textCount); i++ {
		id := binary.LittleEndian.Uint64(payload[off : off+8])
		off += 12 // id + u32(0)
		ln := int(binary.LittleEndian.Uint32(payload[off : off+4]))
		off += 4 + ln
		bn := int(binary.LittleEndian.Uint32(payload[off : off+4]))
		off += 4 + bn
		days := binary.LittleEndian.Uint32(payload[off : off+4])
		mtype := binary.LittleEndian.Uint16(payload[off+4 : off+6])
		state := payload[off+6]
		off += 11
		if id == 101 {
			if days != 29 || mtype != 2 || state != 2 {
				t.Fatalf("ID 101 text meta = (days=%d type=%d state=%d)", days, mtype, state)
			}
			seenRead = true
		}
	}
	if !seenRead || off != len(payload) {
		t.Fatalf("parse mismatch: seenRead=%v off=%d len=%d", seenRead, off, len(payload))
	}

	// Test overflow truncation with 270 entries.
	many := make([]LiveMailboxEntry, 270)
	for i := range many {
		many[i] = LiveMailboxEntry{
			ID:         uint64(1000 + i),
			Gold:       100,
			Label:      fmt.Sprintf("Sender%d", i),
			Body:       "Overflow test body content.",
			RemainDays: 15,
		}
	}
	bigPayload, bigOv, err := EncodeLiveMailboxList(many)
	if err != nil {
		t.Fatalf("overflow EncodeLiveMailboxList failed: %v", err)
	}
	if bigOv <= 0 || len(bigPayload) > MailMaxListBytes {
		t.Fatalf("expected positive overflow and bounded size, got ov=%d bytes=%d", bigOv, len(bigPayload))
	}
	if !bytes.Equal(MailboxOpenOK(bigOv), add16([]byte{1}, uint16(bigOv))) {
		t.Fatalf("MailboxOpenOK mismatch for overflow %d", bigOv)
	}
}

func TestDecodeMailboxStateChangeModes(t *testing.T) {
	for _, mode := range []uint16{MailStateDelete, MailStateRead, MailStateReturn} {
		req := make([]byte, 16)
		binary.LittleEndian.PutUint32(req[0:4], 1)
		binary.LittleEndian.PutUint64(req[4:12], 0x4000000000000001)
		binary.LittleEndian.PutUint16(req[12:14], mode)
		ids, gotMode, err := DecodeMailboxStateChange(req)
		if err != nil || gotMode != mode || len(ids) != 1 || ids[0] != 0x4000000000000001 {
			t.Fatalf("mode %d failed: ids=%v gotMode=%d err=%v", mode, ids, gotMode, err)
		}
		ack, err := MailboxStateChanged(ids, mode)
		if err != nil || len(ack) != 15 || ack[0] != 1 || binary.LittleEndian.Uint16(ack[13:15]) != mode {
			t.Fatalf("MailboxStateChanged mode %d failed: %x err=%v", mode, ack, err)
		}
	}
	// Unsupported mode must fail.
	bad := make([]byte, 16)
	binary.LittleEndian.PutUint32(bad[0:4], 1)
	binary.LittleEndian.PutUint64(bad[4:12], 123)
	binary.LittleEndian.PutUint16(bad[12:14], 9)
	if _, _, err := DecodeMailboxStateChange(bad); err == nil {
		t.Fatalf("expected mode 9 to fail")
	}
}

func TestDecodeMailSendSingleAndMulti(t *testing.T) {
	buildStr := func(b []byte, s string) []byte {
		b = add32(b, uint32(len(s)))
		return append(b, s...)
	}

	// CMD 94: single attachment
	p94 := buildStr(nil, "Alice")
	p94 = add32(p94, 5000)
	p94 = append(p94, 0)       // space
	p94 = add16(p94, 121)      // slot
	p94 = add32(p94, 3037)     // itemID
	p94 = add32(p94, 10)       // count
	p94 = buildStr(p94, "你好!") // UTF-8 Chinese body
	p94 = add32(p94, 0)
	p94 = append(p94, 1)
	p94 = append(p94, 0, 0, 0) // Blowfish padding
	req94, err := DecodeMailSend(CmdMailSendSingle, p94)
	if err != nil {
		t.Fatalf("DecodeMailSend 94 failed: %v", err)
	}
	if req94.Recipient != "Alice" || req94.Gold != 5000 || len(req94.Attachments) != 1 || req94.Attachments[0].ItemID != 3037 || req94.Body != "你好!" {
		t.Fatalf("unexpected req94: %+v", req94)
	}

	// CMD 315: 2 attachments
	p315 := buildStr(nil, "Bob")
	p315 = add32(p315, 0)
	p315 = append(p315, 2)
	p315 = append(p315, 0)
	p315 = add16(p315, 65)
	p315 = add32(p315, 3037)
	p315 = add32(p315, 3)
	p315 = append(p315, 0)
	p315 = add16(p315, 66)
	p315 = add32(p315, 3036)
	p315 = add32(p315, 4)
	p315 = buildStr(p315, "Multi")
	p315 = add32(p315, 0)
	p315 = append(p315, 1)
	req315, err := DecodeMailSend(CmdMailSendMulti, p315)
	if err != nil {
		t.Fatalf("DecodeMailSend 315 failed: %v", err)
	}
	if req315.Recipient != "Bob" || len(req315.Attachments) != 2 || req315.Attachments[1].Slot != 66 || req315.Body != "Multi" {
		t.Fatalf("unexpected req315: %+v", req315)
	}
}
