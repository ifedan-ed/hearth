package ncbi

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// IDs are one paper's identifiers, as far as they are known.
type IDs struct {
	PMID  string `json:"pmid,omitempty"`
	PMCID string `json:"pmcid,omitempty"`
	DOI   string `json:"doi,omitempty"`
}

// NormalizeDOI is a DOI as Hearth stores and compares it: without the
// resolver address or "doi:" in front, trimmed of the punctuation a
// sentence leaves after it, in lower case (DOIs are case-insensitive).
// "" when s holds no DOI.
func NormalizeDOI(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	for _, p := range []string{"https://doi.org/", "http://doi.org/", "https://dx.doi.org/", "http://dx.doi.org/", "doi.org/", "doi:", "doi "} {
		if strings.HasPrefix(low, p) {
			s, low = strings.TrimSpace(s[len(p):]), strings.TrimSpace(low[len(p):])
		}
	}
	s = strings.TrimRight(s, ".,;)]}>\"'")
	if !strings.HasPrefix(s, "10.") || !strings.Contains(s, "/") {
		return ""
	}
	if u, err := url.PathUnescape(s); err == nil {
		s = u
	}
	return strings.ToLower(s)
}

// ParsePMID reads a PubMed ID ("31194879", "PMID: 31194879",
// "pubmed/31194879").
func ParsePMID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	for _, p := range []string{"https://pubmed.ncbi.nlm.nih.gov/", "http://pubmed.ncbi.nlm.nih.gov/", "pmid:", "pmid", "pubmed/"} {
		if strings.HasPrefix(low, p) {
			s, low = strings.TrimSpace(s[len(p):]), strings.TrimSpace(low[len(p):])
		}
	}
	s = strings.TrimRight(s, "/")
	if s == "" || len(s) > 9 {
		return "", false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 {
		return "", false
	}
	return strconv.FormatUint(n, 10), true
}

// ParsePMCID reads a PMC ID ("PMC3531190", "pmc3531190", a PMC address).
func ParsePMCID(s string) (string, bool) {
	m := pmcInText.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	n, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil || n == 0 || len(m[1]) > 10 {
		return "", false
	}
	return "PMC" + strconv.FormatUint(n, 10), true
}

// pmcInText is "PMC" and its number, anywhere (a version suffix such as
// ".2" is not part of it).
var pmcInText = regexp.MustCompile(`(?i)PMC(\d+)`)

// doiInText finds DOIs in running text (Crossref's recommended pattern,
// widened for the characters real DOIs use).
var doiInText = regexp.MustCompile(`(?i)\b10\.\d{4,9}/[-._;()/:a-z0-9<>\[\]]+`)

// pmidInText finds "PMID: 123" or "PMID 123" in text.
var pmidInText = regexp.MustCompile(`(?i)\bPMID:?\s*(\d{1,9})\b`)

// FindIDs lists the identifiers written in a text (a PDF's first pages, a
// pasted list), each once, in the order found. A list of bare numbers
// counts as PMIDs only when the text holds nothing else (FindList).
func FindIDs(text string) []IDs {
	var out []IDs
	seen := map[string]bool{}
	for _, m := range doiInText.FindAllString(text, -1) {
		if d := NormalizeDOI(m); d != "" && !seen[d] {
			seen[d] = true
			out = append(out, IDs{DOI: d})
		}
	}
	for _, m := range pmidInText.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, IDs{PMID: m[1]})
		}
	}
	return out
}

// FindList reads a pasted list of identifiers, one or more per line,
// separated by spaces, commas or semicolons: DOIs, PMIDs (bare numbers
// too) and PMCIDs, each once in order. What is not an identifier is
// returned in rest, so a person sees what was not understood.
func FindList(text string) (ids []IDs, rest []string) {
	seen := map[IDs]bool{}
	WalkList(text, func(tok string, id IDs) {
		if id == (IDs{}) {
			rest = append(rest, tok)
		} else if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	})
	return ids, rest
}

