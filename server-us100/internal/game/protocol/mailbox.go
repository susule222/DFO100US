package protocol

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// Verified US100 postal command/notification constants (DFO_unpacked.exe):
//   - CMD 94  (0x5e): send mail (single/no attachment), ACK handler 0x1434b35d0
//   - CMD 95  (0x5f): receive/collect attachments & gold, ACK handler 0x1434b33c0
//   - CMD 96  (0x60): open mailbox, ACK handler 0x1434b3590 (separate NOTI 97)
//   - NOTI 97 (0x61): full/incremental mailbox list, handler 0x1435221c0
//   - NOTI 99 (0x63): new mail count i16LE, handler 0x143522000
//   - CMD 134 (0x86): change mail state (0=delete, 2=mark read, 3=return), ACK 0x1434a0060
//   - CMD 315 (0x13b): send mail (multi-attachment), ACK handler 0x1434b35d0
const (
	CmdMailSendSingle     uint16 = 94
	CmdMailboxStateChange uint16 = 134
	CmdMailSendMulti      uint16 = 315

	MailStateDelete uint16 = 0
	MailStateRead   uint16 = 2
	MailStateReturn uint16 = 3

	// Verified error codes from 0x143fb2b00 (ACK 95) and 0x143fb2cb0 (ACK 94/315).
	MailErrGeneric           uint16 = 4
	MailErrRecipientNotFound uint16 = 7
	MailErrGoldLimit         uint16 = 10
	MailErrSelfSend          uint16 = 14
	MailErrInvalidItem       uint16 = 17
	MailErrNotFound          uint16 = 19
	MailErrBagFull           uint16 = 21

	MailMaxListRows  = 255
	MailMaxListBytes = 63 * 1024
)

// LiveMailboxEntry describes one letter rendered into NOTI 97 (0x61).
// Entries with Template == 0 && Gold == 0 are emitted as pure-text letters
// (present in the text section only, omitted from the attachment loop).
type LiveMailboxEntry struct {
	ID         uint64
	Template   uint32
	Amount     uint32
	Gold       uint32
	Label      string
	Body       string
	State      byte   // 1 = unread, 2 = read (defaults to 1)
	MailType   uint16 // 1 = normal/player, 2 = system (defaults to 1)
	RemainDays uint32
	IsCreature bool
	ItemRecord *[CurrentItemRecordSize]byte
}

