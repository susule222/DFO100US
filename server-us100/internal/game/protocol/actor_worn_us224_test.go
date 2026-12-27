package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestActorWornUS224EntryEquipmentAndSuffix(t *testing.T) {
	var stats [EntryStatBlobUS100Size]byte
	skills := [2][]EntrySkill{{{ID: 179, Level: 2}}, {{ID: 55, Level: 1}}}
	known, e := UserInfoAdditionStatsWithSkillsUS100(10, EntryAdditionBlock{Level: 7}, stats[:], skills)
	if e != nil {
		t.Fatal(e)
	}
	w := []ActorWornUS224{
		{Slot: 8, Template: 42215, Avatar: true},
		{Slot: 9, Template: 501590378, Avatar: true},
		{Slot: 10, Template: 501600810, Avatar: true},
		{Slot: 19, Template: 20002, Durability: 42, Upgrade: 7},
		{Slot: 26, Template: 500990710, CreatureID: 7},
		{Slot: 31, Template: 100350001},
		{Slot: 33, Template: 100401044},
		{Slot: 0, Template: 39165, Avatar: true},
	}
	p, e := UserInfoAdditionWithWornUS224(10, EntryAdditionBlock{Level: 7}, stats[:], skills, w)
	if e != nil {
		t.Fatal(e)
	}
	const count = 42 + 89 + 1
	if !bytes.Equal(p[:count], known[:count]) || p[count] != byte(len(w)) {
		t.Fatal("actor/stats header changed")
	}
	i := count + 1
	// Offsets independently counted from the US224 compact actor row reader (0x1434eae00):
	//   - avatars (0..11, [item+0x828]<=0xb): 107 bytes (99 + 8B emblem/extra trailers)
	//   - creature (26, [item+0x828]==0x1a):  104 bytes (99 + 4B creatureID + 1B flag at offset +36)
	//   - ordinary & other special slots (12..25, 27..35): 99 bytes
	for _, v := range w {
		if p[i] != byte(v.Slot) || binary.LittleEndian.Uint32(p[i+1:]) != v.Template || p[i+9] != v.Upgrade || binary.LittleEndian.Uint16(p[i+10:]) != v.Durability {
			t.Fatal("identity or item data", v)
		}
		switch {
		case v.Avatar:
			i += 107
		case v.Slot == 26:
			if gotItemData := binary.LittleEndian.Uint32(p[i+5 : i+9]); gotItemData != v.CreatureID {
				t.Fatalf("slot 26 itemData: got %d, want %d", gotItemData, v.CreatureID)
			}
			if gotID := binary.LittleEndian.Uint32(p[i+36 : i+40]); gotID != v.CreatureID || p[i+40] != 0 {
				t.Fatalf("slot 26 creature block: got id=%d flag=%d, want id=%d flag=0", gotID, p[i+40], v.CreatureID)
			}
			i += 104
		default:
			i += 99
		}
	}
	if !bytes.Equal(p[i:], known[count+1:]) {
		t.Fatal("worn row consumed bytes from switches/skills or flags")
	}
	nilRows, e := UserInfoAdditionWithWornUS224(10, EntryAdditionBlock{Level: 7}, stats[:], skills, nil)
	if e != nil || !bytes.Equal(nilRows, known) {
		t.Fatal("empty character changed")
	}
	for _, bad := range [][]ActorWornUS224{{{Slot: 36, Template: 123}}, {{Slot: 0, Template: 1}}, {{Slot: 12, Template: 1, Avatar: true}}, {{Slot: 1, Template: 0, Avatar: true}}, {{Slot: 0, Template: 2, Avatar: true}, {Slot: 0, Template: 2, Avatar: true}}} {
		if _, e := appendActorWornUS224(nil, bad); e == nil {
			t.Fatal("unsupported persisted slots", bad)
		}
	}
}

