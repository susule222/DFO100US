package inventory

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"sort"
	"sync"

	"dfolan/internal/game/protocol"
)

//go:embed avatar_sockets.bin.gz
var avatarSocketsGZ []byte

// US100 PVF socket generator normalization:
//   - 490022744 (chn_490022744.stk) and 490708923 (chn_490708923.stk) are the
//     only two [action type] `[add equipment socket]` items in US100 Script.pvf.
//     Both are China-only [etc] leftovers whose click handler and CMD 907/908
//     protocol are compiled out of US v2.24 DFO.exe (right-clicking sends 0 packets).
//   - 50002361 (stackable/dfo/cash/2015/0707/hotsummer/1_socket_generator.stk)
//     is US100's native permanent [waste] `[add avatar socket] 3` generator
//     (stack limit 10, [free] attach) that triggers CMD 206 in DFO.exe.
const (
	USSkinAvatarSocketGenerator           uint32 = 50002361
	USSkinAvatarSocketGeneratorStackLimit uint32 = 10
)

// IsDeadCNEquipmentSocketGenerator reports whether id is one of the two China-only
// [add equipment socket] items (490022744, 490708923) that US v2.24 DFO.exe ignores.
func IsDeadCNEquipmentSocketGenerator(id uint32) bool {
	return id == 490022744 || id == 490708923
}

// avatarSocketBand stores a contiguous inclusive range [start, end] of US100
// avatar equipment template IDs sharing the same native PVF default emblem
// socket configuration (kind 1..6).
//
// Kinds (verified against DFO_unpacked.exe 0x1451c84da..0x1451c8d02 & US100 PVF):
//   1: Hat / Hair             -> 2x Red      (0x0001, [A socket])
//   2: Face / Breast          -> 2x Yellow   (0x0002, [B socket])
//   3: Normal Coat / Pants    -> 2x Green    (0x0004, [C socket])
//   4: Rare/Clone Coat/Pants  -> 1x Platinum (0x0010, [S socket]) + 2x Green (0x0004)
//   5: Waist / Shoes          -> 2x Blue     (0x0008, [D socket])
//   6: Aura / Rare Weapon Cln -> 2x Multi    (0xffef, [M socket])
//
// Skin Avatars ([skin avatar], slot 8) and normal Weapon Avatars are omitted
// (0 sockets by default) so Skin Avatar Socket Generator (CMD 206) can open
// 2x Multi-color sockets on them.
type avatarSocketBand struct {
	start uint32
	end   uint32
	kind  byte
}

var (
	avatarSocketsOnce  sync.Once
	avatarSocketsBands []avatarSocketBand
)

func loadAvatarSocketBands() []avatarSocketBand {
	avatarSocketsOnce.Do(func() {
		gz, err := gzip.NewReader(bytes.NewReader(avatarSocketsGZ))
		if err != nil {
			return
		}
		defer gz.Close()
		br := bufio.NewReader(gz)
		count, err := binary.ReadUvarint(br)
		if err != nil || count == 0 || count > 1<<20 {
			return
		}
		bands := make([]avatarSocketBand, 0, count)
		var prevEnd uint64
		for i := uint64(0); i < count; i++ {
			delta, err := binary.ReadUvarint(br)
			if err != nil {
				return
			}
			span, err := binary.ReadUvarint(br)
			if err != nil {
				return
			}
			kind, err := br.ReadByte()
			if err != nil {
				return
			}
			start := prevEnd + delta
			end := start + span
			bands = append(bands, avatarSocketBand{
				start: uint32(start),
				end:   uint32(end),
				kind:  kind,
			})
			prevEnd = end
		}
		avatarSocketsBands = bands
	})
	return avatarSocketsBands
}

func avatarSocketsForKind(kind byte) protocol.AvatarEmblemSockets {
	switch kind {
	case 1: // Hat / Hair
		return protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorRed},
			{Color: protocol.EmblemColorRed},
		}
	case 2: // Face / Breast
		return protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorYellow},
			{Color: protocol.EmblemColorYellow},
		}
	case 3: // Normal Coat / Pants
		return protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorGreen},
			{Color: protocol.EmblemColorGreen},
		}
	case 4: // Rare / Rare Clone Coat / Pants (1x Platinum + 2x Green)
		return protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorPlatinum},
			{Color: protocol.EmblemColorGreen},
			{Color: protocol.EmblemColorGreen},
		}
	case 5: // Waist / Shoes
		return protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorBlue},
			{Color: protocol.EmblemColorBlue},
		}
	case 6: // Aura / Rare Weapon Clone Avatar
		return protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorMulti},
			{Color: protocol.EmblemColorMulti},
		}
	default:
		return protocol.AvatarEmblemSockets{}
	}
}

// DefaultAvatarEmblemSockets returns the native US100 PVF default emblem sockets
// for the given avatar template ID, or a zero AvatarEmblemSockets for Skin Avatars,
// normal Weapon Avatars, or non-avatar templates.
func DefaultAvatarEmblemSockets(template uint32) protocol.AvatarEmblemSockets {
	if template == 0 {
		return protocol.AvatarEmblemSockets{}
	}
	bands := loadAvatarSocketBands()
	idx := sort.Search(len(bands), func(i int) bool {
		return bands[i].end >= template
	})
	if idx < len(bands) && bands[idx].start <= template && template <= bands[idx].end {
		return avatarSocketsForKind(bands[idx].kind)
	}
	return protocol.AvatarEmblemSockets{}
}

// DefaultAvatarEmblemSocketsPtr returns a newly allocated pointer to the native
// US100 PVF default emblem sockets for template, or nil if the avatar starts
// with zero sockets (e.g. Skin Avatars opened via CMD 206).
func DefaultAvatarEmblemSocketsPtr(template uint32) *protocol.AvatarEmblemSockets {
	s := DefaultAvatarEmblemSockets(template)
	if !s.HasAny() {
		return nil
	}
	return &s
}
