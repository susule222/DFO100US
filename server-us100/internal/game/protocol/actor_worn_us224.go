package protocol

import "fmt"

// The local actor's mode-1 equipment initializer (DFO_unpacked.exe 0x1434eae00)
// covers all 36 worn slots (0..35: avatars 0..11, ordinary gear 12..25,
// creature 26, artifacts 27..29, charm 30, insignia 31, creature skin 32,
// talismans 33..35) using a different schema from mode 0 and the 177-byte
// Space 3 record.
type ActorMagicSealOption struct {
	ID     byte
	Ratio1 byte
	Ratio2 byte
}

type ActorMagicSeal struct {
	Options     []ActorMagicSealOption
	RerollCount byte
}

type ActorWornUS224 struct {
	Slot                    uint16
	Template                uint32
	CloneTemplate           uint32 // avatar slots 0..11: secondary appearance template (0x1434eafcb -> SetCloneAvatar 0x14400a340)
	Durability              uint16
	Upgrade                 byte
	SeparateUpgrade         byte // 0..8 refining level (锻造), 0x1434eb2d1 -> [rsp+0x4a] -> 0xb1+0x4c -> [item+0xa0]
	Avatar                  bool
	CreatureID              uint32 // slot 26 ([creature], type 0x1a at 0x1434eb0b1 -> 0x14391da90)
	EnchantCard             uint32
	EnchantUpgrade          byte
	RandomTitleEnchantIndex uint16
	RandomTitleEnchantSub   uint16
	AmplifyType             byte
	AmplifyValue            uint16
	RuneSockets             [3]byte
	FlagGems                [FlagGemSocketCount]uint32 // slot 31 ([flag] Insignia): 4 Guild Gem template IDs
	EmblemSockets           AvatarEmblemSockets
	MagicSeal               *ActorMagicSeal
	SortLocked              bool
}

func appendActorWornUS224(p []byte, worn []ActorWornUS224) ([]byte, error) {
	return appendActorWornWithRunesUS224(p, worn, nil)
}

