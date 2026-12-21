// Package ncbi is Hearth's one client for the literature services it
// reads: NCBI's E-utilities for PubMed (esearch, esummary, efetch) and
// PMC's open full text (efetch on db=pmc, JATS), PMC's ID converter
// (PMID, PMCID and DOI into one another), Crossref and DataCite for
// looking a DOI up (datacite.go), Open Library for an ISBN
// (openlibrary.go) and OpenAlex for finding a paper's DOI by its title
// (openalex.go). References (internal/references) and the Copilot's
// literature tools both use it; neither talks to these services any
// other way.
//
// What NCBI asks of a client, done here once:
//   - tool and email on every request, and an API key when there is one
//     (each its own setting: NCBI_TOOL, NCBI_EMAIL, NCBI_API_KEY_FILE);
//   - at most 3 requests a second without a key and 10 with one, across
//     every Hearth instance (the Limiter is shared through Valkey in
//     production; see Config.NCBILimiter);
//
// Which key a request carries is decided here, once, for every caller
// (Maintainer, 2026-11-25): a person's own key when they set one in Hearth,
// else the deployment's, else none. A caller cannot ask without saying
// for whom: the lookups are methods of the Client that Service.For gives
// for one person. Each key has its own pace (a person's key its own 10 a
// second; the deployment's shared by everyone without one). A person's
// key that NCBI refuses fails their lookups with ErrPersonalKey: it is
// never quietly replaced by the deployment's. Cached answers are shared
// across keys (the data is public; no key is part of a cache key).
//   - backing off when told to (HTTP 429 or the "API rate limit exceeded"
//     answer), with a few retries, then a clear error.
//
// Crossref's polite pool wants a mailto address (CROSSREF_MAILTO) and
// asks for at most 10 requests a second; it has its own limiter. The
// address also goes in the User-Agent of every request, which is what
// Open Library asks of a client. DataCite (3,000 requests in five
// minutes), OpenAlex (10 a second) and Open Library (one a second) have
// their own limiters too. OpenAlex is asked only with the deployment's
// key (OPENALEX_API_KEY_FILE): without one its free allowance is a
// handful of requests a day shared by everyone at the server's address,
// so title lookups are off rather than failing at random.
//
// Answers are cached (Config.Cache): searches for ten minutes, records and
// full texts for a week, ID conversions for a month; PubMed records change
// rarely and a library re-reads the same papers often.
//
// Connections go through netguard: these are fixed public hosts, but a
// misconfigured resolver must not turn a lookup into a request inside
// Hearth's own network. Tests point the base addresses at a local server
// and set AllowPrivate.
//
// No model is called anywhere here: searching is PubMed's own.
package ncbi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"hearth/internal/netguard"
)

// The services' public addresses.
const (
	EutilsURL      = "https://eutils.ncbi.nlm.nih.gov/entrez/eutils"
	IDConvURL      = "https://pmc.ncbi.nlm.nih.gov/tools/idconv/api/v1/articles/"
	CrossrefURL    = "https://api.crossref.org"
	DataCiteURL    = "https://api.datacite.org"
	OpenAlexURL    = "https://api.openalex.org"
	OpenLibraryURL = "https://openlibrary.org"
)

// Errors callers can act on. Every other failure is an *Error naming the
// service and what it said.
var (
	// ErrNotFound: no such PMID, PMCID or DOI.
	ErrNotFound = errors.New("not found")
	// ErrNotOpen: the paper is in PMC but its publisher does not allow the
	// full text to be downloaded, or it is not in PMC at all.
	ErrNotOpen = errors.New("the full text is not open access")
	// ErrBusy: the service kept asking Hearth to slow down.
	ErrBusy = errors.New("the literature service is busy; try again in a minute")
	// ErrPersonalKey: NCBI refused the person's own API key (revoked or
	// mistyped); they replace or remove it.
	ErrPersonalKey = errors.New("NCBI refused your API key; replace or remove it in Settings, References")
	// ErrKeyRefused: CheckKey's answer for a key NCBI does not accept.
	ErrKeyRefused = errors.New("NCBI does not accept this API key")
	// ErrNoTitleLookups: OpenAlex has no key on this server
	// (OPENALEX_API_KEY_FILE), so papers are not looked up by title.
	ErrNoTitleLookups = errors.New("title lookups are not set up on this server")
)

