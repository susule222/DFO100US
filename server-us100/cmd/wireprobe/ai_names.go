package main

import (
	"fmt"
	"math/rand"
	"strings"
)

var (
	aiNamePrefixes = []string{
		"Shadow", "Crimson", "Frost", "Silver", "Storm", "Iron", "Dawn", "Dusk",
		"Astral", "Solar", "Lunar", "Azure", "Scarlet", "Silent", "Phantom", "Ember",
		"Glacier", "Thunder", "Tempest", "Golden", "Obsidian", "Velvet", "Cobalt", "Apex",
		"Void", "Blood", "Holy", "Dark", "Neon", "Rapid", "Noble", "Wild",
	}
	aiNameSuffixes = []string{
		"Blade", "Arc", "Nova", "Gun", "Walker", "Fist", "Dancer", "Breaker",
		"Guard", "Gazer", "Reaper", "Ranger", "Slayer", "Striker", "Sura", "Templar",
		"Monk", "Witch", "Knight", "Lancer", "Agent", "Soul", "Hunter", "Valkyrie",
		"Edge", "Spark", "Pulse", "Crest", "Fang", "Wing", "Heart", "Flare",
	}
	aiStandaloneNames = []string{
		"ShadowBlade", "CrimsonArc", "FrostNova", "SilverGun", "AradWalker",
		"StormFist", "MoonDancer", "DawnBreaker", "IronGuard", "StarGazer",
		"HendonTraveler", "WestCoastWind", "LorienMaster", "ElvengardHero", "SkyTowerKnight",
		"AsuraFlash", "BerserkFury", "RavenBullet", "SoulBender", "OvermindRay",
		"OmniDraw", "LauncherLaser", "CrusaderBuff", "SummonerPet", "SwordMajesty",
		"VagabondPetal", "DarkTemplar", "Lightbringer", "VanguardPike", "MistressSin",
		"StrikerKick", "BellatrixStar", "BrawlerBrick", "GrapplerSlam", "InfigherPunch",
		"SpitfireGrenade", "GlacialShards", "SwiftTempest", "BloodBatLord", "DemonSlayer",
		"HitmanWaltz", "SecretAgent", "Troubleshooter", "MikoTalisman", "Skirmisher",
		"DragonKnight", "ElvenKnight", "ChaosSovereign", "DarkKnightX", "CreatorRune",
		"AbyssSeeker", "EpicHunter", "CubeCraft", "KiriLover", "KlonterFriend",
		"SeriaGuardian", "GrandisBlade", "NortonAlchemist", "WindFeng", "DanjiLucky",
	}
)

// isValidAIName validates player names for US100's CP437 ReadString decoder
// (0x144f1d8a0 / global CodePage=437): only printable ASCII bytes render cleanly
// without mojibake, and length is kept within US100 UI bounds.
func isValidAIName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	n := len(name)
	if n == 0 || n > 18 {
		return false
	}
	for i := 0; i < n; i++ {
		if name[i] < 0x20 || name[i] > 0x7e {
			return false
		}
	}
	return true
}

func allAINameCandidates() []string {
	seen := make(map[string]bool, 512)
	out := make([]string, 0, 512)
	add := func(name string) {
		if !isValidAIName(name) || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, s := range aiStandaloneNames {
		add(s)
	}
	for _, p := range aiNamePrefixes {
		for _, s := range aiNameSuffixes {
			if p == s {
				continue
			}
			add(p + s)
		}
	}
	return out
}

// generateRandomAINames returns count unique, protocol-valid player names
// shuffled with seed. Every returned name satisfies US100 parseName constraints
// and is <= 18 UTF-8 bytes so it fits cleanly inside all Town/Party/Auction UI.
func generateRandomAINames(seed int64, count int) []string {
	if count <= 0 {
		return nil
	}
	rng := rand.New(rand.NewSource(seed))
	pool := allAINameCandidates()
	rng.Shuffle(len(pool), func(i, j int) {
		pool[i], pool[j] = pool[j], pool[i]
	})
	out := make([]string, 0, count)
	used := make(map[string]bool, count)
	for _, name := range pool {
		if len(out) >= count {
			break
		}
		used[name] = true
		out = append(out, name)
	}
	for len(out) < count {
		name := randomAIPlayerName(rng, used)
		out = append(out, name)
	}
	return out
}

// randomAIPlayerName picks an unused random AI player name (<= 18 UTF-8 bytes)
// and marks it in used when used != nil.
func randomAIPlayerName(rng *rand.Rand, used map[string]bool) string {
	if rng == nil {
		rng = rand.New(rand.NewSource(1))
	}
	for attempt := 0; attempt < 64; attempt++ {
		var cand string
		switch rng.Intn(4) {
		case 0:
			cand = aiStandaloneNames[rng.Intn(len(aiStandaloneNames))]
		case 1, 2:
			p := aiNamePrefixes[rng.Intn(len(aiNamePrefixes))]
			s := aiNameSuffixes[rng.Intn(len(aiNameSuffixes))]
			if p != s {
				cand = p + s
			}
		case 3:
			p := aiNamePrefixes[rng.Intn(len(aiNamePrefixes))]
			cand = fmt.Sprintf("%s%02d", p, 10+rng.Intn(90))
		}
		if !isValidAIName(cand) {
			continue
		}
		if used != nil && used[cand] {
			continue
		}
		if used != nil {
			used[cand] = true
		}
		return cand
	}
	for seq := 100; seq < 99999; seq++ {
		cand := fmt.Sprintf("AradHero%d", seq)
		if !isValidAIName(cand) {
			continue
		}
		if used != nil && used[cand] {
			continue
		}
		if used != nil {
			used[cand] = true
		}
		return cand
	}
	return "AradHero01"
}