// WalkList visits each input in a pasted list, including repeats. The
// original spelling can be pasted again even when a normalised DOI
// contains a separator. An unrecognised input has an empty IDs value.
func WalkList(text string, visit func(string, IDs)) {
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t' }) {
		tok = strings.TrimSpace(tok)
		// In "PMID: 123" only the number is an input.
		if tok == "" || labels[strings.ToLower(strings.TrimSuffix(tok, ":"))] {
			continue
		}
		var id IDs
		if d := NormalizeDOI(tok); d != "" {
			id.DOI = d
		} else if p, ok := ParsePMCID(tok); ok {
			id.PMCID = p
		} else if p, ok := ParsePMID(tok); ok {
			id.PMID = p
		}
		visit(tok, id)
	}
}

// labels are the words people write before an identifier.
var labels = map[string]bool{"pmid": true, "pmcid": true, "doi": true, "pmc": true}

// Convert completes identifiers through PMC's ID converter: a PMID gets
// its PMCID and DOI, a DOI its PMID and PMCID, and so on. Only papers in
// PMC are known to the converter; the others come back as they went in.
// Up to 200 identifiers of one kind go in one request.
func (c *Client) Convert(ctx context.Context, ids []IDs) ([]IDs, error) {
	out := make([]IDs, len(ids))
	copy(out, ids)
	byKind := map[string][]int{}
	for i, id := range ids {
		switch {
		case id.PMCID != "":
			byKind["pmcid"] = append(byKind["pmcid"], i)
		case id.PMID != "":
			byKind["pmid"] = append(byKind["pmid"], i)
		case id.DOI != "":
			byKind["doi"] = append(byKind["doi"], i)
		}
	}
	for _, kind := range []string{"pmcid", "pmid", "doi"} {
		idx := byKind[kind]
		for start := 0; start < len(idx); start += 200 {
			part := idx[start:min(start+200, len(idx))]
			vals := make([]string, len(part))
			for j, i := range part {
				vals[j] = map[string]string{"pmcid": ids[i].PMCID, "pmid": ids[i].PMID, "doi": ids[i].DOI}[kind]
			}
			got, err := c.convert(ctx, kind, vals)
			if err != nil {
				return nil, err
			}
			for j, i := range part {
				if g, ok := got[strings.ToLower(vals[j])]; ok {
					out[i] = merge(out[i], g)
				}
			}
		}
	}
	return out, nil
}

func merge(a, b IDs) IDs {
	if a.PMID == "" {
		a.PMID = b.PMID
	}
	if a.PMCID == "" {
		a.PMCID = b.PMCID
	}
	if a.DOI == "" {
		a.DOI = b.DOI
	}
	return a
}

// convert is one ID converter request; the answer is keyed by the
// requested id in lower case.
func (c *Client) convert(ctx context.Context, kind string, vals []string) (map[string]IDs, error) {
	q := url.Values{"ids": {strings.Join(vals, ",")}, "idtype": {kind}, "format": {"json"}, "tool": {c.cfg.Tool}}
	if c.cfg.Email != "" {
		q.Set("email", c.cfg.Email)
	}
	return read(ctx, c, call{service: "ID converter", url: c.cfg.IDConvURL + "?" + q.Encode(), limiter: c.ncbiLimit, cacheFor: idsFor}, parseIDs)
}

// parseIDs reads the ID converter's answer.
func parseIDs(body []byte) (map[string]IDs, error) {
	var ans struct {
		Status  string `json:"status"`
		Records []struct {
			Requested string          `json:"requested-id"`
			PMID      json.RawMessage `json:"pmid"`
			PMCID     string          `json:"pmcid"`
			DOI       string          `json:"doi"`
			Status    string          `json:"status"`
		} `json:"records"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &ans); err != nil {
		return nil, &Error{Service: "ID converter", Message: "the answer could not be read"}
	}
	if ans.Status != "ok" {
		msg := "refused the request"
		if len(ans.Errors) > 0 {
			msg = ans.Errors[0].Message
		}
		return nil, &Error{Service: "ID converter", Message: msg}
	}
	out := map[string]IDs{}
	for _, r := range ans.Records {
		if r.Status == "error" {
			continue
		}
		pmid := strings.Trim(string(r.PMID), `"`)
		if pmid == "null" {
			pmid = ""
		}
		out[strings.ToLower(r.Requested)] = IDs{PMID: pmid, PMCID: r.PMCID, DOI: NormalizeDOI(r.DOI)}
	}
	return out, nil
}
