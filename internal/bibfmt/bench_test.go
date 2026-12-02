package bibfmt

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"os"
	"strings"
	"testing"
)

// The speed aim: a 10,000-record RIS or BibTeX file reads in a few
// hundred milliseconds at most. The files are the real samples' records
// repeated to 10,000. Refer, Web of Science and CSV have no writer, so
// their files are generated here from the same PubMed records as the RIS
// file, field for field, and the timings compare record for record.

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

func BenchmarkReadRefer10k(b *testing.B) {
	benchRead(b, Refer, generated(b, func(w *bytes.Buffer, e *Entry) {
		line := func(tag, v string) {
			if v != "" {
				fmt.Fprintf(w, "%s %s\n", tag, v)
			}
		}
		line("%0", "Journal Article")
		line("%T", e.Item.Title)
		for _, n := range e.Item.Author {
			line("%A", formatNameComma(n))
		}
		line("%J", e.Item.ContainerTitle)
		line("%V", e.Item.Volume)
		line("%N", e.Item.Issue)
		line("%P", e.Item.Page)
		line("%D", fmt.Sprint(e.Item.Year()))
		line("%R", e.Item.DOI)
		line("%X", e.Item.Abstract)
		for _, k := range e.Tags {
			line("%K", k)
		}
		w.WriteString("\n")
	}, ""))
}

func BenchmarkReadWoS10k(b *testing.B) {
	benchRead(b, WoS, generated(b, func(w *bytes.Buffer, e *Entry) {
		line := func(tag, v string) {
			if v != "" {
				fmt.Fprintf(w, "%s %s\n", tag, v)
			}
		}
		line("PT", "J")
		for i, n := range e.Item.Author {
			if i == 0 {
				line("AF", formatNameComma(n))
			} else {
				fmt.Fprintf(w, "   %s\n", formatNameComma(n))
			}
		}
		line("TI", e.Item.Title)
		line("SO", e.Item.ContainerTitle)
		line("DE", strings.Join(e.Tags, "; "))
		line("AB", e.Item.Abstract)
		line("PY", fmt.Sprint(e.Item.Year()))
		line("VL", e.Item.Volume)
		line("IS", e.Item.Issue)
		line("PS", e.Item.Page)
		line("DI", e.Item.DOI)
		line("PM", e.Item.PMID)
		w.WriteString("ER\n\n")
	}, "FN Clarivate Analytics Web of Science\nVR 1.0\n"))
}

func BenchmarkReadCSV10k(b *testing.B) {
	var cw *csv.Writer
	benchRead(b, CSV, generated(b, func(w *bytes.Buffer, e *Entry) {
		if cw == nil {
			cw = csv.NewWriter(w)
		}
		var names []string
		for _, n := range e.Item.Author {
			names = append(names, formatNameComma(n))
		}
		cw.Write([]string{"journalArticle", e.Item.Title, strings.Join(names, "; "), e.Item.ContainerTitle,
			fmt.Sprint(e.Item.Year()), e.Item.Volume, e.Item.Issue, e.Item.Page, e.Item.DOI, e.Item.Abstract,
			strings.Join(e.Tags, "; ")})
		cw.Flush()
	}, "Item Type,Title,Author,Publication Title,Publication Year,Volume,Issue,Pages,DOI,Abstract Note,Manual Tags\n"))
}

// generated is a 10,000-record file: head, then the PubMed sample's
// records written by record in turn.
func generated(b *testing.B, record func(*bytes.Buffer, *Entry), head string) []byte {
	b.Helper()
	sample := readFileB(b, "pubmed-3.nbib", MEDLINE)
	var w bytes.Buffer
	w.WriteString(head)
	for i := 0; i < 10000; i++ {
		record(&w, &sample[i%len(sample)])
	}
	return w.Bytes()
}
