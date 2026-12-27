package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

const mcBasePath = "contents/2022/110levelextensionsystem/monstercollection/"

func decodeCOS(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		raw = raw[2:]
	}
	// .cos scripts in US100 inner PVF are plain UTF-16LE text.
	if len(raw) >= 4 && raw[1] == 0 && raw[3] == 0 {
		n := len(raw) / 2
		u := make([]uint16, n)
		for i := 0; i < n; i++ {
			u[i] = binary.LittleEndian.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u))
	}
	return string(raw)
}

func readCOS(a *pvf.Archive, name string) (string, error) {
	raw, err := a.ReadRaw(mcBasePath + name)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", name, err)
	}
	s := decodeCOS(raw)
	s = strings.ReplaceAll(s, "\x00", "")
	return s, nil
}

func extractBlocks(text, openTag, closeTag string) []string {
	var out []string
	pos := 0
	for {
		i := strings.Index(text[pos:], openTag)
		if i < 0 {
			break
		}
		start := pos + i + len(openTag)
		j := strings.Index(text[start:], closeTag)
		if j < 0 {
			break
		}
		out = append(out, text[start:start+j])
		pos = start + j + len(closeTag)
	}
	return out
}

var (
	reInt = regexp.MustCompile(`\d+`)
	reTag = regexp.MustCompile(`<[^>]+>`)
	reBtk = regexp.MustCompile("`([^`]*)`")
)

func parseUintList(s string) []uint32 {
	matches := reInt.FindAllString(s, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]uint32, 0, len(matches))
	for _, m := range matches {
		v, err := strconv.ParseUint(m, 10, 32)
		if err == nil {
			out = append(out, uint32(v))
		}
	}
	return out
}

func parseFirstUintAfter(block, tag string) uint32 {
	i := strings.Index(block, tag)
	if i < 0 {
		return 0
	}
	rest := block[i+len(tag):]
	m := reInt.FindString(rest)
	if m == "" {
		return 0
	}
	v, _ := strconv.ParseUint(m, 10, 32)
	return uint32(v)
}

func parseLineAfter(block, tag string) string {
	i := strings.Index(block, tag)
	if i < 0 {
		return ""
	}
	rest := block[i+len(tag):]
	if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
		rest = rest[:nl]
	}
	return strings.TrimSpace(rest)
}

func parseGroups(groupText, rewardText string) ([]catalog.MonsterCollectionGroup, error) {
	// Parse category mapping from [group list]
	groupCat := map[uint32]uint32{}
	listBlocks := extractBlocks(groupText, "[group list]", "[/group list]")
	if len(listBlocks) > 0 {
		for _, gblk := range extractBlocks(listBlocks[0], "[groups]", "[/groups]") {
			catIdx := parseFirstUintAfter(gblk, "[index]")
			for _, nosBlk := range extractBlocks(gblk, "[groups no]", "[/groups no]") {
				for _, gno := range parseUintList(nosBlk) {
					groupCat[gno] = catIdx
				}
			}
		}
	}

	// Parse rewards.cos
	rewardsByGroup := map[uint32][]catalog.MonsterCollectionRewardTier{}
	for _, rblk := range extractBlocks(rewardText, "[reward]", "[/reward]") {
		gno := parseFirstUintAfter(rblk, "[group no]")
		valBlocks := extractBlocks(rblk, "[values]", "[/values]")
		if gno == 0 || len(valBlocks) == 0 {
			continue
		}
		nums := parseUintList(valBlocks[0])
		var tiers []catalog.MonsterCollectionRewardTier
		for i := 0; i+2 < len(nums); i += 3 {
			tiers = append(tiers, catalog.MonsterCollectionRewardTier{
				Index:         uint16(len(tiers) + 1),
				RequiredStars: nums[i],
				ItemID:        nums[i+1],
				Count:         nums[i+2],
			})
		}
		rewardsByGroup[gno] = tiers
	}

	// Parse [group info]
	infoBlocks := extractBlocks(groupText, "[group info]", "[/group info]")
	if len(infoBlocks) == 0 {
		return nil, fmt.Errorf("missing [group info] in group.cos")
	}
	var groups []catalog.MonsterCollectionGroup
	for _, gblk := range extractBlocks(infoBlocks[0], "[group]", "[/group]") {
		gno := parseFirstUintAfter(gblk, "[no]")
		if gno == 0 {
			continue
		}
		titleLine := parseLineAfter(gblk, "[title]")
		areaLine := parseLineAfter(gblk, "[area]")
		titleKey := reTag.FindString(titleLine)
		areaKey := reTag.FindString(areaLine)
		var colls []uint32
		for _, cblk := range extractBlocks(gblk, "[collection no]", "[/collection no]") {
			colls = append(colls, parseUintList(cblk)...)
		}
		rewardNo := parseFirstUintAfter(gblk, "[reward no]")
		groups = append(groups, catalog.MonsterCollectionGroup{
			No:            gno,
			CategoryIndex: groupCat[gno],
			TitleKey:      titleKey,
			AreaKey:       areaKey,
			CollectionNos: colls,
			RewardNo:      rewardNo,
			Rewards:       rewardsByGroup[rewardNo],
		})
	}
	return groups, nil
}

