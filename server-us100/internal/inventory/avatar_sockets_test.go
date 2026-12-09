package inventory

import (
	"encoding/json"
	"testing"

	"dfolan/internal/game/protocol"
)

func TestDefaultAvatarEmblemSocketsAllKinds(t *testing.T) {
	tests := []struct {
		name     string
		template uint32
		want     protocol.AvatarEmblemSockets
	}{
		{
			name:     "Hat Rare Clone (2x Red)",
			template: 42601,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorRed},
				{Color: protocol.EmblemColorRed},
			},
		},
		{
			name:     "Hair Rare Clone (2x Red)",
			template: 42603,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorRed},
				{Color: protocol.EmblemColorRed},
			},
		},
		{
			name:     "Hat Normal (2x Red)",
			template: 39165,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorRed},
				{Color: protocol.EmblemColorRed},
			},
		},
		{
			name:     "Face Rare Clone (2x Yellow)",
			template: 42605,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorYellow},
				{Color: protocol.EmblemColorYellow},
			},
		},
		{
			name:     "Breast Rare Clone (2x Yellow)",
			template: 42607,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorYellow},
				{Color: protocol.EmblemColorYellow},
			},
		},
		{
			name:     "Rare Clone Coat (1x Platinum + 2x Green)",
			template: 42609,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorPlatinum},
				{Color: protocol.EmblemColorGreen},
				{Color: protocol.EmblemColorGreen},
			},
		},
		{
			name:     "Rare Clone Pants (1x Platinum + 2x Green)",
			template: 42611,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorPlatinum},
				{Color: protocol.EmblemColorGreen},
				{Color: protocol.EmblemColorGreen},
			},
		},
		{
			name:     "Waist Rare Clone (2x Blue)",
			template: 42613,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorBlue},
				{Color: protocol.EmblemColorBlue},
			},
		},
		{
			name:     "Shoes Rare Clone (2x Blue)",
			template: 42615,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorBlue},
				{Color: protocol.EmblemColorBlue},
			},
		},
		{
			name:     "Aura Avatar (2x Multi)",
			template: 501590378,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorMulti},
				{Color: protocol.EmblemColorMulti},
			},
		},
		{
			name:     "Rare Weapon Clone Avatar (2x Multi)",
			template: 101600262,
			want: protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorMulti},
				{Color: protocol.EmblemColorMulti},
			},
		},
		{
			name:     "Skin Avatar starts with 0 sockets (for CMD 206)",
			template: 42215,
			want:     protocol.AvatarEmblemSockets{},
		},
		{
			name:     "Normal Weapon Avatar starts with 0 sockets",
			template: 501600810,
			want:     protocol.AvatarEmblemSockets{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DefaultAvatarEmblemSockets(tc.template)
			if got != tc.want {
				t.Fatalf("DefaultAvatarEmblemSockets(%d) = %+v, want %+v", tc.template, got, tc.want)
			}
		})
	}
}

