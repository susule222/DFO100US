// stackablemetaimport scans list/stackable.lst and every stackable/*.stk in the
// read-only US100 PVF archive and emits internal/inventory/stackables_meta.bin.gz.
//
// Embedded metadata gives ALL ~110k US100 stackables authoritative:
//   - [stackable type] enum (1..63)
//   - [stack limit] (uint32, 0 if omitted in PVF)
//   - growth potion [exp bonus rate] / [quest exp bonus rate] + [stat change duration]
//   - level-up ticket [action type] [level up ticket] + [levelup range] + min/max level
package main

import (
	"bufio"
	"compress/gzip"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/inventory"
	"encoding/binary"
	"flag"
	"log"
	"math"
	"os"
	"runtime/debug"
	"sort"
	"strings"
)

type stkRow struct {
	id         uint32
	typeEnum   uint8
	stackLimit uint32
}

type growthRow struct {
	id         uint32
	bonusMilli uint32
	durationMs uint32
}

type lvTicketRow struct {
	id       uint32
	levels   uint8
	minLevel uint8
	maxLevel uint8
}

func tokenInt(t pvf.Token) (int32, bool) {
	if t.Type == 0 {
		return t.Value, true
	}
	return 0, false
}

func tokenFloat(t pvf.Token) (float64, bool) {
	switch t.Type {
	case 0:
		return float64(t.Value), true
	case 2:
		return float64(t.Number), true
	default:
		return 0, false
	}
}

