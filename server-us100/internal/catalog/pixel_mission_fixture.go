package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"

	"dfolan/internal/catalog/pvf"
)

// These record IDs belong to our isolated candidate only, not the original
// server or the unmodified V224 asset. They are separate from snapshot indices.
const pixelLimitedCandidateID int32 = 61703000

const PixelMissionEventPath = pixelEVT + "legendofbitsevent.evt"

type PixelMissionClaimFixture struct{ authoredID uint32 }

func (f PixelMissionClaimFixture) RecordID() (uint32, bool) {
	return f.authoredID, f.authoredID == uint32(pixelLimitedCandidateID+2)
}

// CompilePixelLimitedMissionFixture emits only the limited table fragment,
// not a mountable replacement for the full event script. Native
// 0x1455D6DA5 reads a leading int; 0x1455D6DCF..0x1455D6EC4 consumes
// type, five ints and display text; 0x14536BBB0 reads item/amount/mail keys.
// Preserve each original PVF token verbatim while adding the leading ID.
func CompilePixelLimitedMissionFixture(event ScriptRecord, raw []byte) ([]byte, error) {
	if _, err := ParsePixelKillMission(event); err != nil ||
		len(raw) != len(event.Cells)*5 || fmt.Sprintf("%x", sha256.Sum256(raw)) != event.SHA256 {
		return nil, fmt.Errorf("unverified Pixel event input for limited-mission fixture")
	}
	for i, cell := range event.Cells {
		if raw[i*5] != cell.Type || int32(binary.LittleEndian.Uint32(raw[i*5+1:])) != cell.Value {
			return nil, fmt.Errorf("Pixel event export diverges from raw token %d", i)
		}
	}
	first, last := -1, -1
	for i, cell := range event.Cells {
		if cell.Type != 3 {
			continue
		}
		switch cell.Text {
		case "[limited mission]":
			if first >= 0 {
				return nil, fmt.Errorf("duplicate Pixel limited mission table")
			}
			first = i
		case "[/limited mission]":
			if last >= 0 {
				return nil, fmt.Errorf("duplicate Pixel limited mission terminator")
			}
			last = i
		}
	}
	if first < 0 || last-first != 11*11+1 {
		return nil, fmt.Errorf("unknown Pixel limited mission table boundary")
	}
	out := append([]byte(nil), raw[first*5:(first+1)*5]...)
	for i := 0; i < 11; i++ {
		a := first + 1 + 11*i
		c := event.Cells[a : a+11]
		if c[0].Type != 6 || c[6].Type != 8 || c[9].Type != 6 || c[10].Type != 6 {
			return nil, fmt.Errorf("invalid Pixel limited string or localized link in row %d", i)
		}
		for _, off := range []int{1, 2, 3, 4, 5, 7, 8} {
			if c[off].Type != 0 {
				return nil, fmt.Errorf("invalid Pixel limited numeric field in row %d", i)
			}
		}
		out = append(out, 0)
		out = binary.LittleEndian.AppendUint32(out, uint32(pixelLimitedCandidateID+int32(i)))
		out = append(out, raw[a*5:(a+11)*5]...)
	}
	return append(out, raw[last*5:(last+1)*5]...), nil
}

// VerifyPixelMissionClaimFixture binds exactly the same bytes that the
// candidate reader exercises. Neither a raw payload nor a caller-provided
// record ID can mint a binding.
func VerifyPixelMissionClaimFixture(event ScriptRecord, raw, fragment []byte) (PixelMissionClaimFixture, error) {
	expect, err := CompilePixelLimitedMissionFixture(event, raw)
	if err != nil || !bytes.Equal(expect, fragment) {
		return PixelMissionClaimFixture{}, fmt.Errorf("Pixel isolated client mission fragment does not match pinned source")
	}
	const idOff = 5 + 2*12*5
	id := binary.LittleEndian.Uint32(fragment[idOff+1:])
	if fragment[idOff] != 0 || id > math.MaxInt32 || id != uint32(pixelLimitedCandidateID+2) {
		return PixelMissionClaimFixture{}, fmt.Errorf("invalid isolated Pixel kill record ID")
	}
	return PixelMissionClaimFixture{authoredID: id}, nil
}

func PixelMissionEventRecord(tokens []pvf.Token, raw []byte) ScriptRecord {
	return ScriptRecord{Path: PixelMissionEventPath, Cells: tokens, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
}