// Error is a failure the service reported (or a malformed answer).
type Error struct {
	Service string // "PubMed", "PMC", "ID converter", "Crossref", "DataCite", "OpenAlex", "Open Library"
	Status  int    // HTTP status, 0 when the answer could not be read
	Message string
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s answered %d: %s", e.Service, e.Status, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Service, e.Message)
}

// Limiter paces requests to one service. Wait blocks until a request may
// be sent (or ctx ends).
type Limiter interface {
	Wait(ctx context.Context) error
}

// Cache keeps answers by key for a time. A miss is (nil, false). Errors
// are the cache's own problem: a failing cache is a miss, never a failed
// lookup.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration)
}

// Config is how the client is set up. Tool is required; the rest may be
// empty, each meaning exactly what its comment says.
type Config struct {
	// Tool names Hearth to NCBI (NCBI_TOOL, "hearth").
	Tool string
	// Email is the deployment's contact address for NCBI (NCBI_EMAIL), a
	// generic one, never a person's. Empty: not sent.
	Email string
	// APIKey raises NCBI's limit to 10 a second (NCBI_API_KEY_FILE).
	// Empty: 3 a second.
	APIKey string
	// CrossrefMailto puts DOI lookups in Crossref's polite pool
	// (CROSSREF_MAILTO). Empty: the public pool, which is slower.
	CrossrefMailto string
	// OpenAlexKey lets papers be looked up by title at OpenAlex
	// (OPENALEX_API_KEY_FILE). Empty: no title lookups
	// (ErrNoTitleLookups).
	OpenAlexKey string

	// The limiters pace requests to each service; nil: a limiter in this
	// process at the service's rate (fine for one instance; Hearth passes
	// Valkey-shared ones).
	NCBILimiter        Limiter
	CrossrefLimiter    Limiter
	DataCiteLimiter    Limiter
	OpenAlexLimiter    Limiter
	OpenLibraryLimiter Limiter
	// Cache keeps answers; nil: nothing is cached.
	Cache Cache
	// Keys finds a person's own NCBI key; nil: people have none.
	Keys KeyStore
	// PersonalLimiter paces one person's key (10 a second); nil: a
	// limiter in this process per key (Hearth passes Valkey-shared ones).
	PersonalLimiter func(key string) Limiter

	// The services' addresses; empty: the public ones above. Tests only.
	EutilsURL, IDConvURL, CrossrefURL, DataCiteURL, OpenAlexURL, OpenLibraryURL string
	// AllowPrivate lets tests reach a local server.
	AllowPrivate bool
	// HTTP replaces the client entirely (tests); nil: Hearth's own, with
	// netguard and time limits.
	HTTP *http.Client
}

// KeyStore finds the NCBI key a person set for themselves ("" when they
// set none).
type KeyStore interface {
	PersonalKey(ctx context.Context, personID int64) (string, error)
}

// KeyFunc is a KeyStore made of a function (Hearth's References service,
// made after this one, keeps the keys).
type KeyFunc func(ctx context.Context, personID int64) (string, error)

// PersonalKey calls f.
func (f KeyFunc) PersonalKey(ctx context.Context, personID int64) (string, error) {
	return f(ctx, personID)
}

// Service is the literature services as Hearth reaches them. Its lookups
// are made through For, for one person.
type Service struct {
	cfg     Config
	http    *http.Client
	deploy  Limiter // the deployment's key, or no key
	crLimit Limiter
	// dcLimit, oaLimit and olLimit pace DataCite, OpenAlex and Open
	// Library.
	dcLimit, oaLimit, olLimit Limiter
	cache                     Cache
	pages                     pubMedPages

	mu     sync.Mutex
	perKey map[string]Limiter // personal keys' limiters in this process
}

// Client is the services for one person: it carries the key chosen for
// them and that key's pace. It is safe for concurrent use.
type Client struct {
	*Service
	personID  int64
	key       string
	personal  bool
	ncbiLimit Limiter
}

// NCBIRate is NCBI's limit in requests a second for a client with or
// without a key.
func NCBIRate(withKey bool) int {
	if withKey {
		return 10
	}
	return 3
}

// The other services' limits, requests a second: Crossref's polite pool,
// DataCite's 3,000 in five minutes, OpenAlex's, and the one a second Open
// Library asks of a program.
const (
	CrossrefRate    = 10
	DataCiteRate    = 10
	OpenAlexRate    = 10
	OpenLibraryRate = 1
)

