package protocol

import (
	"encoding/binary"
	"fmt"
	"unicode/utf8"
)

// AdventureCollectionEntry is the shared semantic model, not a wire struct.
// The overview (NOTI 1331/ACK 1395, also reused by ACK 1469) and the candidate
// list (ACK 1468) have different 52-byte records.
type AdventureCollectionEntry struct {
	Job       int8
	GrowType  int8
	Level     uint32
	CharID    uint32
	Name      string
	Awakening byte
	Expertise uint32
}

func copyCollectionName(dst []byte, name string) {
	// Leave a NUL for the native strlen at 0x141fa10c3 / 0x141cd0250.
	if len(name) >= len(dst) {
		name = name[:len(dst)-1]
	}
	for !utf8.ValidString(name) {
		name = name[:len(name)-1]
	}
	copy(dst, name)
}

// 0x141fa0fe0 and 0x141cc9f45: the card's rank, server, awakening
// (second grow), and character level are separate fields. The detail card at
// 0x141cc6694 uses the last DWORD for "Lv.%d %s", not for the class index.
func encodeAdventureCollectionRepresentative(e AdventureCollectionEntry, serverID byte) [AdventureCollectionSlotSize]byte {
	var b [AdventureCollectionSlotSize]byte
	b[0], b[1] = byte(e.Job), byte(e.GrowType)
	binary.LittleEndian.PutUint32(b[0x04:], e.Expertise)
	binary.LittleEndian.PutUint32(b[0x08:], e.CharID)
	copyCollectionName(b[0x0c:0x2a], e.Name)
	b[0x2a] = serverID
	binary.LittleEndian.PutUint16(b[0x2c:], uint16(e.Awakening))
	binary.LittleEndian.PutUint32(b[0x30:], e.Level)
	return b
}

// ACK 1468 (0x141fa2ab4) prefixes every group with the server ID and number
// of rows. It adds a DWORD for that server ID in memory before each raw row.
// UI 0x141cd02ba/0x141cbcaec/0x141cd0253 read level/ID/name from that
// expanded row at +0x0c/+0x10/+0x18 respectively (wire offsets minus four).
func AdventureCollectionQueryAck(serverID byte, entries []AdventureCollectionEntry) []byte {
	if len(entries) == 0 {
		return []byte{1, 0}
	}
	if len(entries) > 255 {
		entries = entries[:255]
	}
	p := make([]byte, 0, 4+len(entries)*AdventureCollectionSlotSize)
	p = append(p, 1, 1, serverID, byte(len(entries)))
	for _, e := range entries {
		var row [AdventureCollectionSlotSize]byte
		binary.LittleEndian.PutUint32(row[0x04:], e.Expertise)
		binary.LittleEndian.PutUint32(row[0x08:], e.Level)
		binary.LittleEndian.PutUint32(row[0x0c:], e.CharID)
		copyCollectionName(row[0x14:0x32], e.Name)
		p = append(p, row[:]...)
	}
	return p
}

// ACK 1469 (0x141fa4360): success plus a length-prefixed 3-byte marker
// and a length-prefixed representative record, not the candidate format.
func AdventureCollectionUpdateAck(marker [3]byte, entry AdventureCollectionEntry, serverID byte) []byte {
	slot := encodeAdventureCollectionRepresentative(entry, serverID)
	p := add32([]byte{1}, uint32(len(marker)))
	p = append(p, marker[:]...)
	return append(add32(p, uint32(len(slot))), slot[:]...)
}

type AdventureCollectionClass struct {
	Job, Grow byte
}

type AdventureCollectionSelection struct {
	Class    AdventureCollectionClass
	ServerID byte
	CharID   uint32
}

func collectionRequestTail(p []byte, n int) error {
	if len(p) != n && len(p) != 8 && len(p) != 16 {
		return fmt.Errorf("invalid character collection payload length %d", len(p))
	}
	return padding(p[n:], 16)
}

func decodeCollectionClass(job, packed byte) (AdventureCollectionClass, error) {
	c := AdventureCollectionClass{Job: job, Grow: packed & 0xf}
	if job > 15 || c.Grow > 5 || packed&0x80 != 0 {
		return AdventureCollectionClass{}, fmt.Errorf("unsupported character collection job/grow %d/%d", job, packed)
	}
	return c, nil
}

// CMD 1468, sender 0x141fade50: job and a packed grow/mode byte; the low
// nibble is the grow, and the request mode occupies bits 4..6.
func DecodeAdventureCollectionQuery(p []byte) (AdventureCollectionClass, error) {
	if err := collectionRequestTail(p, 2); err != nil {
		return AdventureCollectionClass{}, err
	}
	return decodeCollectionClass(p[0], p[1])
}

// CMD 1469, sender 0x141fadff0/0x141cbcbc0: server, character ID, job,
// then grow packed with constant mode 2. The clicked row index is not sent.
func DecodeAdventureCollectionUpdate(p []byte) (AdventureCollectionSelection, error) {
	if err := collectionRequestTail(p, 7); err != nil {
		return AdventureCollectionSelection{}, err
	}
	c, err := decodeCollectionClass(p[5], p[6])
	id := binary.LittleEndian.Uint32(p[1:5])
	if err != nil || p[0] == 0 || id == 0 || p[6]>>4 != 2 {
		return AdventureCollectionSelection{}, fmt.Errorf("invalid character collection selection")
	}
	return AdventureCollectionSelection{Class: c, ServerID: p[0], CharID: id}, nil
}

// CMD 1470 uses the same packed class with the native constant mode 2.
func DecodeAdventureCollectionClear(p []byte) (AdventureCollectionClass, error) {
	if err := collectionRequestTail(p, 2); err != nil {
		return AdventureCollectionClass{}, err
	}
	if p[1]>>4 != 2 {
		return AdventureCollectionClass{}, fmt.Errorf("invalid character collection clear mode")
	}
	return decodeCollectionClass(p[0], p[1])
}