func TestActorWornAndAppearanceCloneLookUS224(t *testing.T) {
	// 1. Mode-1 (appendActorWornUS224):
	//    - Non-aura avatar (slot 7): 107 bytes, CloneTemplate at row+24..28.
	//    - Aura avatar (slot 9) with CloneTemplate > 0: 111 bytes (+4B u32(0) emblem len at row+28..32).
	worn := []ActorWornUS224{
		{Slot: 7, Template: 42613, CloneTemplate: 101530876, Avatar: true},
		{Slot: 9, Template: 101590001, CloneTemplate: 501590378, Avatar: true},
	}
	raw, err := appendActorWornUS224(nil, worn)
	if err != nil {
		t.Fatal(err)
	}
	// 1B count + 107B slot7 + 111B slot9 + 13B shared tail = 232 bytes.
	if len(raw) != 1+107+111+13 {
		t.Fatalf("mode-1 worn len=%d want=%d", len(raw), 1+107+111+13)
	}
	row7 := raw[1 : 1+107]
	if got := binary.LittleEndian.Uint32(row7[24:28]); got != 101530876 {
		t.Fatalf("slot 7 mode-1 CloneTemplate=%d want=101530876", got)
	}
	row9 := raw[1+107 : 1+107+111]
	if got := binary.LittleEndian.Uint32(row9[24:28]); got != 501590378 {
		t.Fatalf("slot 9 mode-1 CloneTemplate=%d want=501590378", got)
	}
	if got := binary.LittleEndian.Uint32(row9[28:32]); got != 0 {
		t.Fatalf("slot 9 mode-1 extra emblem len=%d want=0", got)
	}

	// 2. Mode-0 / Mode-2 (appendAppearanceRowsV224):
	//    - Non-aura avatar (slot 7): 31 bytes, CloneItem at row+22..26.
	//    - Aura avatar (slot 9) with CloneItem > 0: 35 bytes (+4B u32(0) emblem len at row+26..30).
	app, err := appendAppearanceRowsV224(nil, []Equipment{
		{Slot: 7, Item: 42613, CloneItem: 101530876},
		{Slot: 9, Item: 101590001, CloneItem: 501590378},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(app) != 1+31+35 {
		t.Fatalf("mode-0 appearance len=%d want=%d", len(app), 1+31+35)
	}
	if got := binary.LittleEndian.Uint32(app[1+22 : 1+26]); got != 101530876 {
		t.Fatalf("slot 7 mode-0 CloneItem=%d want=101530876", got)
	}
	if got := binary.LittleEndian.Uint32(app[1+31+22 : 1+31+26]); got != 501590378 {
		t.Fatalf("slot 9 mode-0 CloneItem=%d want=501590378", got)
	}
	if got := binary.LittleEndian.Uint32(app[1+31+26 : 1+31+30]); got != 0 {
		t.Fatalf("slot 9 mode-0 extra emblem len=%d want=0", got)
	}
}

func TestActorWornCombatModifiersAndStatusRefreshUS224(t *testing.T) {
	if NotiBasePercentStatusRefresh != 33 {
		t.Fatalf("NotiBasePercentStatusRefresh=%d want=33", NotiBasePercentStatusRefresh)
	}
	if got := BasePercentStatusRefresh(); !bytes.Equal(got, []byte{100}) {
		t.Fatalf("BasePercentStatusRefresh=%x want=64", got)
	}

	baseItem := ActorWornUS224{
		Slot:       12,
		Template:   101010938,
		Durability: 45,
		Upgrade:    7,
	}
	baseRaw, err := appendActorWornUS224(nil, []ActorWornUS224{baseItem})
	if err != nil {
		t.Fatal(err)
	}

	modItem := baseItem
	modItem.SeparateUpgrade = 8
	modItem.EnchantCard = 490001234
	modItem.EnchantUpgrade = 2
	modItem.AmplifyType = 1
	modItem.AmplifyValue = 345
	modItem.RuneSockets = [3]byte{11, 22, 33}
	modItem.SortLocked = true
	modItem.MagicSeal = &ActorMagicSeal{
		Options: []ActorMagicSealOption{
			{ID: 5, Ratio1: 12, Ratio2: 34},
			{ID: 9, Ratio1: 56, Ratio2: 78},
		},
		RerollCount: 3,
	}
	modRaw, err := appendActorWornUS224(nil, []ActorWornUS224{modItem})
	if err != nil {
		t.Fatal(err)
	}

	// Verify SeparateUpgrade defaults to 0 on baseItem at row offset 42.
	if baseRaw[1+42] != 0 {
		t.Fatalf("baseItem SeparateUpgrade byte=%d want=0", baseRaw[1+42])
	}

	// Extra bytes vs zero-modifier item:
	// - 2 magic seal options * 3B + RerollCount (1B) + MagicSealExtraNone (1B) = +8B
	// - non-zero RuneSockets adds 5B payload after the u32(5) length = +5B
	wantDelta := 8 + 5
	if len(modRaw) != len(baseRaw)+wantDelta {
		t.Fatalf("modified worn len=%d want=%d (base=%d + %d)", len(modRaw), len(baseRaw)+wantDelta, len(baseRaw), wantDelta)
	}

	var wantEnchant [8]byte
	binary.LittleEndian.PutUint32(wantEnchant[0:4], 490001234)
	wantEnchant[4] = 2
	wantEnchant[5] = 1
	binary.LittleEndian.PutUint16(wantEnchant[6:8], 345)
	if !bytes.Contains(modRaw, wantEnchant[:]) {
		t.Fatalf("serialized EnchantCard/Upgrade/Amplify %x missing from %x", wantEnchant, modRaw)
	}

	wantMagicSeal := []byte{2, 5, 12, 34, 9, 56, 78, 3, MagicSealExtraNone}
	if !bytes.Contains(modRaw, wantMagicSeal) {
		t.Fatalf("serialized MagicSeal %x missing from %x", wantMagicSeal, modRaw)
	}

	wantRunes := []byte{5, 0, 0, 0, 11, 22, 33, 0, 0}
	if !bytes.Contains(modRaw, wantRunes) {
		t.Fatalf("serialized RuneSockets %x missing from %x", wantRunes, modRaw)
	}

	// SeparateUpgrade sits immediately after MagicSeal; SortLocked sits 5+4 bytes later.
	sealIdx := bytes.Index(modRaw, wantMagicSeal)
	if modRaw[sealIdx+len(wantMagicSeal)] != 8 {
		t.Fatalf("SeparateUpgrade byte=%d want=8", modRaw[sealIdx+len(wantMagicSeal)])
	}
	sortLockOffset := sealIdx + len(wantMagicSeal) + 5 + 4
	if modRaw[sortLockOffset] != 1 {
		t.Fatalf("SortLocked byte=%d want=1", modRaw[sortLockOffset])
	}
}

func TestUserInfoInspectMode3US224Layout(t *testing.T) {
	var stats [EntryStatBlobUS100Size]byte
	worn := []ActorWornUS224{
		{Slot: 12, Template: 100350001, Durability: 35, Upgrade: 10},
		{Slot: 7, Template: 42613, Avatar: true},
	}
	m3, err := UserInfoInspectMode3US224(20032, EntryAdditionBlock{Level: 100, Experience: 99999, Value19: 15420}, stats[:], [2][]EntrySkill{}, worn, "CrimsonGunClub")
	if err != nil {
		t.Fatalf("UserInfoInspectMode3US224: %v", err)
	}
	stamped := WithUserInfoContext(m3, [2]byte{1, 20})
	if stamped[0] != 3 || binary.LittleEndian.Uint16(stamped[1:3]) != 1 || stamped[3] != 1 || stamped[4] != 20 {
		t.Fatalf("Mode 3 header mismatch: %x", stamped[:5])
	}
	// Mode 3 reads 29B fixed header block (5..34), then u16 actorID (34..36), u64 exp (36..44), u32 statLen (44..48).
	if gotFame := binary.LittleEndian.Uint32(stamped[30:34]); gotFame != 15420 {
		t.Fatalf("Mode 3 fame=%d want=15420", gotFame)
	}
	if binary.LittleEndian.Uint16(stamped[34:36]) != 20032 {
		t.Fatalf("Mode 3 actorID=%d want=20032", binary.LittleEndian.Uint16(stamped[34:36]))
	}
	if gotExp := binary.LittleEndian.Uint64(stamped[36:44]); gotExp != 99999 {
		t.Fatalf("Mode 3 exp=%d want=99999", gotExp)
	}
	if gotBlobLen := binary.LittleEndian.Uint32(stamped[44:48]); gotBlobLen != EntryStatBlobUS100Size {
		t.Fatalf("Mode 3 statLen=%d want=%d", gotBlobLen, EntryStatBlobUS100Size)
	}
	// Mode 3 omits Mode 1's 3-byte switching inventory header: verify delta against exact section sizes.
	// Prefix up to end of statBlob + status(1) = 5(hdr) + 29(block) + 2(actor) + 8(exp) + 4(len) + 89(blob) + 1(status) = 138.
	// Worn: 1(count) + 99(weapon) + 107(avatar) + 13(appendActorWornUS224 shared tail) = 220.
	// Tail: 8(2*u32) + 1(0xff) + 2(2*treeCount=0) + 1(creatureFlag) + 17(0x143803050) +
	//       4(u32) + 6(0x143804430 hdr) + 4(strLen) + 14("CrimsonGunClub") + 2(u8+u8) + 4(u32) + 1(u8) = 64.
	wantLen := 138 + 220 + 64
	if len(stamped) != wantLen {
		t.Fatalf("Mode 3 length=%d want=%d", len(stamped), wantLen)
	}
	if !bytes.Contains(stamped, []byte("CrimsonGunClub")) {
		t.Fatalf("Mode 3 missing clubName string")
	}
}

func TestActorWornWithInsigniaGemsTalismansAndRunes(t *testing.T) {
	var stats [EntryStatBlobUS100Size]byte
	gems := [FlagGemSocketCount]uint32{90053, 90023, 90033, 90073}
	worn := []ActorWornUS224{
		{Slot: 31, Template: 100380058, Upgrade: 7, FlagGems: gems},
		{Slot: 33, Template: 100400736, RuneSockets: [3]byte{1, 3, 5}},
		{Slot: 34, Template: 100400737, RuneSockets: [3]byte{1, 3, 5}},
		{Slot: 35, Template: 100400738, RuneSockets: [3]byte{1, 3, 5}},
	}
	runes := []uint32{
		10329448, 10329456, 10329452,
		10329448, 10329456, 10329452,
		10329448, 10329456, 10329452,
		99999999, // extra 10th rune must be capped at 9
	}

	m1Base, err := UserInfoAdditionWithWornUS224(20032, EntryAdditionBlock{Level: 100}, stats[:], [2][]EntrySkill{}, worn)
	if err != nil {
		t.Fatal(err)
	}
	m1Runes, err := UserInfoAdditionWithWornAndRunesUS224(20032, EntryAdditionBlock{Level: 100}, stats[:], [2][]EntrySkill{}, worn, runes)
	if err != nil {
		t.Fatal(err)
	}
	if len(m1Runes) != len(m1Base)+9*4 {
		t.Fatalf("Mode 1 with 9 runes len=%d, want %d (+36 bytes)", len(m1Runes), len(m1Base)+9*4)
	}

	m3Base, err := UserInfoInspectMode3US224(20032, EntryAdditionBlock{Level: 100}, stats[:], [2][]EntrySkill{}, worn, "TestClub")
	if err != nil {
		t.Fatal(err)
	}
	m3Runes, err := UserInfoInspectMode3WithRunesUS224(20032, EntryAdditionBlock{Level: 100}, stats[:], [2][]EntrySkill{}, worn, runes, "TestClub")
	if err != nil {
		t.Fatal(err)
	}
	if len(m3Runes) != len(m3Base)+9*4 {
		t.Fatalf("Mode 3 with 9 runes len=%d, want %d (+36 bytes)", len(m3Runes), len(m3Base)+9*4)
	}

	wantGems, ok := EncodeFlagGems(gems)
	if !ok {
		t.Fatal("EncodeFlagGems returned false")
	}
	if !bytes.Contains(m3Runes, wantGems[:]) {
		t.Fatalf("Mode 3 missing encoded FlagGems %x", wantGems)
	}
	var wantRuneSeq [1 + 9*4]byte
	wantRuneSeq[0] = 9
	for i := 0; i < 9; i++ {
		binary.LittleEndian.PutUint32(wantRuneSeq[1+i*4:], runes[i])
	}
	if !bytes.Contains(m3Runes, wantRuneSeq[:]) {
		t.Fatalf("Mode 3 missing encoded 9-rune vector %x", wantRuneSeq)
	}
	if bytes.Contains(m3Runes, []byte{0x7f, 0x96, 0x98, 0x00}) { // 99999999 must not appear
		t.Fatalf("Mode 3 included >9 rune")
	}
}
