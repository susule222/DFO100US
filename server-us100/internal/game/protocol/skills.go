package protocol

import (
	"dfolan/internal/game/dnfpb"
	"fmt"
)

type LearnedSkill struct {
	ID    uint16
	Level byte
	Slot  uint16
}

// NOTI19 (v224 SKILLINFO handler RVA 0x350e140) is u32 byte length followed by protobuf, unlike the
// skill arrays in NOTI2 which the client skips for its own character.
// Parser addresses are build-specific; use the NOTI registration for this image.
func SkillInfo(level byte, skills []LearnedSkill) ([]byte, error) {
	return SkillInfoTrees(level, [2]SkillTree{{Skills: skills}, {Skills: skills}})
}

type SkillTree struct {
	SP, TP   uint16
	Skills   []LearnedSkill
	Commands SkillCommands
}

func SkillInfoTrees(level byte, trees [2]SkillTree) ([]byte, error) {
	if level == 0 {
		return nil, fmt.Errorf("invalid skill bootstrap")
	}
	msg := dnfpb.SkillInfoPB{Level: level}
	for i, state := range trees {
		if len(state.Skills) > 1024 {
			return nil, fmt.Errorf("too many skills")
		}
		pbTree := dnfpb.SkillTreePB{
			SP:     uint32(state.SP),
			TP:     uint32(state.TP),
			Skills: make([]dnfpb.SkillEntryPB, 0, len(state.Skills)),
		}
		seen := map[uint16]bool{}
		for _, s := range state.Skills {
			if s.ID == 0 || seen[s.ID] || (s.Level == 0 && s.Slot < 14) {
				return nil, fmt.Errorf("invalid learned skill")
			}
			seen[s.ID] = true
			entry := dnfpb.SkillEntryPB{
				Slot:  s.Slot,
				ID:    s.ID,
				Level: uint16(s.Level),
			}
			if keys := state.Commands[s.ID]; s.Level > 0 && len(keys) > 0 {
				if !ValidSkillCommand(keys) {
					return nil, fmt.Errorf("invalid saved skill command")
				}
				entry.Commands = make([]uint16, len(keys))
				for idx, k := range keys {
					entry.Commands[idx] = uint16(k)
				}
			}
			pbTree.Skills = append(pbTree.Skills, entry)
		}
		msg.Trees[i] = pbTree
	}
	return msg.MarshalWire(), nil
}
