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
	k := c.eutils("PubMed", "espell", v, recordFor)
	// An answer saying ESpell failed is not kept for a week (it was: once
	// NCBI's speller was down, 2026-12-10, a misspelt search had no "Did
	// you mean" for a week after it came back).
	k.keep = func(b []byte) bool { _, err := parseSpell(b, terms); return err == nil }
	body, err := c.get(ctx, k)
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
		// ESpell's own failure, answered with 200 ("Couldn't resolve
		// #PubmedSpellSrv, the address table is empty").
		Failed string `xml:"ERROR"`
	}
	d := xml.NewDecoder(strings.NewReader(string(body)))
	d.Strict = false
	if err := d.Decode(&out); err != nil {
		return "", &Error{Service: "PubMed", Message: "the spelling answer could not be read"}
	}
	if msg := strings.TrimSpace(out.Failed); msg != "" {
		return "", &Error{Service: "PubMed", Message: "the speller failed: " + msg}
	}
	fixed := strings.Join(strings.Fields(out.Corrected), " ")
	if fixed == "" || strings.EqualFold(fixed, strings.Join(strings.Fields(terms), " ")) {
		return "", nil
	}
	return fixed, nil
}
