// Command pixelmissionfixture writes a standalone V224-shaped mission-table
// fragment for the isolated replay. It does not alter a PVF or a live client.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
)

func main() {
	rawPath := flag.String("raw", "", "pinned archived 617 EVT export")
	tokenPath := flag.String("tokens", "", "typed export for the same EVT")
	outPath := flag.String("output", "", "new isolated .fixture.bin path")
	flag.Parse()
	raw, err := os.ReadFile(*rawPath)
	if err != nil {
		log.Fatal(err)
	}
	data, err := os.ReadFile(*tokenPath)
	if err != nil {
		log.Fatal(err)
	}
	var tokens []pvf.Token
	if err := json.Unmarshal(data, &tokens); err != nil {
		log.Fatal(err)
	}
	event := catalog.PixelMissionEventRecord(tokens, raw)
	fragment, err := catalog.CompilePixelLimitedMissionFixture(event, raw)
	if err != nil {
		log.Fatal(err)
	}
	binding, err := catalog.VerifyPixelMissionClaimFixture(event, raw, fragment)
	if err != nil {
		log.Fatal(err)
	}
	id, _ := binding.RecordID()
	out, err := os.OpenFile(*outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := out.Write(fragment); err != nil {
		out.Close()
		log.Fatal(err)
	}
	if err := out.Close(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("paired table: 11 rows, candidate CMD680 record %d, %d bytes, NOT a full event script\n", id, len(fragment))
}
