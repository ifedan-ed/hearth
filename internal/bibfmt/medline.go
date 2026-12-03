package bibfmt

import (
	"io"
	"strings"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// MEDLINE text is what PubMed saves as .nbib ("Send to: Citation
// manager") and what E-utilities return with rettype=medline: a tag of up
// to four letters padded to four, "- ", the value, and continuation lines
// indented six spaces; a blank line between records. The fields follow
// the NLM's element descriptions
// (https://www.nlm.nih.gov/bsd/mms/medlineelements.html); the mapping is
// Zotero's MEDLINE/nbib translator's.

// medlineTag reads "PMID- 123" or "TI  - Title": the tag and value; ok is
// false for a continuation line.
func medlineTag(line string) (tag, val string, ok bool) {
	if len(line) < 6 || line[4] != '-' || line[5] != ' ' {
		return "", "", false
	}
	tag = strings.TrimRight(line[:4], " ")
	if len(tag) < 2 {
		return "", "", false
	}
	for i := 0; i < len(tag); i++ {
		if !isUpper(tag[i]) && !isDigit(tag[i]) {
			return "", "", false
		}
	}
	return tag, strings.TrimSpace(line[5:]), true
}

func readMEDLINE(in *input, b *builder) error {
	lr := newLineReader(in, b.lim.MaxField+1)
	var f fieldList
	flush := func() error {
		tags := f.done()
		if len(tags) == 0 {
			return nil
		}
		rec := b.next()
		repairTags(b, rec, tags)
		e := medlineEntry(tags)
		f.reset()
		return b.add(rec, e)
	}
	for {
		line, long, err := lr.next()
		if err == io.EOF {
			return flush()
		}
		if err != nil {
			if ferr := flush(); ferr != nil {
				return ferr
			}
			return err
		}
		if long {
			cutLine(b, lr)
		}
		if strings.TrimSpace(line) == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if tag, val, ok := medlineTag(line); ok {
			if tag == "PMID" && f.lastTag() != "" {
				// A record that starts without the blank line before it.
				if err := flush(); err != nil {
					return err
				}
			}
			f.add(tag, val)
		} else {
			f.cont(b, " ", strings.TrimSpace(line))
		}
	}
}

// medlineEntry maps one record's fields.
func medlineEntry(tags []tagVal) Entry {
	var e Entry
	it := &e.Item
	it.Type = "article-journal"
	var fau, au []string
	var bookTitle, date, edate, pii string
	for _, t := range tags {
		v := oneLine(t.val)
		switch t.tag {
		case "PMID":
			if p, ok := ncbi.ParsePMID(v); ok {
				it.PMID, it.ID = p, "pmid:"+p
			}
		case "TI":
			it.Title = pubmedTitle(v)
		case "BTI":
			bookTitle = pubmedTitle(v)
		case "CTI":
			setTextOnce(it, "collection-title", v)
		case "AB":
			it.Abstract = v
		case "FAU":
			fau = append(fau, v)
		case "AU":
			au = append(au, v)
		case "CN":
			it.Author = append(it.Author, csl.Name{Literal: v})
		case "FED":
			addName(it, "editor", parseNameComma(v))
		case "JT":
			it.ContainerTitle = v
		case "TA":
			it.ContainerTitleShort = v
		case "IS":
			if s, _, _ := strings.Cut(v, " "); s != "" && !strings.Contains(it.ISSN, s) {
				it.ISSN = strings.TrimPrefix(it.ISSN+", "+s, ", ")
			}
		case "VI":
			it.Volume = v
		case "IP":
			it.Issue = v
		case "PG":
			it.Page = v
		case "DP":
			date = v
		case "DEP":
			edate = v
		case "LID", "AID":
			if d, ok := strings.CutSuffix(v, " [doi]"); ok {
				setTextOnce(it, "DOI", d)
			} else if p, ok := strings.CutSuffix(v, " [pii]"); ok && t.tag == "LID" && pii == "" {
				pii = p
			} else {
				keep(&e, "medline:"+t.tag, v)
			}
		case "PMC":
			setTextOnce(it, "PMCID", v)
		case "MH", "OT":
			e.Tags = append(e.Tags, v)
		case "LA":
			setTextOnce(it, "language", v)
		case "PL":
			setTextOnce(it, "publisher-place", v)
		case "PB":
			setTextOnce(it, "publisher", v)
		case "ISBN":
			setTextOnce(it, "ISBN", v)
		case "CI":
			setTextOnce(it, "license", v)
		case "EN":
			setTextOnce(it, "edition", v)
		case "GN":
			e.Notes = append(e.Notes, v)
		default:
			keep(&e, "medline:"+t.tag, t.val)
		}
	}
	// FAU has the full names; AU, the initials, stands in for authors
	// without one ("et al." is not an author).
	if len(fau) > 0 {
		for _, n := range fau {
			it.Author = append(it.Author, parseNameComma(n))
		}
	} else {
		for _, n := range au {
			if !strings.EqualFold(n, "et al.") {
				it.Author = append(it.Author, parseNameInitials(n))
			}
		}
	}
	if bookTitle != "" {
		// NCBI Bookshelf: a book, or a chapter when the record has its
		// own title.
		if it.Title == "" {
			it.Type, it.Title = "book", bookTitle
		} else {
			it.Type, it.ContainerTitle = "chapter", bookTitle
		}
	} else {
		// The journal's country is not where the article was published.
		setText(it, "publisher-place", "")
	}
	if it.Page == "" {
		// An article with no pages is cited by its location id (an
		// article number), as Zotero reads it.
		it.Page = pii
	}
	if it.Issued = parseDate(date); it.Issued == nil {
		it.Issued = parseDate(edate)
	}
	return e
}

// pubmedTitle drops the full stop PubMed ends titles with and the square
// brackets around a translated title, as internal/ncbi does for PubMed
// XML, so both imports of one paper agree.
func pubmedTitle(t string) string {
	t = strings.TrimSuffix(t, ".")
	if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		t = t[1 : len(t)-1]
	}
	return t
}
