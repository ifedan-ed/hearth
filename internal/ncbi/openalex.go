package ncbi

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
)

// Work is a paper as OpenAlex lists it for a title search: what is
// needed to judge whether it is the paper a record means, and its DOI.
type Work struct {
	DOI     string   // normalised (NormalizeDOI); "" when OpenAlex knows none
	Title   string   // as OpenAlex writes it
	Year    int      // 0 when unknown
	Type    string   // OpenAlex's ("article", "dissertation", "letter")
	Authors []string // display names, in order, given names first
}

// WorksByTitle asks OpenAlex for the works whose titles hold the words of
// title (its title search, best matches first, at most ten). It is
// for finding a DOI for a record that came without one; the caller
// decides which, if any, is the record's paper. ErrNoTitleLookups when
// this server has no OpenAlex key.
func (c *Client) WorksByTitle(ctx context.Context, title string) ([]Work, error) {
	if c.cfg.OpenAlexKey == "" {
		return nil, ErrNoTitleLookups
	}
	words := titleWords(title)
	if words == "" {
		return nil, nil
	}
	q := url.Values{"filter": {"title.search:" + words}, "per-page": {"10"},
		"select": {"doi,title,publication_year,type,authorships"}, "api_key": {c.cfg.OpenAlexKey}}
	body, err := c.get(ctx, call{service: "OpenAlex", url: c.cfg.OpenAlexURL + "/works?" + q.Encode(), limiter: c.oaLimit, cacheFor: recordFor})
	if err != nil {
		return nil, err
	}
	return OpenAlexWorks(body)
}

// titleWords is a title as words only: OpenAlex's filter syntax gives
// commas, colons and pipes meanings of their own.
func titleWords(t string) string {
	return strings.Join(strings.FieldsFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// OpenAlexWorks reads a works search's answer.
func OpenAlexWorks(body []byte) ([]Work, error) {
	var ans struct {
		Results []struct {
			DOI         string `json:"doi"`
			Title       string `json:"title"`
			Year        int    `json:"publication_year"`
			Type        string `json:"type"`
			Authorships []struct {
				Author struct {
					Name string `json:"display_name"`
				} `json:"author"`
			} `json:"authorships"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &ans); err != nil {
		return nil, &Error{Service: "OpenAlex", Message: "the answer could not be read"}
	}
	out := make([]Work, 0, len(ans.Results))
	for _, r := range ans.Results {
		w := Work{DOI: NormalizeDOI(r.DOI), Title: strings.TrimSpace(r.Title), Year: r.Year, Type: r.Type}
		for _, a := range r.Authorships {
			if n := strings.TrimSpace(a.Author.Name); n != "" {
				w.Authors = append(w.Authors, n)
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// FirstFamily is the family name of a work's first author, by the same
// reading as Open Library's names (personName); "" with no authors.
func (w Work) FirstFamily() string {
	if len(w.Authors) == 0 {
		return ""
	}
	n := personName(w.Authors[0])
	if n.Family == "" {
		return n.Literal
	}
	return n.Family
}
