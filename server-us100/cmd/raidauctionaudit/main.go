// raidauctionaudit inventories source-backed raid terms without starting the game or writing to a save.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
)

func main() {
	source := flag.String("source", "", "read-only source PVF; JSON audit is written to stdout")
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
	if err := enc.Encode(report); err != nil {
		log.Fatal(err)
	}
}
