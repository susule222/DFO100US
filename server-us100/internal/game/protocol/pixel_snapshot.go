package protocol

import (
	"encoding/binary"
	"fmt"
	"math"
)

const (
	pixelGoldOffset       = 0x04
	pixelAvatarOffset     = 0x4c
	pixelLevelOffset      = 0x4e
	pixelEXPOffset        = 0x50
	pixelFatigueOffset    = 0x54
	pixelEquipmentOffset  = 0x58
	pixelRefillOffset     = 0x68
	pixelStackCountOffset = 0x6c
	pixelStacksOffset     = 0x6e
	pixelStackCapacity    = 300 // fixed array cleared by 0x1404234F0
	PixelLevelCap         = 300 // stock EVT has levels 1..300
)

// PixelSnapshot retains the entire NOTI2157 payload, including sections
// which are not understood. Decode does not fabricate an initializer.
// 0x140423872 copies this exact size; 0x140423E70 checks byte 0 == 1.
type PixelSnapshot struct {
	raw [PixelSnapshotSize]byte
}

type PixelSnapshotProgress struct {
	Level   uint16
	EXP     uint32 // numerator of the current level's EXP gauge
	Fatigue uint32
}

type PixelSnapshotStack struct {
	Item, Amount uint16 // local minigame IDs, not ordinary character inventory
}

func DecodePixelSnapshot(p []byte) (PixelSnapshot, error) {
	var s PixelSnapshot
	if len(p) != len(s.raw) {
		return s, fmt.Errorf("NOTI2157 must be exactly %d bytes", len(s.raw))
	}
	count := binary.LittleEndian.Uint16(p[pixelStackCountOffset:])
	if int(count) > pixelStackCapacity {
		return s, fmt.Errorf("NOTI2157 stack count exceeds the native array")
	}
	copy(s.raw[:], p)
	return s, nil
}

// PixelColdStartTrial uses the 0x140423470 empty client buffer and overlays
// only the active gate and known starter level; still an offline seed, not
// proof of the complete first retail notification. The caller must pair the
// town/actor, starter stock, equipment and fatigue before emitting anything.
func PixelColdStartTrial() PixelSnapshot {
	var s PixelSnapshot
	s.raw[0] = 1
	binary.LittleEndian.PutUint16(s.raw[pixelLevelOffset:], 1)
	return s
}

func (s *PixelSnapshot) Encode() [PixelSnapshotSize]byte { return s.raw }
func (s *PixelSnapshot) OpenRefreshEnabled() bool        { return s.raw[0] == 1 }

// AvatarTemplate follows 0x14046BDA4 -> 0x14046CAE0 -> 0x14047B300.
// The type-4 constructor writes the ID to +0x68 and 0x14047B853
// looks it up in the client character table. Zero is a real template.
func (s *PixelSnapshot) AvatarTemplate() uint16 {
	return binary.LittleEndian.Uint16(s.raw[pixelAvatarOffset:])
}

// Gold is confirmed by 0x14046A110 -> string ID 100087312 (gold gained).
func (s *PixelSnapshot) Gold() uint32 {
	return binary.LittleEndian.Uint32(s.raw[pixelGoldOffset:])
}

// Progress follows 0x140469E47/0x14046A011/0x14046A023, which
// populate mini-role +0x210/+0x22c/+0x230. 0x140457954 renders
// level and EXP, and 0x140475D46 renders the current activity fatigue.
func (s *PixelSnapshot) Progress() PixelSnapshotProgress {
	return PixelSnapshotProgress{
		Level:   binary.LittleEndian.Uint16(s.raw[pixelLevelOffset:]),
		EXP:     binary.LittleEndian.Uint32(s.raw[pixelEXPOffset:]),
		Fatigue: binary.LittleEndian.Uint32(s.raw[pixelFatigueOffset:]),
	}
}

// Stacks follows the 0x14046A213..0x14046A25E reader and the
// 0x140461560..0x1404616C1 item lookup / quantity-difference consumer.
func (s *PixelSnapshot) Stacks() []PixelSnapshotStack {
	n := int(binary.LittleEndian.Uint16(s.raw[pixelStackCountOffset:]))
	out := make([]PixelSnapshotStack, n)
	for i := range out {
		off := pixelStacksOffset + 4*i
		out[i] = PixelSnapshotStack{
			binary.LittleEndian.Uint16(s.raw[off:]),
			binary.LittleEndian.Uint16(s.raw[off+2:]),
		}
	}
	return out
}

// Equipment returns the four local item IDs read into mini-role +0x258..
// +0x264 by 0x14046A26C. 0x14047E146..0x14047E1B9 copies the role record
// and looks these IDs up in the local item table. The adjacent +0x60 fields
// are distinct: the same function uses those as coefficients, not item IDs.
func (s *PixelSnapshot) Equipment() (out [4]uint16) {
	for i := range out {
		out[i] = binary.LittleEndian.Uint16(s.raw[pixelEquipmentOffset+2*i:])
	}
	return out
}