func parseCollections(monsterText string) ([]catalog.MonsterCollectionEntry, error) {
	var out []catalog.MonsterCollectionEntry
	for _, cblk := range extractBlocks(monsterText, "[collection]", "[/collection]") {
		no := parseFirstUintAfter(cblk, "[no]")
		if no == 0 {
			continue
		}
		gno := parseFirstUintAfter(cblk, "[group no]")
		dropNo := parseFirstUintAfter(cblk, "[drop item data unique no]")
		tag := ""
		if m := reBtk.FindStringSubmatch(parseLineAfter(cblk, "[monster tag]")); len(m) == 2 {
			tag = strings.TrimSpace(m[1])
		}
		var grades []catalog.MonsterCollectionGradeReq
		if gblks := extractBlocks(cblk, "[grades]", "[/grades]"); len(gblks) > 0 {
			nums := parseUintList(gblks[0])
			for i := 0; i+2 < len(nums); i += 3 {
				grades = append(grades, catalog.MonsterCollectionGradeReq{
					CurGrade:      nums[i],
					PieceNo:       nums[i+1],
					RequiredCount: nums[i+2],
				})
			}
		}
		var monsters []uint32
		if mblks := extractBlocks(cblk, "[monsters]", "[/monsters]"); len(mblks) > 0 {
			monsters = parseUintList(mblks[0])
		}
		var dungeons []uint32
		if dblks := extractBlocks(cblk, "[dungeons]", "[/dungeons]"); len(dblks) > 0 {
			dungeons = parseUintList(dblks[0])
		}
		out = append(out, catalog.MonsterCollectionEntry{
			No:         no,
			GroupNo:    gno,
			Tag:        tag,
			Grades:     grades,
			Monsters:   monsters,
			Dungeons:   dungeons,
			DropItemNo: dropNo,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no [collection] blocks parsed from monster.cos")
	}
	return out, nil
}

func parsePieces(piecesText string) ([]catalog.MonsterCollectionPiece, error) {
	var out []catalog.MonsterCollectionPiece
	for _, pblk := range extractBlocks(piecesText, "[piece]", "[/piece]") {
		no := parseFirstUintAfter(pblk, "[no]")
		if no == 0 {
			continue
		}
		grade := parseFirstUintAfter(pblk, "[grades]")
		collNo := parseFirstUintAfter(pblk, "[collection no]")
		invenIdx := parseFirstUintAfter(pblk, "[inven slot index]")
		linked := parseUintList(parseLineAfter(pblk, "[linked stackable item index]"))

		var refineRewards []uint32
		var refineReturnRate, refineCost uint32
		if rblks := extractBlocks(pblk, "[refine]", "[/refine]"); len(rblks) > 0 {
			rb := rblks[0]
			for _, id := range parseUintList(parseLineAfter(rb, "[reward item index]")) {
				if id > 0 {
					refineRewards = append(refineRewards, id)
				}
			}
			refineReturnRate = parseFirstUintAfter(rb, "[return cost rate]")
			refineCost = parseFirstUintAfter(rb, "[cost]")
		}

		var decompReturnRate, decompCost uint32
		if dblks := extractBlocks(pblk, "[decomposition]", "[/decomposition]"); len(dblks) > 0 {
			db := dblks[0]
			decompReturnRate = parseFirstUintAfter(db, "[lower grade item return rate]")
			decompCost = parseFirstUintAfter(db, "[cost]")
		}

		out = append(out, catalog.MonsterCollectionPiece{
			No:                   no,
			Grade:                grade,
			CollectionNo:         collNo,
			LinkedStackables:     linked,
			RefineRewardItems:    refineRewards,
			RefineReturnCostRate: refineReturnRate,
			RefineCost:           refineCost,
			DecomposeReturnRate:  decompReturnRate,
			DecomposeCost:        decompCost,
			InvenSlotIndex:       invenIdx,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no [piece] blocks parsed from pieces.cos")
	}
	return out, nil
}

func main() {
	source := flag.String("source", "", "source inner PVF path")
	output := flag.String("output", filepath.Join("configs", "us100", "monster_collection.generated.json"), "output JSON path")
	flag.Parse()

	if *source == "" {
		log.Fatal("missing -source")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	groupText, err := readCOS(a, "group.cos")
	if err != nil {
		log.Fatal(err)
	}
	rewardText, err := readCOS(a, "rewards.cos")
	if err != nil {
		log.Fatal(err)
	}
	monsterText, err := readCOS(a, "monster.cos")
	if err != nil {
		log.Fatal(err)
	}
	piecesText, err := readCOS(a, "pieces.cos")
	if err != nil {
		log.Fatal(err)
	}

	groups, err := parseGroups(groupText, rewardText)
	if err != nil {
		log.Fatal(err)
	}
	collections, err := parseCollections(monsterText)
	if err != nil {
		log.Fatal(err)
	}
	pieces, err := parsePieces(piecesText)
	if err != nil {
		log.Fatal(err)
	}

	snap := a.Snapshot()
	cat := catalog.MonsterCollectionCatalog{
		Source:      snap.Checksum,
		Groups:      groups,
		Collections: collections,
		Pieces:      pieces,
	}
	cat.BuildMonsterCollectionIndex()

	if err := os.MkdirAll(filepath.Dir(*output), 0755); err != nil {
		log.Fatal(err)
	}
	raw, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*output, raw, 0644); err != nil {
		log.Fatal(err)
	}

	rewardCount := 0
	for _, g := range groups {
		rewardCount += len(g.Rewards)
	}
	log.Printf("monster collection imported: groups=%d rewards=%d collections=%d pieces=%d linked_stackables=%d output=%s",
		len(groups), rewardCount, len(collections), len(pieces), cat.MonsterCollectionStackableCount(), *output)
}