func TestAddAvatarsAndReadBagBackfillEmblemSockets(t *testing.T) {
	// 1. AddAvatars populates native default sockets for non-skin avatars and leaves Skin Avatar nil.
	bag := Bag{Version: "ordinary-bag-v1"}
	bag, slots, err := bag.AddAvatars([]uint32{42609, 42215, 501590378})
	if err != nil || len(slots) != 3 {
		t.Fatalf("AddAvatars: slots=%v err=%v", slots, err)
	}
	if bag.Avatars[0].AvatarEmblems()[0].Color != protocol.EmblemColorPlatinum ||
		bag.Avatars[0].AvatarEmblems()[1].Color != protocol.EmblemColorGreen ||
		bag.Avatars[0].AvatarEmblems()[2].Color != protocol.EmblemColorGreen {
		t.Fatalf("Rare Clone Coat sockets = %+v", bag.Avatars[0].AvatarEmblems())
	}
	if bag.Avatars[1].EmblemSockets != nil || bag.Avatars[1].AvatarEmblems().HasAny() {
		t.Fatalf("Skin Avatar should start with nil/empty sockets, got %+v", bag.Avatars[1].EmblemSockets)
	}
	if bag.Avatars[2].AvatarEmblems()[0].Color != protocol.EmblemColorMulti ||
		bag.Avatars[2].AvatarEmblems()[1].Color != protocol.EmblemColorMulti {
		t.Fatalf("Aura sockets = %+v", bag.Avatars[2].AvatarEmblems())
	}

	// 2. ReadBag backfills legacy saved avatars (without emblem_sockets JSON field)
	// while preserving already-socketed emblems and opened Skin Avatar sockets.
	customSkinSockets := protocol.AvatarEmblemSockets{
		{Color: protocol.EmblemColorMulti, Emblem: 2500001},
		{Color: protocol.EmblemColorMulti},
	}
	legacyState, err := json.Marshal(map[string]any{
		"inventory": map[string]any{
			"version": "ordinary-bag-v1",
			"avatars": []map[string]any{
				{"slot": 0, "template": 42605}, // Face -> 2x Yellow
				{"slot": 1, "template": 42215}, // Skin unopened -> stays nil
				{"slot": 2, "template": 42215, "emblem_sockets": customSkinSockets},
			},
			"worn_avatars": []map[string]any{
				{"slot": 4, "template": 42609}, // Rare Clone Coat -> Platinum + 2x Green
				{"slot": 10, "template": 501590378},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal legacy state: %v", err)
	}
	loaded, err := ReadBag(legacyState)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	if loaded.Avatars[0].AvatarEmblems()[0].Color != protocol.EmblemColorYellow ||
		loaded.Avatars[0].AvatarEmblems()[1].Color != protocol.EmblemColorYellow {
		t.Fatalf("backfilled Face sockets = %+v, want 2x Yellow", loaded.Avatars[0].AvatarEmblems())
	}
	if loaded.Avatars[1].AvatarEmblems().HasAny() {
		t.Fatalf("unopened Skin Avatar should stay empty, got %+v", loaded.Avatars[1].AvatarEmblems())
	}
	if loaded.Avatars[2].AvatarEmblems() != customSkinSockets {
		t.Fatalf("existing socketed Skin Avatar overwritten: got %+v, want %+v", loaded.Avatars[2].AvatarEmblems(), customSkinSockets)
	}
	if loaded.WornAvatars[0].AvatarEmblems()[0].Color != protocol.EmblemColorPlatinum ||
		loaded.WornAvatars[0].AvatarEmblems()[1].Color != protocol.EmblemColorGreen ||
		loaded.WornAvatars[0].AvatarEmblems()[2].Color != protocol.EmblemColorGreen {
		t.Fatalf("backfilled worn Rare Clone Coat sockets = %+v", loaded.WornAvatars[0].AvatarEmblems())
	}
	if loaded.WornAvatars[1].AvatarEmblems()[0].Color != protocol.EmblemColorMulti {
		t.Fatalf("backfilled worn Aura sockets = %+v", loaded.WornAvatars[1].AvatarEmblems())
	}
}

func TestMigrateDeadCNSocketGenerators(t *testing.T) {
	state, err := json.Marshal(map[string]any{
		"inventory": map[string]any{
			"version": "ordinary-bag-v1",
			"items": []map[string]any{
				{"slot": 72, "Template": 490022744, "Amount": 11},
				{"slot": 73, "Template": 490708923, "Amount": 1},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	bag, err := ReadBag(state)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	var total uint32
	for _, it := range bag.Items {
		if it.Template != USSkinAvatarSocketGenerator {
			t.Fatalf("expected all dead CN generators migrated to %d, got %+v", USSkinAvatarSocketGenerator, it)
		}
		if it.Amount > USSkinAvatarSocketGeneratorStackLimit {
			t.Fatalf("stack exceeds limit %d: %+v", USSkinAvatarSocketGeneratorStackLimit, it)
		}
		total += it.Amount
	}
	if total != 12 || len(bag.Items) != 3 {
		t.Fatalf("expected 3 stacks totaling 12 of %d, got %+v", USSkinAvatarSocketGenerator, bag.Items)
	}
}
