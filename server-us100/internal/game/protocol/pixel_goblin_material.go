package protocol

import (
	"encoding/binary"
	"fmt"
)

// SetCandidateGoblinMaterial projects the committed scene material into the
// proven dense NOTI2157 stack block. It does not create a ground object,
// use the ordinary inventory or alter other stored stack rows.
func (s *PixelSnapshot) SetCandidateGoblinMaterial(amount uint16) error {
	const id = 14
	if !s.OpenRefreshEnabled() || amount == 0 || amount > 9999 {
		return fmt.Errorf("invalid 617 Goblin material snapshot")
	}
	rows := s.Stacks()
	slot := -1
	for i, row := range rows {
		if row.Item != id {
			continue
		}
		if slot != -1 || row.Amount == 0 || row.Amount > amount {
			return fmt.Errorf("ambiguous or newer 617 Goblin material stack")
		}
		slot = i
	}
	if slot < 0 {
		slot = len(rows)
		if slot >= pixelStackCapacity {
			return fmt.Errorf("617 Goblin material exceeds native stack capacity")
		}
		p := s.raw[pixelStacksOffset+4*slot:]
		if binary.LittleEndian.Uint32(p) != 0 {
			return fmt.Errorf("617 Goblin material would overwrite a dormant stack")
		}
		binary.LittleEndian.PutUint16(p, id)
		binary.LittleEndian.PutUint16(s.raw[pixelStackCountOffset:], uint16(slot+1))
	}
	binary.LittleEndian.PutUint16(s.raw[pixelStacksOffset+4*slot+2:], amount)
	return nil
}
