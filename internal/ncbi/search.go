package ncbi

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"hearth/internal/csl"
)

// Query is a PubMed search. Terms is PubMed's own query language (plain
// words work; field tags such as [au], [ti], [mh] too); the filters are
// added to it as PubMed's own filters would be.
type Query struct {
	Terms string
	// FromYear and ToYear bound the publication date (0: open).
	FromYear, ToYear int
	// Types keeps only these publication types, any of them, by PubMed's
	// names: "Review", "Systematic Review", "Meta-Analysis",
	// "Randomized Controlled Trial", "Clinical Trial", "Guideline", ...
	Types []string
	// FreeFullText keeps papers with a free full text somewhere.
	FreeFullText bool
	// Sort: "relevance" (PubMed's Best Match, the default) or "date"
	// (newest first).
	Sort string
	// Offset and Limit page the results; Limit is 1 to 200 (20 when 0).
	Offset, Limit int
}

// Hits is one page of a search's results.
type Hits struct {
	// Total is how many papers match in all.
	Total int `json:"total"`
	// PMIDs in the order asked for.
	PMIDs []string `json:"pmids"`
	// Translation is how PubMed read the terms (shown to a person who
	// wonders why a paper is there).
	Translation string `json:"translation,omitempty"`
}

// term is the query with its filters in PubMed's syntax.
func (q Query) term() string {
	parts := []string{"(" + strings.TrimSpace(q.Terms) + ")"}
	if len(q.Types) > 0 {
		var ts []string
		for _, t := range q.Types {
			if t = strings.TrimSpace(strings.Trim(t, `"[]`)); t != "" {
				ts = append(ts, `"`+t+`"[pt]`)
			}
		}
		if len(ts) > 0 {
			parts = append(parts, "("+strings.Join(ts, " OR ")+")")
		}
	}
	if q.FreeFullText {
		parts = append(parts, "free full text[sb]")
	}
	return strings.Join(parts, " AND ")
}

