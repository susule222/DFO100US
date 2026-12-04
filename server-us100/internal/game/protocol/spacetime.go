package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	EventIDSpacetime    uint16 = 513
	NotiSpacetimeStatus uint16 = 2163
)

// DecodeSpacetimeStoryStep reads CMD 681 [513,0,step] as sent by
// 0x1404220D2. The final word is the displayed story slot plus one, NOT
// a timeline era, a dungeon ID, or a request to award inventory.
func DecodeSpacetimeStoryStep(plain []byte, max uint32) (uint32, error) {
	if len(plain) != 12 && len(plain) != 16 {
		return 0, fmt.Errorf("invalid spacetime story command size")
	}
	if binary.LittleEndian.Uint32(plain) != uint32(EventIDSpacetime) ||
		binary.LittleEndian.Uint32(plain[4:]) != 0 {
		return 0, fmt.Errorf("invalid spacetime story command")
	}
	for _, b := range plain[12:] {
		if b != 0 {
			return 0, fmt.Errorf("invalid spacetime command padding")
		}
	}
	step := binary.LittleEndian.Uint32(plain[8:])
	if max == 0 || max > 255 || step == 0 || step > max {
		return 0, fmt.Errorf("invalid spacetime story step %d", step)
	}
	return step, nil
}

// SpacetimeStatus retains the real eight-byte NOTI 2163 shape, copied into
// Event 513 +0x320 by 0x140421800. Only three offsets currently have enough
// consumer evidence; the other positions are reserved in this codec. Do not
// advertise the event solely on the strength of this partial layout.
func SpacetimeStatus(energy, nextStoryIndex, stage byte) [8]byte {
	return [8]byte{energy, 0, nextStoryIndex, 0, stage, 0, 0, 0}
}
