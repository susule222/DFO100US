package character

import (
	"bytes"
	"encoding/json"
	"testing"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestEntryAdditionStatsUS100SerializesFullWornModifiers(t *testing.T) {
	baseState, err := json.Marshal(State{
		Level: 50,
		Attributes: map[string]float32{
			"[hp max]": 1000,
			"[mp max]": 500,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		WornAvatars: []inventory.BagEquipment{
			{
				Slot:       7,
				Template:   42613,
				Durability: 1,
				SortLocked: true,
			},
		},
		Worn: []inventory.BagEquipment{
			{
				Slot:         12,
				Template:     101010938,
				Durability:   45,
				Upgrade:      7,
				AmplifyType:  1,
				AmplifyValue: 88,
				RuneSockets:  [3]byte{3, 5, 7},
				MagicSeal: &inventory.MagicSealState{
					Options: []inventory.MagicSealOption{
						{ID: 4, Ratio1: 11, Ratio2: 22},
					},
					RerollCount: 2,
				},
				SortLocked: true,
			},
		},
	}
	stateWithBag, err := inventory.SaveBag(baseState, bag)
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{
		ID:     9,
		WireID: 123,
		State:  stateWithBag,
	}

	got, err := (*Service)(nil).EntryAdditionStatsUS100(role)
	if err != nil {
		t.Fatal(err)
	}

	// Verify AmplifyType(1)+AmplifyValue(88), MagicSeal(1,4,11,22,2,0xff),
	// and RuneSockets(len=5, [3,5,7,0,0]) survive end-to-end into NOTI 2 mode 1.
	wantAmp := []byte{0, 1, 88, 0}
	if !bytes.Contains(got, wantAmp) {
		t.Fatalf("Amplify bytes %x missing from NOTI 2 payload", wantAmp)
	}
	wantSeal := []byte{1, 4, 11, 22, 2, protocol.MagicSealExtraNone}
	if !bytes.Contains(got, wantSeal) {
		t.Fatalf("MagicSeal bytes %x missing from NOTI 2 payload", wantSeal)
	}
	wantRunes := []byte{5, 0, 0, 0, 3, 5, 7, 0, 0}
	if !bytes.Contains(got, wantRunes) {
		t.Fatalf("RuneSockets bytes %x missing from NOTI 2 payload", wantRunes)
	}
}
