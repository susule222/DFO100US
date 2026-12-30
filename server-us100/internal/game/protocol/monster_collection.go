package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// Client -> Server (CMD, kind = 1)
	CmdMonsterCollectionConversion  uint16 = 2021 // 0x07E5
	CmdMonsterCollectionUpgrade     uint16 = 2022 // 0x07E6
	CmdMonsterCollectionGroupReward uint16 = 2023 // 0x07E7

	// Server -> Client (NOTI, kind = 0)
	NotiMonsterCollectionInfo              uint16 = 2207 // 0x089F
	NotiMonsterCollectionUpdate            uint16 = 2208 // 0x08A0
	NotiMonsterCollectionGroupRewardInfo   uint16 = 2209 // 0x08A1
	NotiMonsterCollectionGroupRewardUpdate uint16 = 2210 // 0x08A2
	NotiMonsterCollectionPieceUpdate       uint16 = 2211 // 0x08A3
	NotiMonsterCollectionPieceFailed       uint16 = 2212 // 0x08A4

	// CMD 2021 mode values (verified in DFO.exe 0x140620e4d: lea edx, [r14+1])
	MonsterCollectionModeRefine    byte = 1
	MonsterCollectionModeDecompose byte = 2

	// NOTI 2211 reason values (verified in DFO.exe 0x1404bf608..0x1404bf619)
	MonsterPieceReasonRefine    byte = 1
	MonsterPieceReasonDecompose byte = 2
	MonsterPieceReasonAcquire   byte = 3

	// CMD 2021 ACK result state values (verified in DFO.exe 0x14061ebaa..0x14061ec2f)
	MonsterConvResultRefineSingle byte = 1
	MonsterConvResultRefineFail   byte = 2
	MonsterConvResultMulti        byte = 3
	MonsterConvResultBonus        byte = 4
)

// MonsterCollectionConversionReq is the decoded 13-byte CMD 2021 payload.
type MonsterCollectionConversionReq struct {
	Mode         byte
	CollectionNo uint32
	PieceNo      uint32
	Count        uint32
}

// MonsterCollectionPieceCount represents one (pieceNo, count) entry in NOTI 2207/2208.
type MonsterCollectionPieceCount struct {
	PieceNo uint32
	Count   uint32
}

// MonsterCollectionStateEntry represents one collection's grade and piece map.
type MonsterCollectionStateEntry struct {
	CollectionNo uint32
	Grade        uint32
	Pieces       []MonsterCollectionPieceCount
}

// MonsterCollectionGroupRewardEntry represents one group's 1-based claimed milestone indices.
type MonsterCollectionGroupRewardEntry struct {
	GroupNo uint32
	Claimed []uint16
}

// MonsterCollectionPieceDelta is one 15-byte entry in NOTI 2211.
type MonsterCollectionPieceDelta struct {
	CollectionNo uint32
	PieceNo      uint32
	Delta        uint32
	Reason       byte
	Reserved     uint16
}

// IsMonsterCollectionCommand reports whether id is a Monster Collection CMD packet.
func IsMonsterCollectionCommand(id uint16) bool {
	return id == CmdMonsterCollectionConversion ||
		id == CmdMonsterCollectionUpgrade ||
		id == CmdMonsterCollectionGroupReward
}

// validateTrailingZeroPad verifies that p has at least exact bytes, at most
// exact+16 bytes (cipher-block padding), and that all trailing bytes are zero.
func validateTrailingZeroPad(p []byte, exact int) error {
	if len(p) < exact || len(p) > exact+16 {
		return fmt.Errorf("payload length %d out of range [%d..%d]", len(p), exact, exact+16)
	}
	for _, b := range p[exact:] {
		if b != 0 {
			return fmt.Errorf("non-zero trailing padding byte at offset %d", exact)
		}
	}
	return nil
}

// DecodeMonsterCollectionConversion decodes CMD 2021 (13 bytes + optional zero padding).
func DecodeMonsterCollectionConversion(p []byte) (MonsterCollectionConversionReq, error) {
	if err := validateTrailingZeroPad(p, 13); err != nil {
		return MonsterCollectionConversionReq{}, fmt.Errorf("monster collection conversion: %w", err)
	}
	return MonsterCollectionConversionReq{
		Mode:         p[0],
		CollectionNo: binary.LittleEndian.Uint32(p[1:5]),
		PieceNo:      binary.LittleEndian.Uint32(p[5:9]),
		Count:        binary.LittleEndian.Uint32(p[9:13]),
	}, nil
}

// DecodeMonsterCollectionUpgrade decodes CMD 2022 (4 bytes: collectionNo + optional zero padding).
func DecodeMonsterCollectionUpgrade(p []byte) (uint32, error) {
	if err := validateTrailingZeroPad(p, 4); err != nil {
		return 0, fmt.Errorf("monster collection upgrade: %w", err)
	}
	return binary.LittleEndian.Uint32(p[0:4]), nil
}

