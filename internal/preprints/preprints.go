// Package preprints finds papers outside PubMed for the Copilot's
// literature tools (docs/copilot-v2.md, C2, "Literature"): arXiv, through
// its own query API, and preprint servers (bioRxiv, medRxiv, Research
// Square, SSRN, Preprints.org and others) through Europe PMC's search,
// which indexes them together. PubMed, PMC and Crossref stay with
// internal/ncbi, the one client for those services.
//
// Both services are free and keyless. Each is paced across every
// instance (arXiv asks for one request every three seconds; Europe PMC
// is held to five a second) through the Limiter Hearth passes (a Valkey
// pacer), and answers are kept for a while in the shared cache, so a
// question asked twice does not ask the service twice.
package preprints

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"hearth/internal/csl"
	"hearth/internal/netguard"
)

// The services' public addresses.
const (
	ArxivURL     = "https://export.arxiv.org/api/query"
	EuropePMCURL = "https://www.ebi.ac.uk/europepmc/webservices/rest/search"
)

// keepFor is how long an answer is kept in the cache.
const keepFor = 6 * time.Hour

// Limiter paces requests to one service.
type Limiter interface {
	Wait(ctx context.Context) error
}

// Cache keeps answers by key (internal/kv's cache).
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration)
}

// Config sets the client up; empty fields mean what their comments say.
type Config struct {
	// ArxivLimiter and EuropePMCLimiter pace the services; nil: a limiter
	// in this process at their rates.
	ArxivLimiter, EuropePMCLimiter Limiter
	// Cache keeps answers; nil: nothing is kept.
	Cache Cache
	// ArxivURL and EuropePMCURL replace the public addresses (tests).
	ArxivURL, EuropePMCURL string
	// AllowPrivate lets tests reach a local server.
	AllowPrivate bool
}

// Client asks arXiv and Europe PMC.
type Client struct {
	cfg  Config
	http *http.Client
}

// Paper is one paper found.
type Paper struct {
	// ID is the service's own: an arXiv number ("2401.01234v2") or Europe
	// PMC's ("PPR123456").
	ID       string
	Source   string // "arXiv" or the preprint server's name
	Title    string
	Authors  []string
	Year     int
	Date     string // "2024-01-03"
	Abstract string
	DOI      string
	URL      string
	// Category is arXiv's primary subject ("cs.CL"); "" elsewhere.
	Category string
}

// New is a client.
func New(cfg Config) *Client {
	if cfg.ArxivURL == "" {
		cfg.ArxivURL = ArxivURL
	}
	if cfg.EuropePMCURL == "" {
		cfg.EuropePMCURL = EuropePMCURL
	}
	if cfg.ArxivLimiter == nil {
		cfg.ArxivLimiter = rate.NewLimiter(rate.Every(3*time.Second), 1)
	}
	if cfg.EuropePMCLimiter == nil {
		cfg.EuropePMCLimiter = rate.NewLimiter(5, 1)
	}
	t := &http.Transport{
		DialContext:         netguard.InternetDialer(10*time.Second, cfg.AllowPrivate).DialContext,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second,
	}
	return &Client{cfg: cfg, http: &http.Client{Transport: t, Timeout: 30 * time.Second}}
}

// get fetches an address, from the cache when it was asked lately.
func (c *Client) get(ctx context.Context, lim Limiter, u string) ([]byte, error) {
	key := "preprints:" + u
	if c.cfg.Cache != nil {
		if b, ok := c.cfg.Cache.Get(ctx, key); ok {
			return b, nil
		}
	}
	if err := lim.Wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Hearth (literature search)")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the service could not be reached: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the service answered %d", res.StatusCode)
	}
	if c.cfg.Cache != nil {
		c.cfg.Cache.Set(ctx, key, body, keepFor)
	}
	return body, nil
}

// arxivFeed is the Atom answer's parts used here.
type arxivFeed struct {
	Entries []struct {
		ID        string `xml:"id"`
		Title     string `xml:"title"`
		Summary   string `xml:"summary"`
		Published string `xml:"published"`
		Authors   []struct {
			Name string `xml:"name"`
		} `xml:"author"`
		DOI     string `xml:"http://arxiv.org/schemas/atom doi"`
		Primary struct {
			Term string `xml:"term,attr"`
		} `xml:"http://arxiv.org/schemas/atom primary_category"`
	} `xml:"entry"`
}

// arxivID reads "2401.01234v2" (or an old "hep-th/9901001") from an
// arXiv address or number, with or without "arXiv:".
var arxivID = regexp.MustCompile(`(?i)(?:arxiv\.org/(?:abs|pdf)/|arxiv:)?((?:\d{4}\.\d{4,5}|[a-z-]+(?:\.[a-z]{2})?/\d{7})(?:v\d+)?)`)

// ArxivID is the arXiv number in s, if it names one.
func ArxivID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	m := arxivID.FindStringSubmatch(s)
	if m == nil || (len(m[0]) != len(s) && !strings.Contains(strings.ToLower(s), "arxiv")) {
		return "", false
	}
	return m[1], true
}

