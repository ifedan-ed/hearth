package references

import (
	"bytes"
	"context"

	"hearth/internal/bibfmt"
	"hearth/internal/fault"
)

// ExportFormat is a file format records are exported in, with its file
// extension and media type.
type ExportFormat struct {
	Format bibfmt.Format
	Ext    string
	Mime   string
}

// exportFormats are the formats offered for export (formatted
// bibliographies are made in the browser, with the citation styles).
var exportFormats = map[string]ExportFormat{
	"ris":        {bibfmt.Format("ris"), ".ris", "application/x-research-info-systems"},
	"bibtex":     {bibfmt.Format("bibtex"), ".bib", "application/x-bibtex"},
	"biblatex":   {bibfmt.Format("biblatex"), ".bib", "application/x-bibtex"},
	"csljson":    {bibfmt.Format("csljson"), ".json", "application/vnd.citationstyles.csl+json"},
	"endnotexml": {bibfmt.Format("endnotexml"), ".xml", "application/xml"},
	"zoterordf":  {bibfmt.Format("zoterordf"), ".rdf", "application/rdf+xml"},
}

// ExportScope picks what is exported: the given records, a collection's
// with those of the collections under it (as Zotero exports a
// collection), or (neither) the whole library.
type ExportScope struct {
	IDs        []int64
	Collection int64
}

// Export writes records in a format and says how the file is named and
// typed.
func (s *Service) Export(ctx context.Context, g Grant, format string, sc ExportScope) ([]byte, ExportFormat, error) {
	ef, ok := exportFormats[format]
	if !ok {
		return nil, ExportFormat{}, fault.Invalid("references_format", "Export as ris, bibtex, biblatex, csljson, endnotexml or zoterordf")
	}
	ids := sc.IDs
	if sc.Collection > 0 {
		rows, err := s.List(ctx, g, ListQuery{Collections: []int64{sc.Collection}, Deep: true})
		if err != nil {
			return nil, ef, err
		}
		ids = make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
	}
	entries, _, err := s.entries(ctx, ids, g.Library)
	if err != nil {
		return nil, ef, err
	}
	var b bytes.Buffer
	if err := bibfmt.Write(ef.Format, &b, entries); err != nil {
		return nil, ef, err
	}
	return b.Bytes(), ef, nil
}

// Bibliography is a library's records, or one collection's, as BibLaTeX
// for a Typst document (internal/typstbib), with each record's citation
// key: the same keys as Export's BibTeX and BibLaTeX (first author,
// year and the record's key, so a key never changes while the record is
// there), so @key in a document and a file exported from References
// agree.
func (s *Service) Bibliography(ctx context.Context, g Grant, collection int64) ([]byte, map[int64]string, error) {
	var ids []int64
	if collection > 0 {
		rows, err := s.List(ctx, g, ListQuery{Collections: []int64{collection}})
		if err != nil {
			return nil, nil, err
		}
		ids = make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
	}
	entries, of, err := s.entries(ctx, ids, g.Library)
	if err != nil {
		return nil, nil, err
	}
	keys := make(map[int64]string, len(entries))
	for i, e := range entries {
		keys[of[i]] = e.Key
	}
	var b bytes.Buffer
	if err := bibfmt.Write(bibfmt.Format("biblatex"), &b, entries); err != nil {
		return nil, nil, err
	}
	return b.Bytes(), keys, nil
}
