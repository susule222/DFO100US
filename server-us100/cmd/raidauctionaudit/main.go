// raidauctionaudit inventories source-backed raid terms without starting the game or writing to a save.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/dungeon"
)

func main() {
	source := flag.String("source", "", "read-only source PVF; JSON audit is written to stdout")
	hardRoutes := flag.Bool("hard-routes", false, "also validate the six Sirocco hard route definitions and report map packet readiness")
	flag.Parse()
	if *source == "" || flag.NArg() != 0 {
		log.Fatal("usage: raidauctionaudit -source <inner.pvf>")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	report, err := catalog.ImportRaidAuctionAudit(a)
	if err != nil {
		log.Fatal(err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	var output any = report
	if *hardRoutes {
		c, err := catalog.ImportSiroccoHardRoutes(a, report)
		if err != nil {
			log.Fatal(err)
		}
		type route struct {
			Dungeon         uint32                    `json:"dungeon"`
			Script          catalog.RaidAuctionScript `json:"script"`
			Maze            catalog.DungeonMaze       `json:"maze"`
			RoomPacketCheck string                    `json:"room_packet_check"`
		}
		var routes []route
		for _, ids := range [][]uint32{report.SiroccoHard.PhaseOneAll, report.SiroccoHard.PhaseTwoAny} {
			for _, id := range ids {
				d := c.Dungeons[id]
				m := d.Mazes[0]
				status := "ok"
				if err := dungeon.CheckEntryRoute(c, d, m); err != nil {
					status = err.Error()
				}
				routes = append(routes, route{Dungeon: id, Script: catalog.RaidAuctionScript{Path: d.Script.Path, SHA256: d.Script.SHA256}, Maze: m, RoomPacketCheck: status})
			}
		}
		output = struct {
			catalog.RaidAuctionAudit
			Routes []route `json:"sirocco_hard_routes"`
		}{RaidAuctionAudit: report, Routes: routes}
	}
	if err := enc.Encode(output); err != nil {
		log.Fatal(err)
	}
}
