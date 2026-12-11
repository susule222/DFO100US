package catalog

import "testing"

func TestBoostersAndDNLCatalog(t *testing.T) {
	bc, err := LoadBoosters("../../configs/us100/boosters.generated.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	for _, boxID := range []uint32{10333134, 10333147, 10334231, 10335324} {
		box, ok := bc.Boxes[boxID]
		if !ok || len(box.Groups) == 0 {
			t.Fatalf("expected DNL booster %d in boosters catalog", boxID)
		}
	}
	if bc.DNL == nil || len(bc.DNL.Items) < 400 || len(bc.DNL.GatherRewards) < 15 || len(bc.DNL.Obstacles) < 10 || len(bc.DNL.StorageTiers) < 8 {
		t.Fatalf("incomplete DNL metadata in boosters catalog: %+v", bc.DNL)
	}
	if !bc.DNL.IsSeal(490023875) {
		t.Fatal("expected 490023875 to be DNL seal")
	}
	if !bc.DNL.IsDNLBagItem(10332626) || !bc.DNL.IsDNLBagItem(10332522) {
		t.Fatal("expected seed/ingredient to be DNL bag item")
	}
	if bc.DNL.IsDNLBagItem(10333204) || bc.DNL.IsDNLBagItem(10332577) {
		t.Fatal("recipes/play point consumables must stay in Space 0 bag")
	}
	if bc.DNL.SeedCrops[10332626] != 10332583 {
		t.Fatalf("expected strawberry seed 10332626 -> crop 10332583, got %d", bc.DNL.SeedCrops[10332626])
	}
}
