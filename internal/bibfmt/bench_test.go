package bibfmt

import (
	"bytes"
	"os"
	"testing"
)

// The speed aim: a 10,000-record RIS or BibTeX file reads in a few
// hundred milliseconds at most. The files are the real samples' records
// repeated to 10,000.

func tenThousand(b *testing.B, f Format, sample string, from Format) []byte {
	b.Helper()
	fh := readFileB(b, sample, from)
	var entries []Entry
	for len(entries) < 10000 {
		entries = append(entries, fh...)
	}
	var buf bytes.Buffer
	if err := Write(f, &buf, entries[:10000]); err != nil {
		b.Fatal(err)
	}
	return buf.Bytes()
}

func readFileB(b *testing.B, name string, f Format) []Entry {
	fh, err := os.Open("testdata/" + name)
	if err != nil {
		b.Fatal(err)
	}
	defer fh.Close()
	res, err := Read(f, fh, Limits{})
	if err != nil {
		b.Fatal(err)
	}
	return res.Entries
}

func benchRead(b *testing.B, f Format, data []byte) {
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := Read(f, bytes.NewReader(data), Limits{})
		if err != nil || len(res.Entries) != 10000 {
			b.Fatalf("%v, %d entries", err, len(res.Entries))
		}
	}
}

func BenchmarkReadRIS10k(b *testing.B) {
	benchRead(b, RIS, tenThousand(b, RIS, "pubmed-3.nbib", MEDLINE))
}

func BenchmarkReadBibTeX10k(b *testing.B) {
	benchRead(b, BibTeX, tenThousand(b, BibTeX, "biblatex-examples.bib", BibLaTeX))
}
