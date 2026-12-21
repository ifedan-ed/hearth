package references

import (
	"encoding/json"
	"testing"

	"hearth/internal/db"
	"hearth/internal/ncbi"
)

// A PubMed result may already be citable while still missing from the
// chosen library. Return one destination for each visible record, even
// when two copies live in the same library.
func TestPubMedRecordDestinations(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	const pmid = "31194879"
	find := func(a Actor, want map[int64]int64) {
		t.Helper()
		before := db.QueryCount()
		res, err := w.s.PubMed(ctx, a, ncbi.Query{Terms: "asthma"})
		if err != nil {
			t.Fatal(err)
		}
		// Personal key, readable libraries and all matching records.
		if n := db.QueryCount() - before; n != 3 {
			t.Errorf("%s's search used %d statements, want 3", a.Username, n)
		}
		for _, p := range res.Papers {
			if p.PMID != pmid {
				continue
			}
			if p.Records == nil || len(p.Records) != len(want) || len(p.Libraries) != len(p.Records) {
				t.Fatalf("%s sees records %v in libraries %v, want %v", a.Username, p.Records, p.Libraries, want)
			}
			seen := map[int64]bool{}
			for i, id := range p.Records {
				if lib, ok := want[id]; !ok || lib != p.Libraries[i] || seen[id] {
					t.Fatalf("%s sees records %v in libraries %v, want %v", a.Username, p.Records, p.Libraries, want)
				}
				seen[id] = true
			}
			body, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatal(err)
			}
			if _, present := fields["libraries"]; present != (len(want) > 0) || len(want) == 0 && string(fields["records"]) != "[]" {
				t.Fatalf("%s sees records %s and libraries %s", a.Username, fields["records"], fields["libraries"])
			}
			return
		}
		t.Fatalf("%s's search did not return PMID %s", a.Username, pmid)
	}
	add := func(g Grant) int64 {
		t.Helper()
		papers, err := w.s.AddFromPubMed(ctx, w.dan, g, []string{pmid}, 0)
		if err != nil || len(papers) != 1 || papers[0].Exists {
			t.Fatalf("add to library %d: %+v, %v", g.Library, papers, err)
		}
		return papers[0].ID
	}
	mine := add(w.personal)
	private := map[int64]int64{mine: w.personal.Library}
	find(w.dan, private)
	find(w.ann, nil)
	team := add(w.teamLib)
	original, err := w.s.Get(ctx, w.ann, w.teamLib, team)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.s.Create(ctx, w.ann, w.teamLib, NewRecord{CSL: original.CSL})
	if err != nil {
		t.Fatal(err)
	}
	find(w.dan, map[int64]int64{mine: w.personal.Library, team: w.teamLib.Library, second.ID: w.teamLib.Library})
	find(w.gus, map[int64]int64{team: w.teamLib.Library, second.ID: w.teamLib.Library})
	find(w.carol, nil)
	if err := w.s.Trash(ctx, w.teamLib, []int64{team, second.ID}); err != nil {
		t.Fatal(err)
	}
	find(w.dan, private)
	find(w.gus, nil)
}