func sanitizeMailWireString(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if r == utf8.RuneError {
			continue
		}
		if r == 0 || r == '@' {
			continue
		}
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			continue
		}
		rl := utf8.RuneLen(r)
		if rl < 0 || b.Len()+rl > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func encodeLiveMailboxSubset(rows []LiveMailboxEntry, overflow int16) []byte {
	const mailItemSize = 0xb1
	attCount := 0
	for _, x := range rows {
		if x.Template != 0 || x.Gold != 0 {
			attCount++
		}
	}
	p := make([]byte, 0, 6+attCount*230+len(rows)*64)
	p = append(p, byte(attCount), 0) // flag=0 resets both native letter vectors
	for _, x := range rows {
		if x.Template == 0 && x.Gold == 0 {
			continue
		}
		label := sanitizeMailWireString(x.Label, 29)
		if label == "" {
			label = "Mail"
		}
		state := x.State
		if state != 2 {
			state = 1
		}
		amount := x.Amount
		if x.Template != 0 && amount == 0 {
			amount = 1
		}
		// 0x143522220: attachment ID, counted label, gold, template,
		// ordinary construction flag, amount, 11 reserved bytes.
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = append(add32(p, uint32(len(label))), label...)
		p = add32(p, x.Gold)
		p = add32(p, x.Template)
		p = append(p, 0)
		p = add32(p, amount)
		p = append(p, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		// 0x1435222d5..0x143522335: creature items (type 0x1a) read u32 + u8 + u8;
		// when the trailing flag is 0, no extra 12 bytes follow.
		if x.IsCreature {
			p = add32(p, 0)
			p = append(p, 0, 0)
		}
		item := OrdinaryItem(0, x.Template, amount)
		if x.ItemRecord != nil {
			item = *x.ItemRecord
			item[0], item[1] = 0, 0
		}
		p = append(p, item[:mailItemSize]...)
		p = add32(p, 0) // no original-mail warning (0x143FA93D0)
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = append(p, state)
	}
	p = add16(add16(p, uint16(overflow)), uint16(len(rows)))
	for _, x := range rows {
		label := sanitizeMailWireString(x.Label, 29)
		if label == "" {
			label = "Mail"
		}
		body := sanitizeMailWireString(x.Body, 512)
		if body == "" {
			body = " "
		}
		state := x.State
		if state != 2 {
			state = 1
		}
		mailType := x.MailType
		if mailType == 0 {
			mailType = 1
		}
		// 0x1435228e0: id, u32(0), str label, str body, u32 remainDays, u16 type, u8 state, u32(0)
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = add32(p, 0)
		p = append(add32(p, uint32(len(label))), label...)
		p = append(add32(p, uint32(len(body))), body...)
		p = add32(p, x.RemainDays)
		p = add16(p, mailType)
		p = append(p, state)
		p = add32(p, 0)
	}
	return p
}

// EncodeLiveMailboxList encodes a unified live NOTI 97 snapshot.
// Never fails due to large inbox size: truncates at MailMaxListRows / MailMaxListBytes
// and reports the omitted count in the signed i16 overflow return value.
func EncodeLiveMailboxList(rows []LiveMailboxEntry) ([]byte, int16, error) {
	valid := make([]LiveMailboxEntry, 0, min(len(rows), MailMaxListRows))
	seen := make(map[uint64]bool, len(rows))
	for _, x := range rows {
		if x.ID == 0 || x.ID == ^uint64(0) || seen[x.ID] {
			continue
		}
		seen[x.ID] = true
		valid = append(valid, x)
	}
	total := len(valid)
	limit := min(total, MailMaxListRows)
	for limit >= 0 {
		ov := total - limit
		if ov > math.MaxInt16 {
			ov = math.MaxInt16
		}
		payload := encodeLiveMailboxSubset(valid[:limit], int16(ov))
		if len(payload) <= MailMaxListBytes || limit == 0 {
			return payload, int16(ov), nil
		}
		// Step down cleanly until within wire budget.
		if limit > 32 {
			drop := (len(payload) - MailMaxListBytes) / 256
			if drop < 1 {
				drop = 1
			}
			if drop > limit {
				drop = limit
			}
			limit -= drop
		} else {
			limit--
		}
	}
	return encodeLiveMailboxSubset(nil, 0), 0, nil
}

// MailboxOpenOK encodes ACK 96 (0x1434b3590): u8(1) + i16LE overflow.
func MailboxOpenOK(overflow int16) []byte {
	return add16([]byte{1}, uint16(overflow))
}

// MailboxOpenRefused encodes ACK 96 refusal: u8(0) + u16LE errCode.
func MailboxOpenRefused(code uint16) []byte {
	return Refusal(code)
}

// DecodeMailboxStateChange decodes CMD 134 (0x86, senders 0x143fb3cfd / 0x143facb59):
// u32 count, count * u64 mailID, u16 mode (0=delete, 2=mark read, 3=return).
func DecodeMailboxStateChange(p []byte) ([]uint64, uint16, error) {
	if len(p) < 14 {
		return nil, 0, fmt.Errorf("short mailbox state change request")
	}
	count := binary.LittleEndian.Uint32(p)
	if count < 1 || count > MailboxAttachmentReplayLimit || !legacyEventSize(p, 6+int(count)*8) {
		return nil, 0, fmt.Errorf("invalid mailbox state change count or padding")
	}
	mode := binary.LittleEndian.Uint16(p[4+int(count)*8:])
	switch mode {
	case MailStateDelete, MailStateRead, MailStateReturn:
	default:
		return nil, 0, fmt.Errorf("unsupported mailbox state change mode: %d", mode)
	}
	ids := make([]uint64, count)
	seen := make(map[uint64]bool, count)
	for i := range ids {
		id := binary.LittleEndian.Uint64(p[4+8*i:])
		if id == 0 || id == ^uint64(0) || seen[id] {
			return nil, 0, fmt.Errorf("invalid or duplicate mailbox ID")
		}
		seen[id], ids[i] = true, id
	}
	return ids, mode, nil
}

// MailboxStateChanged encodes ACK 134 (0x1434a0060):
// u8(1), u32 count, count * (u64 id, u16 state).
func MailboxStateChanged(ids []uint64, state uint16) ([]byte, error) {
	if len(ids) < 1 || len(ids) > MailboxAttachmentReplayLimit {
		return nil, fmt.Errorf("invalid mailbox state change reply count")
	}
	p := add32([]byte{1}, uint32(len(ids)))
	seen := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		if id == 0 || id == ^uint64(0) || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate mailbox state change reply ID")
		}
		seen[id] = true
		p = binary.LittleEndian.AppendUint64(p, id)
		p = add16(p, state)
	}
	return p, nil
}

