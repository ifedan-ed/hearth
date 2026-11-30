package spacesrc

import (
	"strconv"
	"testing"

	"hearth/internal/index"
)

// A bulk write's rows past the first hundred go to the backlog; pages
// and the lowest rows are indexed at once.
func TestSplitBulkWrites(t *testing.T) {
	changed := map[index.Ref]bool{{Kind: KindPage, Ref: "9000"}: true}
	for i := 1; i <= 250; i++ {
		changed[index.Ref{Kind: KindRow, Ref: strconv.Itoa(i)}] = true
	}
	now, later := split(changed)
	if len(now) != atOnce || len(later) != 251-atOnce {
		t.Fatalf("now %d, later %d", len(now), len(later))
	}
	if now[0].Kind != KindPage || now[1].Ref != "1" || now[atOnce-1].Ref != strconv.Itoa(atOnce-1) || later[0].Ref != strconv.Itoa(atOnce) {
		t.Fatalf("order: %v ... %v", now[:2], later[:1])
	}
	// Rows of a bulk write wait, whatever their number in the flush.
	now, later = split(map[index.Ref]bool{{Kind: KindRow, Ref: "3"}: false, {Kind: KindRow, Ref: "5"}: true})
	if len(now) != 1 || now[0].Ref != "5" || len(later) != 1 || later[0].Ref != "3" {
		t.Fatalf("bulk: now %v, later %v", now, later)
	}
	// A person's few changes: all at once.
	now, later = split(map[index.Ref]bool{{Kind: KindRow, Ref: "3"}: true, {Kind: KindPage, Ref: "4"}: true})
	if len(now) != 2 || len(later) != 0 {
		t.Fatalf("few: now %d, later %d", len(now), len(later))
	}
}
