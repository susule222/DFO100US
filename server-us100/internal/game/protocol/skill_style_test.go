package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEntryBasicSkillStyleByte(t *testing.T) {
	name := "StyleHero"
	base := EntryBasicProbe{
		ActorServerID: 12,
		Context:       [2]byte{1, 20},
		Character:     CharacterRow{Name: name, Profession: 0, Level: 50},
	}
	for _, tc := range []struct {
		name     string
		expanded bool
		tree     byte
		want     byte
	}{
		{"locked_default", false, 0, 0xff},
		{"locked_ignores_tree", false, 1, 0xff},
		{"expanded_tree0", true, 0, 0x00},
		{"expanded_tree1", true, 1, 0x01},
		{"expanded_clamps_invalid", true, 5, 0x00},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			in.SkillStyleExpanded = tc.expanded
			in.ActiveSkillTree = tc.tree
			p, err := UserInfoBasicProbe(in)
			if err != nil {
				t.Fatal(err)
			}
			if got := p[247+len(name)]; got != tc.want {
				t.Fatalf("skill style byte = %#x, want %#x", got, tc.want)
			}
		})
	}
}

func TestSkillTreeSwitchWire(t *testing.T) {
	for _, tree := range []byte{0, 1} {
		got, err := DecodeSkillTreeSwitch([]byte{tree, 0, 0, 0})
		if err != nil || got != tree {
			t.Fatalf("decode %d: got=%d err=%v", tree, got, err)
		}
	}
	for _, bad := range [][]byte{{}, {2}, {0xff}, {0, 1}} {
		if _, err := DecodeSkillTreeSwitch(bad); err == nil {
			t.Fatalf("accepted invalid switch payload %x", bad)
		}
	}
	if !bytes.Equal(SkillTreeSwitchSuccess(0), []byte{1, 0}) || !bytes.Equal(SkillTreeSwitchSuccess(1), []byte{1, 1}) {
		t.Fatal("unexpected SkillTreeSwitchSuccess bytes")
	}
	if !bytes.Equal(SkillTreeSwitchSuccess(9), []byte{1, 0}) {
		t.Fatal("invalid tree did not clamp to 0")
	}
	if !bytes.Equal(SkillTreeSwitchRefusal(SkillTreeSwitchErrNotAllowed), []byte{0, 0x13, 0x00}) {
		t.Fatalf("unexpected refusal 0x13: %x", SkillTreeSwitchRefusal(SkillTreeSwitchErrNotAllowed))
	}
	if !bytes.Equal(SkillTreeSwitchRefusal(SkillTreeSwitchErrGeneric), []byte{0, 0x01, 0x00}) {
		t.Fatalf("unexpected refusal 1: %x", SkillTreeSwitchRefusal(SkillTreeSwitchErrGeneric))
	}
}

func TestSkillMutationTreeSelection(t *testing.T) {
	for _, tc := range []struct {
		raw      byte
		wantTree byte
		wantSel  bool
	}{
		{0, 0, false},
		{1, 1, false},
		{0xff, 0, true},
	} {
		p := []byte{tc.raw, 1, 46, 0, 0, 1, 0, 0, 0, 0}
		p = append(p, requestDigest(p)...)
		p = append(p, 0, 0)
		got, err := DecodeSkillPurchase(p)
		if err != nil || got.Tree != tc.wantTree || got.Selected != tc.wantSel {
			t.Fatalf("purchase raw=%#x: got=%+v err=%v", tc.raw, got, err)
		}
		m := []byte{tc.raw, 1, 3, 255, 255, 255, 255}
		m = append(m, requestDigest(m)...)
		m = append(m, 0, 0, 0, 0, 0)
		gm, err := DecodeSkillMove(m)
		if err != nil || gm.Tree != tc.wantTree || gm.Selected != tc.wantSel {
			t.Fatalf("move raw=%#x: got=%+v err=%v", tc.raw, gm, err)
		}
	}
	badBuy := []byte{2, 1, 46, 0, 0, 1, 0, 0, 0, 0}
	badBuy = append(badBuy, requestDigest(badBuy)...)
	badBuy = append(badBuy, 0, 0)
	if _, err := DecodeSkillPurchase(badBuy); err == nil {
		t.Fatal("accepted tree 2 purchase")
	}
	badMove := binary.LittleEndian.AppendUint32([]byte{2, 1, 3}, 0xffffffff)
	badMove = append(badMove, requestDigest(badMove)...)
	badMove = append(badMove, 0, 0, 0, 0, 0)
	if _, err := DecodeSkillMove(badMove); err == nil {
		t.Fatal("accepted tree 2 move")
	}
}