// MailboxStateChangeRefused encodes ACK 134 refusal: u8(0) + u16LE errCode.
func MailboxStateChangeRefused(code uint16) []byte {
	return Refusal(code)
}

type MailSendAttachment struct {
	Space  byte
	Slot   uint16
	ItemID uint32
	Count  uint32
}

type MailSendRequest struct {
	Recipient   string
	Gold        uint32
	Attachments []MailSendAttachment
	Body        string
	Extra       uint32
	Flag        byte
}

// DecodeMailSend decodes CMD 94 (0x5e) and CMD 315 (0x13b) verified at 0x143fa453e..0x143fa464b:
//   - str recipient
//   - u32 gold
//   - CMD 315: u8 count + count * (u8 space, u16 slot, u32 itemID, u32 count)
//   - CMD 94:  1 * (u8 space, u16 slot, u32 itemID, u32 count)
//   - str body
//   - u32 extra
//   - u8 flag
//   - optional Blowfish zero padding (<= 8 bytes)
func DecodeMailSend(cmd uint16, p []byte) (MailSendRequest, error) {
	if cmd != CmdMailSendSingle && cmd != CmdMailSendMulti {
		return MailSendRequest{}, fmt.Errorf("unsupported mail send command %d", cmd)
	}
	readStr := func(off, maxLen int) (string, int, error) {
		if off+4 > len(p) {
			return "", 0, fmt.Errorf("truncated mail string length at %d", off)
		}
		n := int(binary.LittleEndian.Uint32(p[off : off+4]))
		off += 4
		if n < 0 || n > maxLen || off+n > len(p) {
			return "", 0, fmt.Errorf("invalid mail string length %d at %d", n, off)
		}
		return string(p[off : off+n]), off + n, nil
	}
	off := 0
	recipient, off, err := readStr(off, 64)
	if err != nil {
		return MailSendRequest{}, fmt.Errorf("mail recipient: %w", err)
	}
	if off+4 > len(p) {
		return MailSendRequest{}, fmt.Errorf("truncated mail gold")
	}
	gold := binary.LittleEndian.Uint32(p[off : off+4])
	off += 4

	var count int
	if cmd == CmdMailSendMulti {
		if off+1 > len(p) {
			return MailSendRequest{}, fmt.Errorf("truncated mail attachment count")
		}
		count = int(p[off])
		off++
		if count > 10 {
			return MailSendRequest{}, fmt.Errorf("too many mail attachments: %d", count)
		}
	} else {
		count = 1
	}

	var atts []MailSendAttachment
	for i := 0; i < count; i++ {
		if off+11 > len(p) {
			return MailSendRequest{}, fmt.Errorf("truncated mail attachment %d", i)
		}
		att := MailSendAttachment{
			Space:  p[off],
			Slot:   binary.LittleEndian.Uint16(p[off+1 : off+3]),
			ItemID: binary.LittleEndian.Uint32(p[off+3 : off+7]),
			Count:  binary.LittleEndian.Uint32(p[off+7 : off+11]),
		}
		off += 11
		if att.ItemID != 0 || att.Count != 0 {
			if att.ItemID == 0 || att.Count == 0 {
				return MailSendRequest{}, fmt.Errorf("invalid mail attachment %d: item=%d count=%d", i, att.ItemID, att.Count)
			}
			atts = append(atts, att)
		}
	}

	body, off, err := readStr(off, 512)
	if err != nil {
		return MailSendRequest{}, fmt.Errorf("mail body: %w", err)
	}
	if off+5 > len(p) {
		return MailSendRequest{}, fmt.Errorf("truncated mail footer")
	}
	extra := binary.LittleEndian.Uint32(p[off : off+4])
	flag := p[off+4]
	off += 5

	rem := len(p) - off
	if rem > 8 {
		return MailSendRequest{}, fmt.Errorf("unexpected trailing mail send bytes: %d", rem)
	}
	for _, b := range p[off:] {
		if b != 0 {
			return MailSendRequest{}, fmt.Errorf("non-zero padding byte in mail send request")
		}
	}

	return MailSendRequest{
		Recipient:   recipient,
		Gold:        gold,
		Attachments: atts,
		Body:        body,
		Extra:       extra,
		Flag:        flag,
	}, nil
}

// MailSendSuccess encodes ACK 94/315 success (0x1434b35d0): u8(1).
func MailSendSuccess() []byte { return []byte{1} }

// MailSendRefused encodes ACK 94/315 refusal (0x1434b35d0 -> 0x143fb2cb0): u8(0) + u16LE errCode.
func MailSendRefused(code uint16) []byte { return Refusal(code) }
