package protocol

import (
	"encoding/binary"
	"fmt"
	"math"
)

const (
	CmdMailboxReceive     uint16 = 95
	CmdMailboxOpen        uint16 = 96
	NotiMailboxList       uint16 = 97
	NotiNewMail           uint16 = 99
	CmdMailboxAttachments uint16 = 134

	// Candidate bound, not a claim about the native postal limit.
	MailboxAttachmentReplayLimit = 64
)

type PassMailboxListEntry struct {
	ID               uint64
	Template, Amount uint32
	Gold             uint32
	Label, Body      string
	ItemRecord       *[CurrentItemRecordSize]byte
}

func mailPreviewASCII(s string, limit int) bool {
	if len(s) == 0 || len(s) >= limit {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e || s[i] == '@' {
			return false
		}
	}
	return true
}

// PassMailboxOpenOK is ACK96's success byte followed by i16 overflow.
// The overflow message at DSTR 0xacdd is NOT a count of visible attachments.
// A preview only sends a full snapshot or refuses it, thus zero overflow.
func PassMailboxOpenOK() []byte { return []byte{1, 0, 0} }

// PassMailboxFullList encodes a complete snapshot for an isolated pass
// mailbox. NOTI97 flag zero resets both native letter vectors, so this
// must not be emitted as an add-on to a mailbox with independent letters.
// Source guards in the adapter restrict these to ordinary, non-creature STKs.
func PassMailboxFullList(rows []PassMailboxListEntry) ([]byte, error) {
	return previewMailboxFullList(rows, 172, 56*1024)
}

// Combined disposable inbox: up to 40 Wisdom attachments and the single
// paired Pixel reward in addition to the original 172. Not a native limit.
func WisdomPreviewMailboxFullList(rows []PassMailboxListEntry) ([]byte, error) {
	return previewMailboxFullList(rows, 213, 63*1024)
}

// UnifiedLiveMailboxFullList encodes a combined live inbox snapshot (up to the
// u8 count ceiling 255) merging legacy event rewards with town auction deliveries.
func UnifiedLiveMailboxFullList(rows []PassMailboxListEntry) ([]byte, error) {
	return previewMailboxFullList(rows, 255, 63*1024)
}

func previewMailboxFullList(rows []PassMailboxListEntry, maxRows, maxBytes int) ([]byte, error) {
	const mailItemSize = 0xb1
	if maxRows > 255 {
		maxRows = 255
	}
	if len(rows) > maxRows {
		return nil, fmt.Errorf("too many pass mailbox entries")
	}
	seen := make(map[uint64]bool, len(rows))
	p := []byte{byte(len(rows)), 0}
	for _, x := range rows {
		validItem := x.Template != 0 && x.Template != ^uint32(0) && x.Amount != 0 && x.Gold == 0
		validGold := x.Template == 0 && x.Amount == 0 && x.Gold != 0
		if x.ID == 0 || x.ID == ^uint64(0) || seen[x.ID] || (!validItem && !validGold) ||
			!mailPreviewASCII(x.Label, 30) || !mailPreviewASCII(x.Body, 513) {
			return nil, fmt.Errorf("invalid ordinary pass mailbox row")
		}
		seen[x.ID] = true
		// 0x143522220: attachment ID, counted label, gold, template,
		// ordinary construction flag, amount, 11 reserved bytes.
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = append(add32(p, uint32(len(x.Label))), x.Label...)
		p = add32(p, x.Gold)
		p = add32(p, x.Template)
		p = append(p, 0)
		p = add32(p, x.Amount)
		p = append(p, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		item := OrdinaryItem(0, x.Template, x.Amount)
		if x.ItemRecord != nil {
			item = *x.ItemRecord
			item[0], item[1] = 0, 0
		}
		p = append(p, item[:mailItemSize]...)
		p = add32(p, 0) // no original-mail warning (0x143FA93D0)
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = append(p, 1) // state read by the attachment popup at 0x143FACB3F
	}
	p = add16(add16(p, 0), uint16(len(rows))) // signed overflow, supplemental text row count
	for _, x := range rows {
		// 0x1435228E0 uses the ID to join this text to the attachment.
		// Type 1 addresses the ordinary inbox, not the alternate vector.
		p = binary.LittleEndian.AppendUint64(p, x.ID)
		p = add32(p, 0)
		p = append(add32(p, uint32(len(x.Label))), x.Label...)
		p = append(add32(p, uint32(len(x.Body))), x.Body...)
		p = add32(p, 0)
		p = add16(p, 1)
		p = append(p, 1)
		p = add32(p, 0)
	}
	if len(p) > maxBytes {
		return nil, fmt.Errorf("pass mailbox snapshot exceeds candidate wire budget")
	}
	return p, nil
}

// DecodeMailboxOpen corresponds to 0x143FB499A, which finishes the command
// without calling a body writer. NOTI97 is a separate response from ACK96.
func DecodeMailboxOpen(p []byte) error {
	if len(p) != 0 {
		return fmt.Errorf("mailbox open requires an empty body")
	}
	return nil
}

// DecodeMailboxAttachments is the 0x143FB3CFD/0x143FACB59 sender: a u32
// count, that many u64 IDs, then one u16 mode. Only the ordinary batch
// mode 0 and the single-open UI mode 2 are enabled in this replay.
func DecodeMailboxAttachments(p []byte) ([]uint64, error) {
	if len(p) < 14 {
		return nil, fmt.Errorf("short mailbox attachment request")
	}
	count := binary.LittleEndian.Uint32(p)
	if count < 1 || count > MailboxAttachmentReplayLimit || !legacyEventSize(p, 6+int(count)*8) {
		return nil, fmt.Errorf("invalid mailbox attachment count or padding")
	}
	mode := binary.LittleEndian.Uint16(p[4+int(count)*8:])
	if !(mode == 0 || (mode == 2 && count == 1)) {
		return nil, fmt.Errorf("unverified mailbox attachment mode")
	}
	ids := make([]uint64, count)
	seen := make(map[uint64]bool, count)
	for i := range ids {
		id := binary.LittleEndian.Uint64(p[4+8*i:])
		if id == 0 || id == ^uint64(0) || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate mailbox ID")
		}
		seen[id], ids[i] = true, id
	}
	return ids, nil
}