// appendActorWornWithRunesUS224 encodes all worn slots (0..35) plus the trailing
// equipped rune ID vector (0..9 entries: [0..2] for slot 33, [3..5] for slot 34,
// [6..8] for slot 35, consumed by DFO_unpacked.exe 0x1434ebe6f -> 0x1414061c0).
func appendActorWornWithRunesUS224(p []byte, worn []ActorWornUS224, equippedRunes []uint32) ([]byte, error) {
	var used [36]bool // 0x1434eae7b: cmp rcx, 0x24 (all 36 worn slots 0..35)
	if len(worn) > len(used) {
		return nil, fmt.Errorf("too many equipped items")
	}
	p = append(p, byte(len(worn)))
	for _, w := range worn {
		if int(w.Slot) >= len(used) || used[w.Slot] || w.Template == 0 || w.Template == 0xffffffff || w.Avatar != (w.Slot < 12) {
			return nil, fmt.Errorf("invalid actor equipment at slot %d", w.Slot)
		}
		used[w.Slot] = true
		p = append(p, byte(w.Slot))
		var itemData uint32
		if w.Slot == 26 {
			// 0x14391b3fb decodes itemData (+0x06) into [ItemData+0x00], which
			// CreatureRender (0x14400b150 -> 0x14391dc70) looks up in NOTI 105 CreatureMap.
			itemData = w.CreatureID
		}
		p = add32(add32(p, w.Template), itemData) // template, item data
		p = add16(append(p, w.Upgrade), w.Durability)
		p = append(p, 0, 0)                // flags
		p = append(p, make([]byte, 10)...) // ten one-byte item details
		var cloneLook uint32
		if w.Avatar && w.CloneTemplate != 0 && w.CloneTemplate != 0xffffffff && w.CloneTemplate != 0xfffffffe {
			cloneLook = w.CloneTemplate
		}
		p = add32(p, cloneLook) // 0x1434eafcb -> [rsp+0x78] -> 0x1434eba17 SetCloneAvatar(0x14400a340)
		if cloneLook != 0 && w.Slot == 9 {
			// 0x1434eafd0..0x1434eaff1: slot 9 ([aurora avatar]) with lookTemplate > 0
			// calls 0x143a4cd70(emblemVec, lookTemplate, 3) -> reads u32 emblemLen + bytes.
			p = add32(p, 0)
		}
		p = add32(p, w.EnchantCard) // 0x1434eaffa -> [rbp-0x4c]
		p = add16(append(p, w.EnchantUpgrade, w.AmplifyType), w.AmplifyValue)
		if w.Avatar {
			// 0x1434eb03d / 0x1434eb060 -> 0x143ad3a70 ([item+0x828] <= 0xb:
			// slots 0..11 including [aurora avatar]=9 and [weapon avatar]=10).
			p = append(p, w.EmblemSockets.EncodeTrailer()...)
			p = add32(p, 0)
		}
		if w.Slot == 26 {
			// 0x1434eb0b1: cmp dword ptr [rax+0x828], 0x1a ([creature]):
			// reads u32 creatureInstanceID (0x1434eb0cb -> [rbp+0x46] -> 0x14391da90)
			// and u8 flag (0x1434eb14a -> [rbp+0xdf]).
			p = append(add32(p, w.CreatureID), 0)
		}
		p = append(p, 0) // zero option rows
		p = add32(p, 0)
		if w.MagicSeal != nil && len(w.MagicSeal.Options) > 0 {
			count := len(w.MagicSeal.Options)
			if count > 255 {
				count = 255
			}
			p = append(p, byte(count))
			for _, opt := range w.MagicSeal.Options[:count] {
				p = append(p, opt.ID, opt.Ratio1, opt.Ratio2)
			}
			p = append(p, w.MagicSeal.RerollCount, MagicSealExtraNone)
		} else {
			p = append(p, 0) // nested auxiliary-option count
		}
		// Binary-verified at DFO_unpacked.exe 0x1434eb2d1 -> [rsp+0x4a] -> [rbp+0x7c]
		// (0xb1+0x4c SeparateUpgradeRowOffset) -> [item+0xa0].
		p = add16(append(p, w.SeparateUpgrade, 0, 0), 0)
		var sortLock byte
		if w.SortLocked {
			sortLock = 1
		}
		p = append(p, 0, 0, 0, 0, sortLock)
		// 2.24 reads ten length-prefixed optional payloads, interspersed
		// with three byte flags and one scalar. Zero lengths, not raw structs.
		if w.RandomTitleEnchantIndex != 0 && w.RandomTitleEnchantSub != 0 {
			// payload #1 (0x1434eb380 -> [rbp-0x48] -> 0xb1[+0x56]):
			// 4 bytes = u16LE(randomTitleEnchantIndex) + u16LE(subIndex).
			p = add16(add16(add32(p, 4), w.RandomTitleEnchantIndex), w.RandomTitleEnchantSub)
		} else {
			p = add32(p, 0) // payload #1 ([rbp-0x48] -> 0xb1[+0x56])
		}
		if rawGems, hasGems := EncodeFlagGems(w.FlagGems); hasGems {
			// payload #2 (0x1434eb39a -> [rbp+0xf0] -> [rbp+0x8a] = 0xb1[+0x5a]):
			// 8 bytes = 4 * u16LE(gemTemplate - 89999) for Guild Insignia ([flag]).
			p = append(add32(p, uint32(len(rawGems))), rawGems[:]...)
		} else {
			p = add32(p, 0)
		}
		p = append(p, 0)
		if w.RuneSockets != [3]byte{} {
			p = append(add32(p, 5), w.RuneSockets[0], w.RuneSockets[1], w.RuneSockets[2], 0, 0)
		} else {
			p = add32(p, 0)
		}
		for i := 0; i < 3; i++ {
			p = add32(p, 0)
		}
		p = add32(p, 0) // scalar
		p = add32(add32(p, 0), 0)
		p = add32(append(p, 0), 0)
		p = add32(append(p, 0), 0)
	}
	p = add32(p, 0) // 0x1434ebe20
	runeCount := len(equippedRunes)
	if runeCount > 9 {
		runeCount = 9
	}
	p = append(p, byte(runeCount))
	for i := 0; i < runeCount; i++ {
		p = add32(p, equippedRunes[i])
	}
	return append(p, make([]byte, 8)...), nil // 0x1434ebfb1: u64(0)
}