// New makes the Service.
func New(cfg Config) (*Service, error) {
	if cfg.Tool == "" {
		return nil, errors.New("ncbi: a tool name is required")
	}
	if cfg.EutilsURL == "" {
		cfg.EutilsURL = EutilsURL
	}
	if cfg.IDConvURL == "" {
		cfg.IDConvURL = IDConvURL
	}
	if cfg.CrossrefURL == "" {
		cfg.CrossrefURL = CrossrefURL
	}
	if cfg.DataCiteURL == "" {
		cfg.DataCiteURL = DataCiteURL
	}
	if cfg.OpenAlexURL == "" {
		cfg.OpenAlexURL = OpenAlexURL
	}
	if cfg.OpenLibraryURL == "" {
		cfg.OpenLibraryURL = OpenLibraryURL
	}
	s := &Service{cfg: cfg, http: cfg.HTTP, deploy: cfg.NCBILimiter, crLimit: cfg.CrossrefLimiter, cache: cfg.Cache, perKey: map[string]Limiter{},
		dcLimit: cfg.DataCiteLimiter, oaLimit: cfg.OpenAlexLimiter, olLimit: cfg.OpenLibraryLimiter}
	if s.http == nil {
		t := &http.Transport{
			DialContext:         netguard.InternetDialer(10*time.Second, cfg.AllowPrivate).DialContext,
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true,
		}
		s.http = &http.Client{Transport: t, Timeout: 60 * time.Second}
	}
	if s.deploy == nil {
		s.deploy = rate.NewLimiter(rate.Limit(NCBIRate(cfg.APIKey != "")), 1)
	}
	for _, l := range []struct {
		to   *Limiter
		rate int
	}{{&s.crLimit, CrossrefRate}, {&s.dcLimit, DataCiteRate}, {&s.oaLimit, OpenAlexRate}, {&s.olLimit, OpenLibraryRate}} {
		if *l.to == nil {
			*l.to = rate.NewLimiter(rate.Limit(l.rate), 1)
		}
	}
	return s, nil
}

// For is the services as one person uses them: with their own key when
// they set one, else the deployment's, else none (personID 0: nobody in
// particular, the deployment's key). Nothing else is ever tried.
func (s *Service) For(ctx context.Context, personID int64) (*Client, error) {
	if s.cfg.Keys != nil && personID > 0 {
		k, err := s.cfg.Keys.PersonalKey(ctx, personID)
		if err != nil {
			return nil, err
		}
		if k != "" {
			return &Client{Service: s, personID: personID, key: k, personal: true, ncbiLimit: s.limiterFor(k)}, nil
		}
	}
	return &Client{Service: s, personID: personID, key: s.cfg.APIKey, ncbiLimit: s.deploy}, nil
}

// limiterFor is one personal key's pace.
func (s *Service) limiterFor(key string) Limiter {
	if s.cfg.PersonalLimiter != nil {
		return s.cfg.PersonalLimiter(key)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.perKey[key]
	if !ok {
		l = rate.NewLimiter(rate.Limit(NCBIRate(true)), 1)
		s.perKey[key] = l
	}
	return l
}

// CheckKey asks NCBI once whether a key is good (a search for one word,
// no result read, nothing cached): ErrKeyRefused when NCBI refuses it.
// Used when a person saves their own key, so a wrong one is never stored.
func (s *Service) CheckKey(ctx context.Context, key string) error {
	c := &Client{Service: s, key: key, personal: true, ncbiLimit: s.limiterFor(key)}
	v := url.Values{"db": {"pubmed"}, "term": {"asthma"}, "retmax": {"0"}, "retmode": {"json"}}
	_, err := c.get(ctx, c.eutils("PubMed", "esearch", v, 0))
	if errors.Is(err, ErrPersonalKey) {
		return ErrKeyRefused
	}
	return err
}

// TitleLookups says whether papers can be looked up by title here
// (OpenAlex has a key).
func (s *Service) TitleLookups() bool { return s.cfg.OpenAlexKey != "" }

// HasKey says whether this person's requests carry a key (10 a second,
// not 3), and whether it is their own.
func (c *Client) HasKey() (key, own bool) { return c.key != "", c.personal }