// MailboxAttachmentsCollected encodes only the success rows. 0x1434A0060
// reads count, then u64 ID and u16 state. State zero at 0x143FB4B26 clears
// the attachment UI for precisely that ID. Do not call before grant commit.
func MailboxAttachmentsCollected(ids []uint64) ([]byte, error) {
	if len(ids) < 1 || len(ids) > MailboxAttachmentReplayLimit {
		return nil, fmt.Errorf("invalid mailbox attachment reply count")
	}
	p := add32([]byte{1}, uint32(len(ids)))
	seen := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		if id == 0 || id == ^uint64(0) || seen[id] {
			return nil, fmt.Errorf("invalid mailbox attachment reply ID")
		}
		seen[id] = true
		p = binary.LittleEndian.AppendUint64(p, id)
		p = add16(p, 0)
	}
	return p, nil
}

// DecodeMailboxReceive decodes CMD 95 (0x5f, sender 0x143fb4416):
// u32 count, count * u64 mailID (+ Blowfish 8-byte zero padding).
func DecodeMailboxReceive(p []byte) ([]uint64, error) {
	if len(p) < 12 {
		return nil, fmt.Errorf("short mailbox receive request")
	}
	count := binary.LittleEndian.Uint32(p)
	if count < 1 || count > MailboxAttachmentReplayLimit || !legacyEventSize(p, 4+int(count)*8) {
		return nil, fmt.Errorf("invalid mailbox receive count or padding")
	}
	ids := make([]uint64, count)
	seen := make(map[uint64]bool, count)
	for i := range ids {
		id := binary.LittleEndian.Uint64(p[4+8*i:])
		if id == 0 || id == ^uint64(0) || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate mailbox receive ID")
		}
		seen[id], ids[i] = true, id
	}
	return ids, nil
}

// MailboxReceiveCollected encodes ACK 95 success (0x1434b33c0):
// u8 1, u32 count, count * (u64 letterID, u64 attachmentID, u32 resultCode=0).
func MailboxReceiveCollected(ids []uint64) ([]byte, error) {
	if len(ids) < 1 || len(ids) > MailboxAttachmentReplayLimit {
		return nil, fmt.Errorf("invalid mailbox receive reply count")
	}
	p := add32([]byte{1}, uint32(len(ids)))
	seen := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		if id == 0 || id == ^uint64(0) || seen[id] {
			return nil, fmt.Errorf("invalid mailbox receive reply ID")
		}
		seen[id] = true
		p = binary.LittleEndian.AppendUint64(p, id)
		p = binary.LittleEndian.AppendUint64(p, id)
		p = add32(p, 0)
	}
	return p, nil
}

// MailboxReceiveRefused encodes ACK 95 refusal (0x1434b3556): u8 0, u16 errCode.
func MailboxReceiveRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// NewMailNotify encodes NOTI 99 (0x63, handler 0x143522000): a 2-byte
// little-endian signed int16 unread/new mail count.
// Positive values activate the HUD blinking envelope icon (icon 7, hud+0x160=1),
// chat notice (DSTR 0x811), and postal_mgr newMailCount. Zero silently clears
// newMailCount without chat/sound notifications.
func NewMailNotify(count int) []byte {
	if count <= 0 {
		return []byte{0, 0}
	}
	if count > math.MaxInt16 {
		count = math.MaxInt16
	}
	return binary.LittleEndian.AppendUint16(nil, uint16(count))
}
