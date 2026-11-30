package bibfmt

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Fuzzing feeds each reader mutations of the real samples: reading must
// never panic, and whatever it reads must write in every format and read
// back without a panic. Run one target at a time, for example
// go test -fuzz=FuzzRIS -fuzztime=60s ./internal/bibfmt/.

func fuzzFormat(f *testing.F, format Format, seeds ...string) {
	for _, s := range seeds {
		paths, _ := filepath.Glob("testdata/" + s)
		for _, p := range paths {
			if b, err := os.ReadFile(p); err == nil {
				f.Add(b)
			}
		}
	}
	lim := Limits{MaxBytes: 1 << 20, MaxEntries: 200, MaxField: 64 << 10}
	f.Fuzz(func(t *testing.T, data []byte) {
		res, _ := Read(format, bytes.NewReader(data), lim)
		for _, w := range writable {
			var buf bytes.Buffer
			if err := Write(w, &buf, res.Entries); err != nil {
				t.Fatalf("%s: %v", w, err)
			}
			if _, err := Read(w, &buf, lim); err != nil && err != ErrTooLarge {
				t.Logf("%s read back: %v", w, err)
			}
		}
	})
}

func FuzzRIS(f *testing.F)       { fuzzFormat(f, RIS, "*.ris") }
func FuzzBibTeX(f *testing.F)    { fuzzFormat(f, BibTeX, "*.bib") }
func FuzzCSLJSON(f *testing.F)   { fuzzFormat(f, CSLJSON, "zotero/csljson.json") }
func FuzzEndNote(f *testing.F)   { fuzzFormat(f, EndNoteXML, "jabref-endnote-*.xml") }
func FuzzRDF(f *testing.F)       { fuzzFormat(f, ZoteroRDF, "*.rdf") }
func FuzzMEDLINE(f *testing.F)   { fuzzFormat(f, MEDLINE, "*.nbib") }
func FuzzPubMedXML(f *testing.F) { fuzzFormat(f, PubMedXML, "pubmed-*.xml") }
