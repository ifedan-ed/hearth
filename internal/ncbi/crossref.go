package ncbi

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"hearth/internal/csl"
)

// DOI looks a DOI up at Crossref and returns its citation as CSL-JSON
// (Crossref's own CSL transform, trimmed to CSL's variables: its answer
// also carries the paper's whole reference list, funders and links,
// which a library has no use for). ErrNotFound when Crossref does not
// know the DOI (DataCite DOIs, for data sets, are not looked up).
func (c *Client) DOI(ctx context.Context, doi string) (csl.Item, error) {
	d := NormalizeDOI(doi)
	if d == "" {
		return csl.Item{}, ErrNotFound
	}
	u := c.cfg.CrossrefURL + "/works/" + url.PathEscape(d) + "/transform/application/vnd.citationstyles.csl+json"
	if c.cfg.CrossrefMailto != "" {
		u += "?mailto=" + url.QueryEscape(c.cfg.CrossrefMailto)
	}
	body, err := c.get(ctx, call{service: "Crossref", url: u, limiter: c.crLimit, cacheFor: recordFor})
	if err != nil {
		return csl.Item{}, err
	}
	it, err := CrossrefCSL(body)
	if err != nil {
		return csl.Item{}, err
	}
	return it, nil
}

// CrossrefCSL reads Crossref's CSL answer, keeping CSL's own variables.
func CrossrefCSL(body []byte) (csl.Item, error) { return registryCSL("Crossref", body) }

// registryCSL reads a DOI registry's CSL answer (Crossref's or
// DataCite's), keeping CSL's own variables.
func registryCSL(service string, body []byte) (csl.Item, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(body, &all); err != nil {
		return csl.Item{}, &Error{Service: service, Message: "the answer could not be read"}
	}
	for k := range all {
		if !csl.IsVariable(k) {
			delete(all, k)
		}
	}
	// Crossref sends the title as text here, and as a list in its own
	// format; take the first of a list.
	for _, k := range []string{"title", "container-title", "container-title-short", "ISSN", "ISBN"} {
		if v, ok := all[k]; ok && len(v) > 0 && v[0] == '[' {
			var list []string
			if json.Unmarshal(v, &list) == nil && len(list) > 0 {
				b, _ := json.Marshal(list[0])
				all[k] = b
			} else {
				delete(all, k)
			}
		}
	}
	b, _ := json.Marshal(all)
	var it csl.Item
	if err := json.Unmarshal(b, &it); err != nil {
		return csl.Item{}, &Error{Service: service, Message: "the answer could not be read"}
	}
	if t, ok := crossrefTypes[it.Type]; ok {
		it.Type = t
	}
	it.DOI = NormalizeDOI(it.DOI)
	it.ID = "doi:" + it.DOI
	it.Title = strings.TrimSpace(it.Title)
	for i := range it.Author {
		it.Author[i] = cleanName(it.Author[i])
	}
	return it, nil
}

// crossrefTypes are the CSL types of Crossref's own type names, which
// its CSL answer gives as they are ("journal-article"): taken as they
// came, every article was stored as a "document".
var crossrefTypes = map[string]string{
	"journal-article": "article-journal", "book-chapter": "chapter", "book-section": "chapter", "book-part": "chapter",
	"proceedings-article": "paper-conference", "posted-content": "article", "dissertation": "thesis",
	"monograph": "book", "edited-book": "book", "reference-book": "book", "book-set": "book", "book-series": "book",
	"peer-review": "review", "reference-entry": "entry", "component": "document", "journal": "periodical",
	"journal-issue": "periodical", "report-component": "report", "report-series": "report", "standard": "standard",
	"database": "dataset", "other": "document",
}

// cleanName drops what Crossref adds to a name that CSL does not have
// (sequence, affiliation are already gone by type; ORCID stays out), and
// splits a person DataCite sends as one literal "Family, Given" into its
// parts, so the first author's family name is known (an organisation
// with a comma in its name has more words before or after it, and stays
// whole).
func cleanName(n csl.Name) csl.Name {
	n.Family, n.Given = strings.TrimSpace(n.Family), strings.TrimSpace(n.Given)
	if n.Family == "" && n.Given == "" && strings.Count(n.Literal, ",") == 1 {
		fam, giv, _ := strings.Cut(n.Literal, ",")
		fam, giv = strings.TrimSpace(fam), strings.TrimSpace(giv)
		if fam != "" && giv != "" && len(strings.Fields(fam)) <= 3 && len(strings.Fields(giv)) <= 3 {
			return csl.Name{Family: fam, Given: giv}
		}
	}
	return n
}
