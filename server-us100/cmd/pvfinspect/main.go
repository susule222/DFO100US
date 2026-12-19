// pvfinspect reads source data and writes an index or one requested text entry.
package main

import (
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func main() {
	source := flag.String("source", "", "source PVF, opened read-only")
	out := flag.String("output", "runtime/pvf", "output directory")
	find := flag.String("find", "character/", "case-insensitive path substring")
	prefix := flag.Bool("prefix", false, "match only paths starting with find")
	suffix := flag.String("suffix", "", "optional case-insensitive archive path suffix")
	file := flag.String("file", "", "exact entry to read")
	files := flag.String("files", "", "comma separated exact entries, exported with raw bytes and hashes")
	tokens := flag.Bool("tokens", false, "export all typed cells for each requested script, including unknown types")
	index := flag.Bool("index", false, "write matches.json (can be hundreds of MB on large archives; off by default)")
	intFilter := flag.String("match-integer", "", "retain typed compiled scripts containing any of these comma-separated int32 values")
	maxMatches := flag.Int("max-matches", 1000, "cap for matches.json rows when -index is on")
	equipMeta := flag.Bool("equip-meta", false, "write equip_meta.json for all equipment/character and title entries")
	flag.Parse()
	values := map[int32]bool{}
	if *intFilter != "" {
		for _, field := range strings.Split(*intFilter, ",") {
			n, err := strconv.ParseInt(field, 10, 32)
			if err != nil {
				log.Fatalf("invalid -match-integer %q", field)
			}
			values[int32(n)] = true
		}
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	if err = os.MkdirAll(*out, 0700); err != nil {
		log.Fatal(err)
	}
	b, _ := json.MarshalIndent(a.Snapshot(), "", "  ")
	if err = os.WriteFile(filepath.Join(*out, "archive.json"), b, 0600); err != nil {
		log.Fatal(err)
	}
	if *equipMeta {
		type equipMetaRow struct {
			ID                 uint32 `json:"id"`
			Path               string `json:"p"`
			PartSetIndex       int32  `json:"psi,omitempty"`
			EffectPartSetIndex int32  `json:"epsi,omitempty"`
			MinLevel           int32  `json:"lv,omitempty"`
			Rarity             int32  `json:"rar"`
			Durability         int32  `json:"dur,omitempty"`
			EquipType          string `json:"et,omitempty"`
			AttachType         string `json:"at,omitempty"`
			CustomAni          string `json:"ani,omitempty"`
		}
		lst, lerr := catalog.ReadScript(a, "list/equipment.lst")
		if lerr != nil {
			log.Fatal(lerr)
		}
		entries, lerr := catalog.ParseIndex(lst.Cells)
		if lerr != nil {
			log.Fatal(lerr)
		}
		rows := make([]equipMetaRow, 0, len(entries))
		for _, ent := range entries {
			cells, cerr := a.Tokens(ent.Path)
			if cerr != nil {
				continue
			}
			m := equipMetaRow{
				ID:   ent.ID,
				Path: strings.ToLower(strings.ReplaceAll(ent.Path, "\\", "/")),
			}
			for i := 0; i < len(cells); i++ {
				if cells[i].Type != 3 || i+1 >= len(cells) {
					continue
				}
				switch cells[i].Text {
				case "[part set index]":
					if cells[i+1].Type == 0 {
						m.PartSetIndex = cells[i+1].Value
					}
				case "[effect part set index]":
					if cells[i+1].Type == 0 {
						m.EffectPartSetIndex = cells[i+1].Value
					}
				case "[minimum level]":
					if cells[i+1].Type == 0 {
						m.MinLevel = cells[i+1].Value
					}
				case "[rarity]":
					if cells[i+1].Type == 0 {
						m.Rarity = cells[i+1].Value
					}
				case "[durability]":
					if cells[i+1].Type == 0 {
						m.Durability = cells[i+1].Value
					}
				case "[equipment type]":
					if cells[i+1].Type == 6 {
						m.EquipType = cells[i+1].Text
					}
				case "[attach type]":
					if cells[i+1].Type == 6 {
						m.AttachType = cells[i+1].Text
					}
				case "[custom animation]":
					if cells[i+1].Type == 6 {
						m.CustomAni = cells[i+1].Text
					}
				}
			}
			switch {
			case m.EquipType == "[weapon]", m.EquipType == "[coat]", m.EquipType == "[shoulder]",
				m.EquipType == "[pants]", m.EquipType == "[shoes]", m.EquipType == "[waist]",
				m.EquipType == "[amulet]", m.EquipType == "[wrist]", m.EquipType == "[ring]",
				m.EquipType == "[support]", m.EquipType == "[magic stone]", m.EquipType == "[earring]",
				m.EquipType == "[title name]",
				strings.HasSuffix(m.EquipType, " avatar]"):
				rows = append(rows, m)
			}
		}
		validPartSets := map[int32]bool{}
		if epsCells, epErr := a.Tokens("etc/equipmentpartset.etc"); epErr != nil {
			log.Fatal(epErr)
		} else {
			for i := 0; i+2 < len(epsCells); i++ {
				if epsCells[i].Type == 3 && epsCells[i].Text == "[equipment part set]" &&
					epsCells[i+1].Type == 0 && epsCells[i+2].Type == 6 {
					psi := epsCells[i+1].Value
					relPath := strings.ToLower(strings.TrimLeft(strings.ReplaceAll(epsCells[i+2].Text, "\\", "/"), "/"))
					checkPath := relPath
					if !strings.HasPrefix(checkPath, "equipment/") {
						checkPath = "equipment/" + relPath
					}
					if _, exists := a.FindFile(checkPath); psi > 0 && exists {
						validPartSets[psi] = true
					}
				}
			}
		}
		validPartSetIDs := make([]int32, 0, len(validPartSets))
		for psi := range validPartSets {
			validPartSetIDs = append(validPartSetIDs, psi)
		}
		sort.Slice(validPartSetIDs, func(i, j int) bool {
			return validPartSetIDs[i] < validPartSetIDs[j]
		})
		validRaw, verr := json.Marshal(validPartSetIDs)
		if verr != nil {
			log.Fatal(verr)
		}
		if verr = os.WriteFile(filepath.Join(*out, "valid_partsets.json"), validRaw, 0600); verr != nil {
			log.Fatal(verr)
		}
		validAddEffects := map[int32]bool{}
		if aelCells, aelErr := a.Tokens("etc/additionaleffectlist.etc"); aelErr == nil {
			inEffect := false
			inAnim := false
			curID := int32(0)
			animCount := 0
			animOK := true
			flushEffect := func() {
				if inEffect && curID > 0 && animCount > 0 && animOK {
					validAddEffects[curID] = true
				}
				inEffect = false
				inAnim = false
				curID = 0
				animCount = 0
				animOK = true
			}
			for i := 0; i < len(aelCells); i++ {
				c := aelCells[i]
				if c.Type == 3 {
					switch c.Text {
					case "[effect]":
						flushEffect()
						inEffect = true
					case "[/effect]":
						flushEffect()
					case "[index]":
						if inEffect && i+1 < len(aelCells) && aelCells[i+1].Type == 0 {
							curID = aelCells[i+1].Value
						}
					case "[animation]":
						if inEffect {
							inAnim = true
						}
					case "[/animation]":
						inAnim = false
					default:
						inAnim = false
					}
					continue
				}
				if inEffect && inAnim && c.Type == 6 {
					aniPath := strings.ToLower(strings.TrimLeft(strings.ReplaceAll(c.Text, "\\", "/"), "/"))
					if strings.HasSuffix(aniPath, ".ani") {
						animCount++
						if _, exists := a.FindFile(aniPath); !exists {
							animOK = false
						}
					}
				}
			}
			flushEffect()
		}
		validEffectPartSets := map[int32]bool{}
		if eesCells, eesErr := a.Tokens("etc/equipmenteffectset.etc"); eesErr == nil {
			for i := 0; i+2 < len(eesCells); i++ {
				if eesCells[i].Type == 3 && eesCells[i].Text == "[effect equipment part set]" &&
					eesCells[i+1].Type == 0 && eesCells[i+2].Type == 6 {
					epsi := eesCells[i+1].Value
					if epsi <= 0 {
						continue
					}
					relPath := strings.ToLower(strings.TrimLeft(strings.ReplaceAll(eesCells[i+2].Text, "\\", "/"), "/"))
					checkPath := relPath
					if !strings.HasPrefix(checkPath, "equipment/") {
						checkPath = "equipment/" + relPath
					}
					if _, exists := a.FindFile(checkPath); !exists {
						continue
					}
					pCells, pErr := a.Tokens(checkPath)
					if pErr != nil {
						continue
					}
					ok := true
					for j := 0; j < len(pCells); j++ {
						if pCells[j].Type == 3 && pCells[j].Text == "[additional effect index]" {
							for k := j + 1; k < len(pCells) && pCells[k].Type == 0; k++ {
								if !validAddEffects[pCells[k].Value] {
									ok = false
									break
								}
							}
							if !ok {
								break
							}
						}
					}
					if ok {
						validEffectPartSets[epsi] = true
					}
				}
			}
		}
		validEffectPartSetIDs := make([]int32, 0, len(validEffectPartSets))
		for epsi := range validEffectPartSets {
			validEffectPartSetIDs = append(validEffectPartSetIDs, epsi)
		}
		sort.Slice(validEffectPartSetIDs, func(i, j int) bool {
			return validEffectPartSetIDs[i] < validEffectPartSetIDs[j]
		})
		validEffRaw, veErr := json.Marshal(validEffectPartSetIDs)
		if veErr != nil {
			log.Fatal(veErr)
		}
		if veErr = os.WriteFile(filepath.Join(*out, "valid_effect_partsets.json"), validEffRaw, 0600); veErr != nil {
			log.Fatal(veErr)
		}
		raw, merr := json.Marshal(rows)
		if merr != nil {
			log.Fatal(merr)
		}
		if merr = os.WriteFile(filepath.Join(*out, "equip_meta.json"), raw, 0600); merr != nil {
			log.Fatal(merr)
		}
		log.Printf("archive files=%d equip_meta=%d valid_partsets=%d valid_add_effects=%d valid_effect_partsets=%d output=%s", a.FileCount(), len(rows), len(validPartSetIDs), len(validAddEffects), len(validEffectPartSetIDs), *out)
		return
	}
	var matches []pvf.File
	count := 0
	for i := 0; i < a.FileCount(); i++ {
		f := a.FileAt(i)
		match := strings.Contains(strings.ToLower(f.ArchivePath), strings.ToLower(*find))
		if *prefix {
			match = strings.HasPrefix(strings.ToLower(f.ArchivePath), strings.ToLower(*find))
		}
		if match && strings.HasSuffix(strings.ToLower(f.ArchivePath), strings.ToLower(*suffix)) {
			if len(values) > 0 {
				if f.DataType != 1 {
					continue
				}
				cells, err := a.Tokens(f.ArchivePath)
				if err != nil {
					log.Printf("could not inspect %s: %v", f.ArchivePath, err)
					continue
				}
				found := false
				for _, cell := range cells {
					if cell.Type == 0 && values[cell.Value] {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			count++
			if *index && len(matches) < *maxMatches {
				matches = append(matches, f)
			}
		}
	}
	if *index {
		b, _ = json.MarshalIndent(matches, "", "  ")
		if err = os.WriteFile(filepath.Join(*out, "matches.json"), b, 0600); err != nil {
			log.Fatal(err)
		}
	}
	if *file != "" {
		s, err := a.ReadText(*file)
		if err != nil {
			log.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(*out, "entry.txt"), []byte(s), 0600); err != nil {
			log.Fatal(err)
		}
	}
	if *files != "" {
		var manifest []map[string]any
		for i, path := range strings.Split(*files, ",") {
			entry, ok := a.FindFile(path)
			if !ok {
				manifest = append(manifest, map[string]any{"path": path, "error": "not found"})
				continue
			}
			raw, err := a.ReadRaw(path)
			if err != nil {
				log.Fatal(err)
			}
			txt, err := a.ReadText(path)
			if err != nil {
				log.Fatal(err)
			}
			base := fmt.Sprintf("%02d-%s", i, filepath.Base(path))
			if *tokens && entry.DataType == 1 {
				cells, tokenErr := a.Tokens(path)
				if tokenErr != nil {
					log.Fatal(tokenErr)
				}
				encoded, tokenErr := json.MarshalIndent(cells, "", "  ")
				if tokenErr != nil {
					log.Fatal(tokenErr)
				}
				if tokenErr = os.WriteFile(filepath.Join(*out, base+".tokens.json"), encoded, 0600); tokenErr != nil {
					log.Fatal(tokenErr)
				}
			}
			if err = os.WriteFile(filepath.Join(*out, base+".bin"), raw, 0600); err != nil {
				log.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(*out, base+".txt"), []byte(txt), 0600); err != nil {
				log.Fatal(err)
			}
			manifest = append(manifest, map[string]any{"entry": entry, "raw_sha256": fmt.Sprintf("%x", sha256.Sum256(raw)), "text_file": base + ".txt", "raw_file": base + ".bin"})
		}
		b, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			log.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(*out, "exports.json"), b, 0600); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("archive files=%d matches=%d output=%s", a.FileCount(), count, *out)
}
