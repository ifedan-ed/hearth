package officerepair

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestCompare measures, over a dump of the corpus (OFFICEREPAIR_DUMP),
// how much of each original's text each repairer gets back: Hearth's
// repair, the office engine's converter alone on the damaged file, the
// converter after Hearth's repair, and LibreOffice alone. scripts/
// officerepair-compare.sh makes the dump and runs the other repairers into
// its x2t/ and lo/ folders, then this. It writes compare.json beside them
// and prints a table. Skipped without OFFICEREPAIR_COMPARE.
func TestCompare(t *testing.T) {
	dir := os.Getenv("OFFICEREPAIR_COMPARE")
	if dir == "" {
		t.Skip("OFFICEREPAIR_COMPARE not set")
	}
	origs := originals(t)
	type row struct {
		Original, Damage string
		// Share of the original's text, 0..1; -1: no file (failed).
		Hearth, Engine, EngineAfter, LibreOffice float64
		// Sound: the file is a sound package (Check).
		HearthSound, EngineSound, LibreOfficeSound bool
	}
	// share is the part of the original's words (counted with their
	// repeats) a file holds. Words the original never had do not count:
	// the engine's converter opens a spreadsheet it cannot read as a CSV
	// of the zip's raw bytes, which is a lot of "text" and none of it the
	// document's. junk counts files whose words are mostly foreign.
	junk := map[string]int{}
	share := func(who, path string, orig map[string]int, total int) (float64, bool) {
		b, err := os.ReadFile(path)
		if err != nil || len(b) == 0 {
			return -1, false
		}
		if total == 0 {
			return 1, Check(b) == nil
		}
		got, foreign, all := 0, 0, 0
		for w, n := range words(Text(b)) {
			all += n
			got += min(n, orig[w])
			foreign += max(0, n-orig[w])
		}
		if all > 0 && foreign*5 > all {
			junk[who]++
		}
		return float64(got) / float64(total), Check(b) == nil
	}
	var rows []row
	for _, name := range sortedNames(origs) {
		orig := words(Text(origs[name]))
		total := 0
		for _, n := range orig {
			total += n
		}
		for _, d := range damages {
			f := d.name + "-" + name
			r := row{Original: name, Damage: d.name}
			r.Hearth, r.HearthSound = share("hearth", filepath.Join(dir, "repaired-"+f), orig, total)
			r.Engine, r.EngineSound = share("engine", filepath.Join(dir, "x2t", "damaged-"+f), orig, total)
			r.EngineAfter, _ = share("hearth+engine", filepath.Join(dir, "x2t", "repaired-"+f), orig, total)
			r.LibreOffice, r.LibreOfficeSound = share("libreoffice", filepath.Join(dir, "lo", "damaged-"+f), orig, total)
			rows = append(rows, r)
		}
	}
	b, _ := json.MarshalIndent(rows, "", " ")
	os.WriteFile(filepath.Join(dir, "compare.json"), b, 0o644)

	// The summary: per damage, the mean share recovered and how many
	// cases gave a file at all.
	type agg struct {
		n                   int
		h, e, ea, lo        float64
		hOK, eOK, eaOK, lOK int
	}
	by := map[string]*agg{}
	add := func(k string, r row) {
		a := by[k]
		if a == nil {
			a = &agg{}
			by[k] = a
		}
		a.n++
		for _, x := range []struct {
			v  float64
			s  *float64
			ok *int
		}{{r.Hearth, &a.h, &a.hOK}, {r.Engine, &a.e, &a.eOK}, {r.EngineAfter, &a.ea, &a.eaOK}, {r.LibreOffice, &a.lo, &a.lOK}} {
			if x.v >= 0 {
				*x.s += min(x.v, 1)
				*x.ok++
			}
		}
	}
	for _, r := range rows {
		add(r.Damage, r)
		add("all", r)
	}
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	fmt.Fprintf(&sb, "%-22s %5s  %-14s %-14s %-14s %-14s\n", "damage", "cases", "hearth", "engine alone", "hearth+engine", "libreoffice")
	cell := func(sum float64, ok, n int) string { return fmt.Sprintf("%5.1f%% (%d)", 100*sum/float64(n), ok) }
	for _, k := range keys {
		a := by[k]
		fmt.Fprintf(&sb, "%-22s %5d  %-14s %-14s %-14s %-14s\n", k, a.n, cell(a.h, a.hOK, a.n), cell(a.e, a.eOK, a.n), cell(a.ea, a.eaOK, a.n), cell(a.lo, a.lOK, a.n))
	}
	fmt.Fprintf(&sb, "files mostly of words the original never had: %v\n", junk)
	os.WriteFile(filepath.Join(dir, "compare.txt"), []byte(sb.String()), 0o644)
	t.Log("\n" + sb.String())
}
