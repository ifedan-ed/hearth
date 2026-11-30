package bibfmt

import (
	"strings"

	"hearth/internal/ncbi"
)

// PubMed XML (PubmedArticleSet, as efetch returns it and PubMed's space
// saves it) is read by internal/ncbi, which Hearth's PubMed lookups use;
// this wraps its records as entries, MeSH headings and keywords becoming
// tags as they do from MEDLINE text. Its decoder knows only the XML and
// HTML entities and never fetches the DTD the files name.

func readPubMedXML(in *input, b *builder) error {
	body, err := in.all()
	if err != nil {
		return err
	}
	recs, err := ncbi.ParsePubMedXML(body)
	if err != nil {
		b.problem(0, "not PubMed XML that could be read")
		return nil
	}
	for _, r := range recs {
		rec := b.next()
		e := Entry{Item: r.CSL}
		e.Item.Title = b.text(rec, "title", e.Item.Title)
		e.Item.Abstract = b.text(rec, "abstract", e.Item.Abstract)
		e.Tags = append(append(e.Tags, r.MeSH...), r.Keywords...)
		if len(r.PubTypes) > 0 {
			keep(&e, "pubmed:PublicationType", strings.Join(r.PubTypes, "\n"))
		}
		if err := b.add(rec, e); err != nil {
			return err
		}
	}
	return nil
}