func main() {
	source := flag.String("source", "../runtime/atelier-data/pvf-cache/73e8aa9a60c950858b85.inner.pvf", "read-only US100 PVF")
	output := flag.String("output", "internal/inventory/stackables_meta.bin.gz", "output gzip binary metadata")
	flag.Parse()

	debug.SetGCPercent(15)

	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	snap := a.Snapshot()

	stkIdx, err := catalog.ResolveScript(a, "list/stackable.lst")
	if err != nil {
		log.Fatalf("resolve list/stackable.lst: %v", err)
	}
	stkRefs, err := catalog.ParseIndex(stkIdx.Cells)
	if err != nil {
		log.Fatalf("parse list/stackable.lst: %v", err)
	}
	log.Printf("scanning %d stackable entries from %s", len(stkRefs), snap.Checksum)

	var (
		rows        = make([]stkRow, 0, len(stkRefs))
		growthRows  []growthRow
		ticketRows  []lvTicketRow
		skipped     int
		unknownType = map[string]int{}
	)

	for _, ref := range stkRefs {
		p := ref.Path
		if !strings.HasPrefix(p, "stackable/") {
			p = "stackable/" + p
		}
		cells, terr := a.Tokens(p)
		if terr != nil {
			skipped++
			continue
		}
		var (
			stkTypeStr   string
			stackLimit   uint32
			expRate      float64
			questExpRate float64
			durationMs   uint32
			actionType   string
			levelUpRange int32
			minLevel     int32
			maxLevel     int32
		)
		n := len(cells)
		for i := 0; i < n; i++ {
			if cells[i].Type != 3 {
				continue
			}
			switch cells[i].Text {
			case "[stackable type]":
				if stkTypeStr == "" && i+1 < n && cells[i+1].Type == 6 {
					stkTypeStr = cells[i+1].Text
				}
			case "[stack limit]":
				if stackLimit == 0 && i+1 < n {
					if v, ok := tokenInt(cells[i+1]); ok && v > 0 {
						stackLimit = uint32(v)
					}
				}
			case "[exp bonus rate]":
				if expRate == 0 && i+1 < n {
					if v, ok := tokenFloat(cells[i+1]); ok && v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
						expRate = v
					}
				}
			case "[quest exp bonus rate]":
				if questExpRate == 0 && i+1 < n {
					if v, ok := tokenFloat(cells[i+1]); ok && v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
						questExpRate = v
					}
				}
			case "[stat change duration]":
				if durationMs == 0 && i+1 < n {
					if v, ok := tokenInt(cells[i+1]); ok && v > 0 {
						durationMs = uint32(v)
					}
				}
			case "[action type]":
				if actionType == "" && i+1 < n && cells[i+1].Type == 6 {
					actionType = cells[i+1].Text
				}
			case "[levelup range]":
				if levelUpRange == 0 && i+1 < n {
					if v, ok := tokenInt(cells[i+1]); ok && v > 0 {
						levelUpRange = v
					}
				}
			case "[minimum level]":
				if minLevel == 0 && i+1 < n {
					if v, ok := tokenInt(cells[i+1]); ok && v > 0 {
						minLevel = v
					}
				}
			case "[maximum level]":
				if maxLevel == 0 && i+1 < n {
					if v, ok := tokenInt(cells[i+1]); ok && v > 0 {
						maxLevel = v
					}
				}
			}
		}

		typeEnum := inventory.StackableTypeEnumByName(stkTypeStr)
		if stkTypeStr != "" && typeEnum == 0 {
			unknownType[stkTypeStr]++
		}
		rows = append(rows, stkRow{
			id:         ref.ID,
			typeEnum:   typeEnum,
			stackLimit: stackLimit,
		})

		rate := expRate
		if rate == 0 {
			rate = questExpRate
		}
		if rate > 0 && durationMs > 0 {
			milli := math.Round(rate * 1000.0)
			if milli >= 1 && milli <= math.MaxUint32 {
				growthRows = append(growthRows, growthRow{
					id:         ref.ID,
					bonusMilli: uint32(milli),
					durationMs: durationMs,
				})
			}
		}

		if actionType == "[level up ticket]" {
			lv := levelUpRange
			if lv <= 0 {
				lv = 1
			}
			if lv > 100 {
				lv = 100
			}
			mn := minLevel
			if mn <= 0 {
				mn = 1
			}
			if mn > 100 {
				mn = 100
			}
			mx := maxLevel
			if mx <= 0 {
				mx = 99
			}
			if mx > 100 {
				mx = 100
			}
			ticketRows = append(ticketRows, lvTicketRow{
				id:       ref.ID,
				levels:   uint8(lv),
				minLevel: uint8(mn),
				maxLevel: uint8(mx),
			})
		}
	}

	if len(unknownType) > 0 {
		log.Printf("WARNING: unknown stackable types: %v", unknownType)
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].id < rows[j].id })
	sort.Slice(growthRows, func(i, j int) bool { return growthRows[i].id < growthRows[j].id })
	sort.Slice(ticketRows, func(i, j int) bool { return ticketRows[i].id < ticketRows[j].id })

	// Deduplicate by ID (keep last).
	dedupRows := rows[:0]
	for _, r := range rows {
		if n := len(dedupRows); n > 0 && dedupRows[n-1].id == r.id {
			dedupRows[n-1] = r
			continue
		}
		dedupRows = append(dedupRows, r)
	}
	rows = dedupRows

	dedupGrowth := growthRows[:0]
	for _, r := range growthRows {
		if n := len(dedupGrowth); n > 0 && dedupGrowth[n-1].id == r.id {
			dedupGrowth[n-1] = r
			continue
		}
		dedupGrowth = append(dedupGrowth, r)
	}
	growthRows = dedupGrowth

	dedupTickets := ticketRows[:0]
	for _, r := range ticketRows {
		if n := len(dedupTickets); n > 0 && dedupTickets[n-1].id == r.id {
			dedupTickets[n-1] = r
			continue
		}
		dedupTickets = append(dedupTickets, r)
	}
	ticketRows = dedupTickets

	tmpPath := *output + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		log.Fatalf("create %s: %v", tmpPath, err)
	}
	gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		f.Close()
		log.Fatal(err)
	}
	bw := bufio.NewWriterSize(gz, 64*1024)
	if _, err := bw.WriteString("US100SM1"); err != nil {
		log.Fatal(err)
	}
	var buf [binary.MaxVarintLen64]byte
	writeUV := func(v uint64) {
		n := binary.PutUvarint(buf[:], v)
		if _, err := bw.Write(buf[:n]); err != nil {
			log.Fatal(err)
		}
	}

	// Section 1: all stackables (deltaID, typeEnum, stackLimit)
	writeUV(uint64(len(rows)))
	var prev uint64
	for _, r := range rows {
		writeUV(uint64(r.id) - prev)
		prev = uint64(r.id)
		writeUV(uint64(r.typeEnum))
		writeUV(uint64(r.stackLimit))
	}

	// Section 2: growth potions (deltaID, bonusMilli, durationMs)
	writeUV(uint64(len(growthRows)))
	prev = 0
	for _, r := range growthRows {
		writeUV(uint64(r.id) - prev)
		prev = uint64(r.id)
		writeUV(uint64(r.bonusMilli))
		writeUV(uint64(r.durationMs))
	}

	// Section 3: level-up tickets (deltaID, levels, minLevel, maxLevel)
	writeUV(uint64(len(ticketRows)))
	prev = 0
	for _, r := range ticketRows {
		writeUV(uint64(r.id) - prev)
		prev = uint64(r.id)
		writeUV(uint64(r.levels))
		writeUV(uint64(r.minLevel))
		writeUV(uint64(r.maxLevel))
	}

	if err := bw.Flush(); err != nil {
		log.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
	if err := os.Rename(tmpPath, *output); err != nil {
		log.Fatal(err)
	}
	info, _ := os.Stat(*output)
	log.Printf("wrote %s (%d bytes): stackables=%d skipped=%d growth_potions=%d levelup_tickets=%d unknown_types=%d",
		*output, info.Size(), len(rows), skipped, len(growthRows), len(ticketRows), len(unknownType))
}