// DecodeMonsterCollectionGroupReward decodes CMD 2023 (8 bytes: groupNo, 1-based rewardIndex + optional zero padding).
func DecodeMonsterCollectionGroupReward(p []byte) (groupNo, rewardIndex uint32, err error) {
	if err := validateTrailingZeroPad(p, 8); err != nil {
		return 0, 0, fmt.Errorf("monster collection group reward: %w", err)
	}
	return binary.LittleEndian.Uint32(p[0:4]), binary.LittleEndian.Uint32(p[4:8]), nil
}

// MonsterCollectionConversionAck encodes CMD 2021 ACK.
// DFO.exe handler 0x1404be6f0 reads u8 resultCode only when status byte dl != 0.
func MonsterCollectionConversionAck(ok bool, convResult byte) []byte {
	if !ok {
		return []byte{0}
	}
	return []byte{1, convResult}
}

// MonsterCollectionSimpleAck encodes CMD 2022 / CMD 2023 ACK.
func MonsterCollectionSimpleAck(ok bool) []byte {
	if !ok {
		return []byte{0}
	}
	return []byte{1}
}

// MonsterCollectionInfo encodes NOTI 2207 (0x089F).
func MonsterCollectionInfo(entries []MonsterCollectionStateEntry) []byte {
	size := 4
	for _, e := range entries {
		size += 12 + len(e.Pieces)*8
	}
	buf := make([]byte, size)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(entries)))
	off := 4
	for _, e := range entries {
		binary.LittleEndian.PutUint32(buf[off:off+4], e.CollectionNo)
		binary.LittleEndian.PutUint32(buf[off+4:off+8], e.Grade)
		binary.LittleEndian.PutUint32(buf[off+8:off+12], uint32(len(e.Pieces)))
		off += 12
		for _, pc := range e.Pieces {
			binary.LittleEndian.PutUint32(buf[off:off+4], pc.PieceNo)
			binary.LittleEndian.PutUint32(buf[off+4:off+8], pc.Count)
			off += 8
		}
	}
	return buf
}

// MonsterCollectionUpdate encodes NOTI 2208 (0x08A0).
func MonsterCollectionUpdate(entry MonsterCollectionStateEntry) []byte {
	buf := make([]byte, 12+len(entry.Pieces)*8)
	binary.LittleEndian.PutUint32(buf[0:4], entry.CollectionNo)
	binary.LittleEndian.PutUint32(buf[4:8], entry.Grade)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(entry.Pieces)))
	off := 12
	for _, pc := range entry.Pieces {
		binary.LittleEndian.PutUint32(buf[off:off+4], pc.PieceNo)
		binary.LittleEndian.PutUint32(buf[off+4:off+8], pc.Count)
		off += 8
	}
	return buf
}

// MonsterCollectionGroupRewardInfo encodes NOTI 2209 (0x08A1).
func MonsterCollectionGroupRewardInfo(groups []MonsterCollectionGroupRewardEntry) []byte {
	size := 4
	for _, g := range groups {
		size += 6 + len(g.Claimed)*2
	}
	buf := make([]byte, size)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(groups)))
	off := 4
	for _, g := range groups {
		binary.LittleEndian.PutUint32(buf[off:off+4], g.GroupNo)
		binary.LittleEndian.PutUint16(buf[off+4:off+6], uint16(len(g.Claimed)))
		off += 6
		for _, idx := range g.Claimed {
			binary.LittleEndian.PutUint16(buf[off:off+2], idx)
			off += 2
		}
	}
	return buf
}

// MonsterCollectionGroupRewardUpdate encodes NOTI 2210 (0x08A2).
func MonsterCollectionGroupRewardUpdate(groupNo uint32, claimed []uint16) []byte {
	buf := make([]byte, 6+len(claimed)*2)
	binary.LittleEndian.PutUint32(buf[0:4], groupNo)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(len(claimed)))
	off := 6
	for _, idx := range claimed {
		binary.LittleEndian.PutUint16(buf[off:off+2], idx)
		off += 2
	}
	return buf
}

// MonsterCollectionPieceUpdate encodes NOTI 2211 (0x08A3):
// u32 count, count * 15-byte structs, trailing u32 bonusCount (0x1404bf7dd).
func MonsterCollectionPieceUpdate(changes []MonsterCollectionPieceDelta, bonusCount uint32) []byte {
	buf := make([]byte, 4+len(changes)*15+4)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(changes)))
	off := 4
	for _, ch := range changes {
		binary.LittleEndian.PutUint32(buf[off:off+4], ch.CollectionNo)
		binary.LittleEndian.PutUint32(buf[off+4:off+8], ch.PieceNo)
		binary.LittleEndian.PutUint32(buf[off+8:off+12], ch.Delta)
		buf[off+12] = ch.Reason
		binary.LittleEndian.PutUint16(buf[off+13:off+15], ch.Reserved)
		off += 15
	}
	binary.LittleEndian.PutUint32(buf[off:off+4], bonusCount)
	return buf
}

// MonsterCollectionPieceFailed encodes NOTI 2212 (0x08A4).
func MonsterCollectionPieceFailed(pieceNo, count uint32) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], pieceNo)
	binary.LittleEndian.PutUint32(buf[4:8], count)
	return buf
}
