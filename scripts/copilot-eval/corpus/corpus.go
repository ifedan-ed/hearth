package corpus

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"

	F "hearth/scripts/copilot-eval/formats"
)

// Build makes the whole corpus and its questions. The generators run in
// a fixed order from one seed, so the result never changes unless the
// code does (TestQuestionsFileCurrent holds questions.json to it).
func Build() *Corpus {
	b := newBuild()
	b.g.reserve(reserved...)
	b.invoices()
	b.orders()
	b.minutes()
	b.reports()
	b.policies()
	b.letters()
	b.budgets()
	b.clippings()
	b.filesNotes()
	b.scans()
	b.long()
	b.benFiles()
	b.notes()
	b.mail()
	b.pim()
	b.sites()
	b.meaning()
	b.multi()
	b.probes()

	c := &Corpus{Docs: b.docs}
	n := 0
	for _, cat := range Categories {
		qs := b.offered[cat.Name]
		if len(qs) != cat.Count {
			panic(fmt.Sprintf("corpus: %d %s questions offered, want %d", len(qs), cat.Name, cat.Count))
		}
		for _, q := range qs {
			n++
			q.ID = fmt.Sprintf("q%03d", n)
			if q.Gold == nil {
				q.Gold = []string{}
			}
			c.Questions = append(c.Questions, q)
		}
	}
	return c
}

// Doc returns the document with an id (nil if none).
func (c *Corpus) Doc(id string) *Doc {
	for _, d := range c.Docs {
		if d.ID == id {
			return d
		}
	}
	return nil
}

// seedOf is a document's own seed (a scan's specks).
func seedOf(id string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	return h.Sum64()
}

// Bytes is a file's or a mail's content as it is uploaded.
func (d *Doc) Bytes() []byte {
	m := F.Meta{Title: docTitle(d), Author: "Ada Marsh", Date: d.Date}
	if d.Owner == Ben || d.Owner == TeamExecutive {
		m.Author = "Ben Okafor"
	}
	switch d.Format {
	case "docx":
		return F.DOCX(m, d.Blocks)
	case "odt":
		return F.ODT(m, d.Blocks)
	case "pdf":
		return F.PDF(m, d.Blocks)
	case "xlsx":
		return F.XLSX(m, d.Sheets)
	case "ods":
		return F.ODS(m, d.Sheets)
	case "csv":
		return F.CSV(d.Sheets[0].Rows)
	case "html":
		return F.HTML(m, d.Blocks)
	case "md":
		return F.Markdown(m.Title, d.Blocks)
	case "txt":
		return []byte(d.Text)
	case "scan-pdf":
		return F.ScanPDF(m, F.ScanPages("", d.Blocks, seedOf(d.ID)))
	case "scan-jpg":
		return F.ScanJPEG(F.ScanPages("", d.Blocks, seedOf(d.ID))[0])
	case "eml":
		return F.EML(*d.Mail)
	}
	panic("corpus: no file for format " + d.Format)
}

// NotesZip is Ada's notes as a Markdown export (one zip per notebook,
// sections as folders), as Notes imports it.
func NotesZip(docs []*Doc, notebook string) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, d := range docs {
		if d.Kind != "note" || !strings.HasPrefix(d.Path, notebook+"/") {
			continue
		}
		w, err := z.Create(strings.TrimPrefix(d.Path, notebook+"/") + ".md")
		if err != nil {
			panic(err)
		}
		_, _ = w.Write(F.Markdown(d.Title, d.Blocks))
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// Calendar is Ada's events as one .ics file.
func Calendar(docs []*Doc) []byte {
	var es []F.Event
	for _, d := range docs {
		if d.Kind == "event" {
			es = append(es, *d.Event)
		}
	}
	return F.ICS(es)
}

// AddressBook is Ada's contacts as one .vcf file.
func AddressBook(docs []*Doc) []byte {
	var cs []F.Contact
	for _, d := range docs {
		if d.Kind == "contact" {
			cs = append(cs, *d.Card)
		}
	}
	return F.VCF(cs)
}

// Notebooks are the notebooks the notes are in.
var Notebooks = []string{"Work", "Home"}

// QuestionsJSON is the questions as docs/bench/copilot-eval/questions.json
// keeps them.
func QuestionsJSON(c *Corpus) ([]byte, error) {
	out, err := json.MarshalIndent(struct {
		About     string     `json:"about"`
		Questions []Question `json:"questions"`
	}{"The Copilot's evaluation questions (docs/copilot-v2.md, C1). Built by scripts/copilot-eval/corpus; do not edit by hand.", c.Questions}, "", "  ")
	return append(out, '\n'), err
}

// Slice is a small corpus for CI: every third question of each category
// (but none answered by mail, as CI has no test mailbox), every
// document they name, and other documents spread evenly over the rest
// up to n in all.
func (c *Corpus) Slice(n int) *Corpus {
	keep := map[string]bool{}
	out := &Corpus{}
	seen := map[string]int{}
	for _, cat := range Categories {
		for _, q := range c.Questions {
			if q.Category != cat.Name {
				continue
			}
			// Every third question of the category, so each kind of
			// question in it (invoices, phones, rooms...) is there.
			if seen[cat.Name]++; (seen[cat.Name]-1)%3 != 0 {
				continue
			}
			mail := false
			for _, id := range append(append([]string{}, q.Gold...), q.Forbidden...) {
				mail = mail || c.Doc(id).Kind == "mail"
			}
			if mail {
				continue
			}
			out.Questions = append(out.Questions, q)
			for _, id := range append(append([]string{}, q.Gold...), q.Forbidden...) {
				keep[id] = true
			}
		}
	}
	var rest []*Doc
	for _, d := range c.Docs {
		if !keep[d.ID] && d.Kind != "mail" {
			rest = append(rest, d)
		}
	}
	room := n - len(keep)
	for i, d := range rest {
		if room > 0 && i%max(1, len(rest)/room) == 0 && len(keep) < n {
			keep[d.ID] = true
		}
	}
	for _, d := range c.Docs {
		if keep[d.ID] {
			out.Docs = append(out.Docs, d)
		}
	}
	return out
}