// Search asks PubMed for the papers matching q: one esearch call.
func (c *Client) Search(ctx context.Context, q Query) (Hits, error) {
	if strings.TrimSpace(q.Terms) == "" {
		return Hits{}, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 200)
	v := url.Values{"db": {"pubmed"}, "term": {q.term()}, "retmode": {"json"},
		"retstart": {strconv.Itoa(max(q.Offset, 0))}, "retmax": {strconv.Itoa(limit)}}
	if q.Sort == "date" {
		v.Set("sort", "pub_date")
	} else {
		v.Set("sort", "relevance")
	}
	if q.FromYear > 0 || q.ToYear > 0 {
		from, to := q.FromYear, q.ToYear
		if from == 0 {
			from = 1800
		}
		if to == 0 {
			to = 3000
		}
		v.Set("datetype", "pdat")
		v.Set("mindate", strconv.Itoa(from))
		v.Set("maxdate", strconv.Itoa(to))
	}
	body, err := c.get(ctx, c.eutils("PubMed", "esearch", v, searchFor))
	if err != nil {
		return Hits{}, err
	}
	var out struct {
		Result struct {
			Count            string   `json:"count"`
			IDList           []string `json:"idlist"`
			QueryTranslation string   `json:"querytranslation"`
			ErrorList        struct {
				PhrasesNotFound []string `json:"phrasesnotfound"`
			} `json:"errorlist"`
		} `json:"esearchresult"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Hits{}, &Error{Service: "PubMed", Message: "the search answer could not be read"}
	}
	n, _ := strconv.Atoi(out.Result.Count)
	return Hits{Total: n, PMIDs: out.Result.IDList, Translation: out.Result.QueryTranslation}, nil
}

// Summary is a paper as a search result shows it, from esummary: enough
// to list and to cite (initials only, no abstract). Records has the full
// record.
type Summary struct {
	PMID    string   `json:"pmid"`
	PMCID   string   `json:"pmcid,omitempty"`
	DOI     string   `json:"doi,omitempty"`
	Title   string   `json:"title"`
	Authors []string `json:"authors"` // "Smith J", as PubMed writes them
	Journal string   `json:"journal"` // the abbreviation
	Year    int      `json:"year,omitempty"`
	// PubDate is PubMed's text ("2019 Jun 10").
	PubDate  string   `json:"pubDate,omitempty"`
	Volume   string   `json:"volume,omitempty"`
	Issue    string   `json:"issue,omitempty"`
	Pages    string   `json:"pages,omitempty"`
	PubTypes []string `json:"pubTypes,omitempty"`
}

// Summaries reads the papers' summaries, in the order of pmids (unknown
// ones left out): one esummary call for up to 200.
func (c *Client) Summaries(ctx context.Context, pmids []string) ([]Summary, error) {
	pmids = cleanPMIDs(pmids)
	if len(pmids) == 0 {
		return nil, nil
	}
	var out []Summary
	for start := 0; start < len(pmids); start += 200 {
		chunk := pmids[start:min(start+200, len(pmids))]
		v := url.Values{"db": {"pubmed"}, "id": {strings.Join(chunk, ",")}, "retmode": {"json"}}
		body, err := c.get(ctx, c.eutils("PubMed", "esummary", v, recordFor))
		if err != nil {
			return nil, err
		}
		got, err := parseSummaries(body)
		if err != nil {
			return nil, err
		}
		for _, id := range chunk {
			if s, ok := got[id]; ok {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

func parseSummaries(body []byte) (map[string]Summary, error) {
	var raw struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, &Error{Service: "PubMed", Message: "the summaries could not be read"}
	}
	out := map[string]Summary{}
	for id, r := range raw.Result {
		if id == "uids" {
			continue
		}
		var d struct {
			UID     string `json:"uid"`
			Error   string `json:"error"`
			PubDate string `json:"pubdate"`
			Source  string `json:"source"`
			Title   string `json:"title"`
			Volume  string `json:"volume"`
			Issue   string `json:"issue"`
			Pages   string `json:"pages"`
			Authors []struct {
				Name     string `json:"name"`
				AuthType string `json:"authtype"`
			} `json:"authors"`
			PubType    []string `json:"pubtype"`
			ArticleIDs []struct {
				IDType string `json:"idtype"`
				Value  string `json:"value"`
			} `json:"articleids"`
		}
		if json.Unmarshal(r, &d) != nil || d.Error != "" || d.UID == "" {
			continue
		}
		s := Summary{PMID: d.UID, Title: strings.TrimSpace(d.Title), Journal: d.Source, PubDate: d.PubDate,
			Volume: d.Volume, Issue: d.Issue, Pages: d.Pages, PubTypes: d.PubType, Year: leadingYear(d.PubDate)}
		for _, a := range d.Authors {
			if a.AuthType == "Author" || a.AuthType == "CollectiveName" {
				s.Authors = append(s.Authors, a.Name)
			}
		}
		for _, a := range d.ArticleIDs {
			switch a.IDType {
			case "doi":
				s.DOI = NormalizeDOI(a.Value)
			case "pmc":
				s.PMCID = a.Value
			}
		}
		out[s.PMID] = s
	}
	return out, nil
}

// CSL is the summary as a CSL item, for citing a search result before
// its full record is read (names as family and initials).
func (s Summary) CSL() csl.Item {
	it := csl.Item{ID: "pmid:" + s.PMID, Type: "article-journal", Title: strings.TrimSuffix(s.Title, "."),
		ContainerTitle: s.Journal, ContainerTitleShort: s.Journal, Volume: s.Volume, Issue: s.Issue, Page: s.Pages,
		PMID: s.PMID, PMCID: s.PMCID, DOI: s.DOI, Issued: csl.NewDate(s.Year, 0, 0)}
	for _, a := range s.Authors {
		family, given := a, ""
		if i := strings.LastIndexByte(a, ' '); i > 0 && isInitials(a[i+1:]) {
			family, given = a[:i], a[i+1:]
		}
		if given == "" && strings.Count(a, " ") > 2 {
			it.Author = append(it.Author, csl.Name{Literal: a})
			continue
		}
		it.Author = append(it.Author, csl.Name{Family: family, Given: given})
	}
	return it
}

func isInitials(s string) bool {
	if s == "" || len(s) > 4 {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// leadingYear is the year a PubMed date text starts with ("2019 Jun 10",
// "2019 Spring", "2018-2019").
func leadingYear(s string) int {
	if len(s) >= 4 {
		if y, err := strconv.Atoi(s[:4]); err == nil {
			return y
		}
	}
	return 0
}

// cleanPMIDs keeps the PMIDs that are numbers, once each, in order.
func cleanPMIDs(ids []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if pm, ok := ParsePMID(id); ok && !seen[pm] {
			seen[pm] = true
			out = append(out, pm)
		}
	}
	return out
}
