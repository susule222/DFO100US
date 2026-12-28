package protocol

import (
	"encoding/binary"
	"fmt"
	"sort"
)

const (
	CmdDarkKnightComboSave  uint16 = 500
	CmdDarkKnightComboClear uint16 = 502
	NotiDarkKnightComboInfo uint16 = 433

	DarkKnightComboSkillMin uint16 = 118 // comboset0
	DarkKnightComboSkillMax uint16 = 123 // comboset5
	DarkKnightComboMaxSlots        = 6
	DarkKnightComboMaxStages       = 5
)

// DarkKnightComboSlot represents one Dark Knight combo chain (A..H -> 118..123).
type DarkKnightComboSlot struct {
	ComboSkillID uint16
	Stages       []uint16
}

// DarkKnightComboSaveRequest decodes CMD 500 (DFO.exe 0x143efc640).
// Note: DFO.exe registers no ACK handler for CMD 500, and NOTI 500 is an
// unrelated UI notification; do not send a response frame to CMD 500.
type DarkKnightComboSaveRequest struct {
	Tree     byte
	Selected bool
	Mode     byte // 0 = PvE, 2 = PvP
	Slots    []DarkKnightComboSlot
}

// DarkKnightComboClearRequest decodes CMD 502 (DFO.exe 0x1439c6c20).
type DarkKnightComboClearRequest struct {
	Tree     byte
	Selected bool
	Mode     byte // 0 = PvE, 2 = PvP
}

// DecodeDarkKnightComboSave parses CMD 500:
//   u8 tree (0, 1, or 0xff=selected)
//   u8 count (<= 6)
//   count x { u16 comboSkillID (118..123), u8 stageCount (<= 5), stageCount x u16 skillID }
//   u8 mode (0=PvE, 2=PvP)
//   optional cipher zero padding
func DecodeDarkKnightComboSave(p []byte) (DarkKnightComboSaveRequest, error) {
	var r DarkKnightComboSaveRequest
	if len(p) < 3 {
		return r, fmt.Errorf("short dark knight combo save")
	}
	r.Tree = p[0]
	if r.Tree == 255 {
		r.Tree = 0
		r.Selected = true
	}
	if r.Tree > 1 {
		return r, fmt.Errorf("invalid dark knight combo tree %d", p[0])
	}
	count := int(p[1])
	if count > DarkKnightComboMaxSlots {
		return r, fmt.Errorf("invalid dark knight combo slot count %d", count)
	}
	off := 2
	seen := make(map[uint16]bool, count)
	if count > 0 {
		r.Slots = make([]DarkKnightComboSlot, 0, count)
	}
	for i := 0; i < count; i++ {
		if off+3 > len(p) {
			return r, fmt.Errorf("truncated dark knight combo slot %d", i)
		}
		comboID := binary.LittleEndian.Uint16(p[off:])
		if comboID < DarkKnightComboSkillMin || comboID > DarkKnightComboSkillMax || seen[comboID] {
			return r, fmt.Errorf("invalid dark knight combo skill id %d", comboID)
		}
		seen[comboID] = true
		nStages := int(p[off+2])
		off += 3
		if nStages > DarkKnightComboMaxStages {
			return r, fmt.Errorf("invalid dark knight combo stage count %d", nStages)
		}
		if off+nStages*2 > len(p) {
			return r, fmt.Errorf("truncated dark knight combo stages for skill %d", comboID)
		}
		var stages []uint16
		if nStages > 0 {
			stages = make([]uint16, 0, nStages)
		}
		for j := 0; j < nStages; j++ {
			sid := binary.LittleEndian.Uint16(p[off:])
			off += 2
			if sid == 0 {
				return r, fmt.Errorf("zero stage skill id in dark knight combo %d", comboID)
			}
			stages = append(stages, sid)
		}
		r.Slots = append(r.Slots, DarkKnightComboSlot{
			ComboSkillID: comboID,
			Stages:       stages,
		})
	}
	if off+1 > len(p) {
		return r, fmt.Errorf("missing dark knight combo save mode")
	}
	r.Mode = p[off]
	off++
	if r.Mode != 0 && r.Mode != 2 {
		return r, fmt.Errorf("invalid dark knight combo save mode %d", r.Mode)
	}
	if off > len(p) {
		return r, fmt.Errorf("invalid dark knight combo save tail")
	}
	return r, nil
}

// DecodeDarkKnightComboClear parses CMD 502:
//   u8 tree (0, 1, or 0xff=selected)
//   u8 mode (0=PvE, 2=PvP)
//   optional cipher zero padding
func DecodeDarkKnightComboClear(p []byte) (DarkKnightComboClearRequest, error) {
	var r DarkKnightComboClearRequest
	if len(p) < 2 {
		return r, fmt.Errorf("short dark knight combo clear")
	}
	r.Tree = p[0]
	if r.Tree == 255 {
		r.Tree = 0
		r.Selected = true
	}
	if r.Tree > 1 {
		return r, fmt.Errorf("invalid dark knight combo clear tree %d", p[0])
	}
	r.Mode = p[1]
	if r.Mode != 0 && r.Mode != 2 {
		return r, fmt.Errorf("invalid dark knight combo clear mode %d", r.Mode)
	}
	return r, nil
}

// DarkKnightComboClearAck encodes ACK 502 (DFO.exe 0x14347e8a0 -> 0x1439c37e0).
func DarkKnightComboClearAck() []byte {
	return []byte{1}
}

// DarkKnightComboInfoNoti encodes NOTI 433 (DFO.exe 0x1434d4e80):
//   u8 refreshFlag (0/1)
//   u8 treeCount (2)
//   repeat 2 times:
//     u8 treeIndex
//     u8 slotCount
//     slotCount x { u16 comboSkillID (118..123), u8 stageCount, stageCount x u16 skillID }
func DarkKnightComboInfoNoti(refresh bool, trees [2]map[uint16][]uint16) ([]byte, error) {
	p := make([]byte, 0, 64)
	if refresh {
		p = append(p, 1)
	} else {
		p = append(p, 0)
	}
	p = append(p, 2)
	for tree := 0; tree < 2; tree++ {
		p = append(p, byte(tree))
		m := trees[tree]
		var ids []int
		for id, stages := range m {
			if len(stages) == 0 {
				continue
			}
			if id < DarkKnightComboSkillMin || id > DarkKnightComboSkillMax {
				return nil, fmt.Errorf("invalid dark knight combo skill id %d", id)
			}
			if len(stages) > DarkKnightComboMaxStages {
				return nil, fmt.Errorf("too many stages for dark knight combo skill %d: %d", id, len(stages))
			}
			ids = append(ids, int(id))
		}
		sort.Ints(ids)
		if len(ids) > DarkKnightComboMaxSlots {
			return nil, fmt.Errorf("too many dark knight combo slots: %d", len(ids))
		}
		p = append(p, byte(len(ids)))
		for _, rawID := range ids {
			id := uint16(rawID)
			stages := m[id]
			p = add16(p, id)
			p = append(p, byte(len(stages)))
			for _, sid := range stages {
				if sid == 0 {
					return nil, fmt.Errorf("zero stage skill id in dark knight combo %d", id)
				}
				p = add16(p, sid)
			}
		}
	}
	return p, nil
}
