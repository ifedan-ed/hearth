// Command tables-gen prints the digest of a generated table (package gen
// says what is in it), so two machines or two runs can check they measure
// on the same bytes:
//
//	go run ./scripts/tables-gen -seed 1 -rows 50000
//
// The tables themselves are written by the speed tests
// (internal/httpapi TestTablesScale) through gen.Load, into test
// databases only.
package main

import (
	"flag"
	"fmt"

	"hearth/scripts/tables-gen/gen"
)

func main() {
	seed := flag.Uint64("seed", 1, "the seed")
	rows := flag.Int("rows", 50_000, "how many rows")
	flag.Parse()
	// The person column's ids are the test's accounts; 1 to 3 stand for
	// them here, as the digest only has to agree between runs.
	fmt.Printf("tables-gen v%d seed %d rows %d: %s\n", gen.Version, *seed, *rows, gen.Hash(*seed, *rows, []int64{1, 2, 3}))
}