// SetCandidateWeapon projects one already-authorized local weapon to slot
// zero. It cannot grant the weapon or infer that a snapshot is active.
func (s *PixelSnapshot) SetCandidateWeapon(item uint16) error {
	if !s.OpenRefreshEnabled() || item < 1001 || item > 1003 {
		return fmt.Errorf("invalid Pixel weapon projection")
	}
	count := 0
	for _, stack := range s.Stacks() {
		if stack.Item == item {
			if stack.Amount == 0 {
				return fmt.Errorf("Pixel weapon has no positive local stock")
			}
			count++
		}
	}
	gear := s.Equipment()
	if count != 1 || gear[1] == item || gear[2] == item || gear[3] == item {
		return fmt.Errorf("Pixel weapon is missing, duplicated, or occupying another slot")
	}
	binary.LittleEndian.PutUint16(s.raw[pixelEquipmentOffset:], item)
	return nil
}

// SetFirstEntryLoadout applies only the stock 617 starter assets to a pristine,
// already active base. It does not select an avatar, set an activation byte,
// initialize combat stats, or establish base provenance.
func (s *PixelSnapshot) SetFirstEntryLoadout(gold uint32, starter, medicine PixelSnapshotStack, slot, equipment uint16) error {
	if !s.OpenRefreshEnabled() || s.Progress().Level != 1 || s.Progress().EXP != 0 ||
		(s.Gold() != 0 && s.Gold() != gold) || gold != 500 ||
		starter != (PixelSnapshotStack{Item: 1001, Amount: 1}) || medicine.Item != 3000 || medicine.Amount > 6 ||
		slot != 0 || equipment != starter.Item {
		return fmt.Errorf("invalid Pixel first-entry loadout or base")
	}
	for i, item := range s.Equipment() {
		if item != 0 && !(uint16(i) == slot && item == equipment) {
			return fmt.Errorf("Pixel first-entry base has nonstarter equipment")
		}
	}
	stacks := s.Stacks()
	seenStarter, seenMedicine := false, false
	for _, stack := range stacks {
		switch stack {
		case starter:
			if seenStarter {
				return fmt.Errorf("duplicate Pixel starter stack")
			}
			seenStarter = true
		case medicine:
			if seenMedicine {
				return fmt.Errorf("duplicate Pixel medicine stack")
			}
			seenMedicine = true
		default:
			return fmt.Errorf("Pixel first-entry base has unexpected inventory")
		}
	}
	if !seenStarter {
		off := pixelStacksOffset + 4*len(stacks)
		// At most one stack can reach here. Never overwrite bytes in a
		// dormant record unless the entire unused slot was already zero.
		if binary.LittleEndian.Uint32(s.raw[off:]) != 0 {
			return fmt.Errorf("Pixel first-entry buffer has a nonempty unused slot")
		}
		binary.LittleEndian.PutUint16(s.raw[off:], starter.Item)
		binary.LittleEndian.PutUint16(s.raw[off+2:], starter.Amount)
		binary.LittleEndian.PutUint16(s.raw[pixelStackCountOffset:], uint16(len(stacks)+1))
	}
	binary.LittleEndian.PutUint32(s.raw[pixelGoldOffset:], gold)
	binary.LittleEndian.PutUint16(s.raw[pixelEquipmentOffset+2*int(slot):], equipment)
	return nil
}

// SetMedicine replaces the seconds at +0x68 (0x140423903 multiplies
// them by 1000) and the amount of one existing, unique minigame stack.
// It cannot fabricate or reorder a stack in a partial native snapshot.
func (s *PixelSnapshot) SetMedicine(item, stock uint16, seconds uint32) error {
	if !s.OpenRefreshEnabled() || item == 0 || stock > 6 || seconds > 300 {
		return fmt.Errorf("invalid Pixel medicine snapshot projection")
	}
	pos := -1
	for i, v := range s.Stacks() {
		if v.Item == item {
			if pos >= 0 {
				return fmt.Errorf("ambiguous Pixel medicine stack")
			}
			pos = pixelStacksOffset + 4*i + 2
		}
	}
	if pos < 0 {
		return fmt.Errorf("Pixel medicine stack absent from native snapshot")
	}
	binary.LittleEndian.PutUint32(s.raw[pixelRefillOffset:], seconds)
	binary.LittleEndian.PutUint16(s.raw[pos:], stock)
	return nil
}

// SetProgress replaces only the ten known bytes. Do not infer an active
// snapshot from an absent, zeroed, or inactive base. The rest of NOTI2157,
// especially gear, combat stage and town/quest state, is left byte-for-byte.
func (s *PixelSnapshot) SetProgress(v PixelSnapshotProgress) error {
	if !s.OpenRefreshEnabled() || v.Level == 0 || v.Level > PixelLevelCap ||
		v.EXP > math.MaxInt32 || v.Fatigue > math.MaxInt32 {
		return fmt.Errorf("invalid Pixel Warrior progress or inactive snapshot")
	}
	binary.LittleEndian.PutUint16(s.raw[pixelLevelOffset:], v.Level)
	binary.LittleEndian.PutUint32(s.raw[pixelEXPOffset:], v.EXP)
	binary.LittleEndian.PutUint32(s.raw[pixelFatigueOffset:], v.Fatigue)
	return nil
}
