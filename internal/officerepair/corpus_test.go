package officerepair

import (
	"context"
	"encoding/json"
	"flag"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// The corpus: every original in testdata/originals (Word, Excel and
// PowerPoint files saved by those programs, by LibreOffice and by Hearth
// Office, and ones written by the python-docx family; testdata/
// originals.json says where each came from), damaged in each way
// damage_test.go knows. For every case the repaired copy must be a sound
// package (Check), must hold no word the original did not, must keep all
// of the text when the damage took none, and must recover the text in
// testdata/expected (go test -run TestCorpus -update writes it after a
// change has been looked at).
//
// OFFICEREPAIR_DUMP=<folder> also writes each damaged file and its copy
// there, for the comparison with the office engine and LibreOffice
// (scripts/officerepair-compare.sh).

var update = flag.Bool("update", false, "write testdata/expected from this run")

func originals(t testing.TB) map[string][]byte {
	t.Helper()
	paths, _ := filepath.Glob("testdata/originals/*")
	out := map[string][]byte{}
	for _, p := range paths {
		if strings.HasSuffix(p, ".json") {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(p)] = b
	}
	if len(out) == 0 {
		t.Fatal("no originals")
	}
	return out
}

func sortedNames(m map[string][]byte) []string {
	var names []string
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// words is the multiset of words in text.
func words(text string) map[string]int {
	m := map[string]int{}
	for _, w := range strings.Fields(text) {
		m[w]++
	}
	return m
}

// TestOriginalsIntact: an undamaged file comes back with all its text and
// the report says nothing was wrong.
func TestOriginalsIntact(t *testing.T) {
	for name, orig := range originals(t) {
		out, rep, err := Repair(context.Background(), orig, Options{Name: name})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := Check(out); err != nil {
			t.Errorf("%s: copy not sound: %v", name, err)
		}
		if a, b := Text(orig), Text(out); a != b {
			t.Errorf("%s: text changed (%d to %d characters)", name, len(a), len(b))
		}
		if len(rep.Lost) > 0 || !rep.Intact {
			t.Errorf("%s: an intact file reported as repaired: %v %v", name, rep.Lost, rep.Steps)
		}
	}
}

// caseResult is one corpus case's outcome, for the dump.
type caseResult struct {
	Original string   `json:"original"`
	Damage   string   `json:"damage"`
	Error    string   `json:"error,omitempty"`
	Kept     float64  `json:"kept"` // share of the original's characters of text
	Lost     []string `json:"lost"`
	Steps    []Step   `json:"steps"`
}

func TestCorpus(t *testing.T) {
	dump := os.Getenv("OFFICEREPAIR_DUMP")
	var results []caseResult
	origs := originals(t)
	for _, name := range sortedNames(origs) {
		orig := origs[name]
		want := Text(orig)
		wantWords := words(want)
		total := TextLength(orig)
		for _, d := range damages {
			id := name + "." + d.name
			t.Run(id, func(t *testing.T) {
				bad := d.apply(orig)
				out, rep, err := Repair(context.Background(), bad, Options{Name: name})
				res := caseResult{Original: name, Damage: d.name, Lost: rep.Lost, Steps: rep.Steps}
				if dump != "" {
					os.MkdirAll(dump, 0o755)
					os.WriteFile(filepath.Join(dump, "damaged-"+d.name+"-"+name), bad, 0o644)
					if err == nil {
						os.WriteFile(filepath.Join(dump, "repaired-"+d.name+"-"+name), out, 0o644)
					}
				}
				defer func() { results = append(results, res) }()
				if err != nil {
					res.Error = err.Error()
					if d.lossless {
						t.Fatalf("repair failed: %v", err)
					}
					// Damage that cut away the main part entirely may
					// leave nothing: said, not invented.
					if err != ErrNoContent && err != ErrNotOffice {
						t.Fatalf("repair failed: %v", err)
					}
					return
				}
				if err := Check(out); err != nil {
					t.Fatalf("copy not sound: %v", err)
				}
				got := Text(out)
				if total > 0 {
					res.Kept = float64(TextLength(out)) / float64(total)
				}
				// No word the original did not have (the malformed case
				// adds "R&D" as text, which a repair rightly keeps).
				extra := 0
				for w, n := range words(got) {
					if w == "R&D" {
						continue
					}
					if n > wantWords[w] {
						extra += n - wantWords[w]
					}
				}
				// A paragraph cut in the middle keeps its first half, so
				// a word may end early; a handful of those is the most.
				if extra > 3 {
					t.Errorf("%d words the original does not have", extra)
				}
				if d.lossless && TextLength(out) < total {
					t.Errorf("lost text: %d of %d characters", TextLength(out), total)
				}
				golden := filepath.Join("testdata", "expected", id+".txt")
				if *update {
					os.MkdirAll(filepath.Dir(golden), 0o755)
					os.WriteFile(golden, []byte(got), 0o644)
					return
				}
				exp, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("no expected text (run with -update after checking): %v", err)
				}
				if string(exp) != got {
					t.Errorf("recovered text differs from %s", golden)
				}
			})
		}
	}
	if dump != "" {
		b, _ := json.MarshalIndent(results, "", " ")
		os.WriteFile(filepath.Join(dump, "results.json"), b, 0o644)
	}
}

// TestRandomDamage is the property test: random damage to every original
// never panics, never hangs, and either fails cleanly or gives a sound
// package. The original's bytes are never changed (Repair never writes
// into its input). OFFICEREPAIR_ROUNDS raises the rounds.
func TestRandomDamage(t *testing.T) {
	rounds := 40
	if n := os.Getenv("OFFICEREPAIR_ROUNDS"); n != "" {
		json.Unmarshal([]byte(n), &rounds)
	}
	rng := rand.New(rand.NewPCG(11, 13))
	for _, name := range sortedNames(originals(t)) {
		orig := originals(t)[name]
		for i := range rounds {
			bad := randomDamage(orig, rng)
			keep := append([]byte(nil), bad...)
			done := make(chan struct{})
			var out []byte
			var err error
			go func() {
				defer close(done)
				out, _, err = Repair(context.Background(), bad, Options{Name: name})
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatalf("%s round %d: still running after 20 s", name, i)
			}
			if string(keep) != string(bad) {
				t.Fatalf("%s round %d: the input was changed", name, i)
			}
			if err != nil {
				continue
			}
			if cerr := Check(out); cerr != nil {
				os.WriteFile(filepath.Join(t.TempDir(), "bad"), bad, 0o644)
				t.Errorf("%s round %d: copy not sound: %v", name, i, cerr)
			}
		}
	}
}
