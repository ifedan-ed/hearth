package ncbi

import (
	"context"
	"encoding/xml"
	"net/url"
	"strings"
)

// Spell asks PubMed's ESpell for a corrected spelling of search terms
// ("rheumatik hart desease" -> "rheumatic heart disease"), or "" when it
// has none or the correction is the terms themselves. It is one request,
// cached as long as a record (spellings do not change by the hour) and
// paced and keyed as every E-utility call; the caller asks only when a
// search found little, so an ordinary search costs nothing more.
func (c *Client) Spell(ctx context.Context, terms string) (string, error) {
	terms = strings.TrimSpace(terms)
	if terms == "" {
		return "", nil
	}
	v := url.Values{"db": {"pubmed"}, "term": {terms}}
	body, err := c.get(ctx, c.eutils("PubMed", "espell", v, recordFor))
	if err != nil {
		return "", err
	}
	return parseSpell(body, terms)
}

// parseSpell reads ESpell's answer (XML only; its DOCTYPE names a DTD
// that encoding/xml never fetches) and keeps a correction that differs
// from the terms other than in letter case.
func parseSpell(body []byte, terms string) (string, error) {
	var out struct {
		Corrected string `xml:"CorrectedQuery"`
	}
	d := xml.NewDecoder(strings.NewReader(string(body)))
	d.Strict = false
	if err := d.Decode(&out); err != nil {
		return "", &Error{Service: "PubMed", Message: "the spelling answer could not be read"}
	}
	fixed := strings.Join(strings.Fields(out.Corrected), " ")
	if fixed == "" || strings.EqualFold(fixed, strings.Join(strings.Fields(terms), " ")) {
		return "", nil
	}
	return fixed, nil
}