// Arxiv searches arXiv (words in any field), newest relevance first.
func (c *Client) Arxiv(ctx context.Context, query string, limit int) ([]Paper, error) {
	q := url.Values{"search_query": {"all:" + query}, "start": {"0"}, "max_results": {fmt.Sprint(limit)}, "sortBy": {"relevance"}}
	return c.arxiv(ctx, c.cfg.ArxivURL+"?"+q.Encode())
}

// ArxivPaper is one arXiv paper by its number.
func (c *Client) ArxivPaper(ctx context.Context, id string) (Paper, error) {
	ps, err := c.arxiv(ctx, c.cfg.ArxivURL+"?"+url.Values{"id_list": {id}}.Encode())
	if err != nil {
		return Paper{}, err
	}
	if len(ps) == 0 || ps[0].Title == "" {
		return Paper{}, ErrNotFound
	}
	return ps[0], nil
}

// ErrNotFound: no such paper.
var ErrNotFound = errors.New("no such paper")

func (c *Client) arxiv(ctx context.Context, u string) ([]Paper, error) {
	body, err := c.get(ctx, c.cfg.ArxivLimiter, u)
	if err != nil {
		return nil, err
	}
	var f arxivFeed
	if err := xml.Unmarshal(body, &f); err != nil {
		return nil, fmt.Errorf("arXiv's answer could not be read: %w", err)
	}
	var out []Paper
	for _, e := range f.Entries {
		id := e.ID
		if m, ok := ArxivID(id); ok {
			id = m
		}
		p := Paper{ID: id, Source: "arXiv", Title: oneLine(e.Title), Abstract: oneLine(e.Summary), DOI: e.DOI,
			URL: "https://arxiv.org/abs/" + id, Category: e.Primary.Term}
		if len(e.Published) >= 10 {
			p.Date = e.Published[:10]
			fmt.Sscan(e.Published[:4], &p.Year)
		}
		for _, a := range e.Authors {
			p.Authors = append(p.Authors, oneLine(a.Name))
		}
		out = append(out, p)
	}
	return out, nil
}

// Preprints searches the preprint servers Europe PMC indexes.
func (c *Client) Preprints(ctx context.Context, query string, limit int) ([]Paper, error) {
	q := url.Values{"query": {"(" + query + ") AND SRC:PPR"}, "format": {"json"}, "pageSize": {fmt.Sprint(limit)},
		"resultType": {"core"}, "sort": {"RELEVANCE"}}
	body, err := c.get(ctx, c.cfg.EuropePMCLimiter, c.cfg.EuropePMCURL+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var r struct {
		ResultList struct {
			Result []struct {
				ID           string `json:"id"`
				Title        string `json:"title"`
				AuthorString string `json:"authorString"`
				PubYear      string `json:"pubYear"`
				FirstPubDate string `json:"firstPublicationDate"`
				DOI          string `json:"doi"`
				AbstractText string `json:"abstractText"`
				BookOrReport struct {
					Publisher string `json:"publisher"`
				} `json:"bookOrReportDetails"`
			} `json:"result"`
		} `json:"resultList"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("Europe PMC's answer could not be read: %w", err)
	}
	var out []Paper
	for _, x := range r.ResultList.Result {
		p := Paper{ID: x.ID, Source: x.BookOrReport.Publisher, Title: oneLine(x.Title), DOI: x.DOI, Date: x.FirstPubDate,
			Abstract: oneLine(stripTags(x.AbstractText)), URL: "https://europepmc.org/article/PPR/" + x.ID}
		if p.Source == "" {
			p.Source = "preprint"
		}
		if x.DOI != "" {
			p.URL = "https://doi.org/" + x.DOI
		}
		fmt.Sscan(x.PubYear, &p.Year)
		for _, a := range strings.Split(strings.TrimSuffix(x.AuthorString, "."), ",") {
			if a = strings.TrimSpace(a); a != "" {
				p.Authors = append(p.Authors, a)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// CSL is the paper as a reference (References' records are CSL).
func (p Paper) CSL() csl.Item {
	it := csl.Item{Type: "article", Title: p.Title, Abstract: p.Abstract, DOI: p.DOI, URL: p.URL, Publisher: p.Source}
	if p.Source == "arXiv" {
		it.Number = p.ID
		it.Publisher = "arXiv"
	}
	if p.Year > 0 {
		it.Issued = &csl.Date{DateParts: [][]any{{p.Year}}}
	}
	for _, a := range p.Authors {
		fs := strings.Fields(a)
		switch {
		case len(fs) == 0:
		case p.Source == "arXiv" && len(fs) > 1:
			// arXiv writes given names first.
			it.Author = append(it.Author, csl.Name{Family: fs[len(fs)-1], Given: strings.Join(fs[:len(fs)-1], " ")})
		case len(fs) > 1:
			// Europe PMC writes "Smith J".
			it.Author = append(it.Author, csl.Name{Family: strings.Join(fs[:len(fs)-1], " "), Given: fs[len(fs)-1]})
		default:
			it.Author = append(it.Author, csl.Name{Literal: a})
		}
	}
	return it
}

var tags = regexp.MustCompile(`<[^>]+>`)

func stripTags(s string) string { return tags.ReplaceAllString(s, " ") }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
