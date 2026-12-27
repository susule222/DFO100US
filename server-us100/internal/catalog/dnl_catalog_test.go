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
	if len(bc.DNL.Recipes) != 119 {
		t.Fatalf("expected 119 DNL recipes, got %d", len(bc.DNL.Recipes))
	}
	if len(bc.DNL.Buildings) < 8 || len(bc.DNL.Buildings[5].Levels) != 20 {
		t.Fatalf("expected DNL buildings with landmark 20 levels, got %+v", bc.DNL.Buildings[5])
	}
	if len(bc.DNL.NPCIDs) != 29 || len(bc.DNL.NPCIntimacy) == 0 {
		t.Fatalf("expected 29 DNL NPCs & intimacy tables, got npcs=%d intimacy=%d", len(bc.DNL.NPCIDs), len(bc.DNL.NPCIntimacy))
	}
	if len(bc.DNL.Missions) != 21 || len(bc.DNL.DefaultMissions) != 3 {
		t.Fatalf("expected 21 DNL missions & 3 defaults, got %d / %v", len(bc.DNL.Missions), bc.DNL.DefaultMissions)
	}
	if len(bc.DNL.FishPool) != 16 {
		t.Fatalf("expected 16 DNL fish in pool, got %d", len(bc.DNL.FishPool))
	}
	if len(bc.DNL.ThemeByLinked["bg"]) != 16 || len(bc.DNL.ThemeByLinked["tile"]) != 10 || len(bc.DNL.ThemeByLinked["weather"]) != 8 {
		t.Fatalf("unexpected theme_by_linked counts: %+v", bc.DNL.ThemeByLinked)
	}
}
