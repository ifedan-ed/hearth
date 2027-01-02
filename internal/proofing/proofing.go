// Package proofing is spelling and grammar checking for the Office
// editor (the hearth-proofing add-in of Hearth Office), by Hearth's own
// LanguageTool server: the open-source LanguageTool HTTP server in its own
// container on Hearth's private network (deploy/languagetool), set with
// LANGUAGETOOL_URL. The editor never reaches it: the add-in asks Hearth's
// page, which asks Hearth's API as the person, which asks LanguageTool.
// No text leaves the server and none is kept: each check lives in one
// request's memory.
//
// Only what the add-in needs is passed on: each finding's place, its
// message, a few replacements and its kind. LanguageTool's own answer
// carries much more (rule descriptions, URLs, sentence copies) that would
// only weigh down the page.
package proofing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"hearth/internal/fault"
	"hearth/internal/telemetry"
)

// MaxText is the most text one check takes, in characters. The add-in
// checks a document paragraph group by group, each well under it.
const MaxText = 20_000

// maxReplacements is how many suggestions a finding keeps.
const maxReplacements = 5

// languagesFor is how long the server's language list is kept.
const languagesFor = time.Hour

// failedFor is how long a server that did not give its list is not asked
// again.
const failedFor = 10 * time.Second

var (
	// ErrOff: no LanguageTool server is set up.
	ErrOff = fault.New(503, "proofing_off", "Spelling and grammar checking is not set up on this server")
	// ErrUnavailable: it is set up and does not answer.
	ErrUnavailable = fault.New(502, "proofing_unavailable", "The spelling and grammar checker cannot be reached")
	errTooLong     = fault.Invalid("too_long", fmt.Sprintf("At most %d characters are checked at once", MaxText))
	errLanguage    = fault.Invalid("bad_language", "That language is not checked on this server")
)

// Client asks one LanguageTool server. A nil *Client is "not set up".
type Client struct {
	base string
	http *http.Client

	// asking is the one request for the language list; it is never made
	// with mu held.
	asking  singleflight.Group
	mu      sync.Mutex
	langs   []ProofingLanguage
	fetched time.Time
	// failed is why the list could not be had, and failedAt when.
	failed   error
	failedAt time.Time
}

// New is a client for the server at base (http://hearth-languagetool:8010);
// an empty base gives nil.
func New(base string) *Client {
	if base == "" {
		return nil
	}
	// A check of a long paragraph group takes LanguageTool well under a
	// second; 30 s covers its first check after a start, when it loads a
	// language's rules.
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 30 * time.Second, Transport: telemetry.Transport("languagetool", nil)}}
}

// ProofingLanguage is one language the server checks.
type ProofingLanguage struct {
	Name string `json:"name"`
	// Code is the long code, a variant where there is one (en-US).
	Code string `json:"code"`
}

// ProofingFinding is one thing LanguageTool flags. Offset and Length count
// UTF-16 code units, as the editor's text does (LanguageTool counts
// them so too: it is Java).
type ProofingFinding struct {
	Offset       int      `json:"offset"`
	Length       int      `json:"length"`
	Message      string   `json:"message"`
	Short        string   `json:"short,omitempty"`
	Replacements []string `json:"replacements"`
	// Kind is LanguageTool's issue type: misspelling, grammar, style,
	// typographical, and the rest.
	Kind string `json:"kind"`
	Rule string `json:"rule"`
}

// ProofingResult is a check's answer.
type ProofingResult struct {
	// ProofingLanguage is what the text was checked as (the one asked for, or
	// what LanguageTool found for "auto").
	ProofingLanguage ProofingLanguage  `json:"language"`
	Findings         []ProofingFinding `json:"findings"`
}

// Check checks text in a language: a code from Languages, or "auto".
func (c *Client) Check(ctx context.Context, text, language string) (ProofingResult, error) {
	if c == nil {
		return ProofingResult{}, ErrOff
	}
	if utf8.RuneCountInString(text) > MaxText {
		return ProofingResult{}, errTooLong
	}
	if language == "" {
		language = "auto"
	}
	if language != "auto" {
		langs, err := c.Languages(ctx)
		if err != nil {
			return ProofingResult{}, err
		}
		if !slices.ContainsFunc(langs, func(l ProofingLanguage) bool { return l.Code == language }) {
			return ProofingResult{}, errLanguage
		}
	}
	if strings.TrimSpace(text) == "" {
		return ProofingResult{ProofingLanguage: ProofingLanguage{Code: language}, Findings: []ProofingFinding{}}, nil
	}
	form := url.Values{"text": {text}, "language": {language}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v2/check", strings.NewReader(form.Encode()))
	if err != nil {
		return ProofingResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var raw struct {
		ProofingLanguage struct {
			Name             string `json:"name"`
			Code             string `json:"code"`
			DetectedLanguage struct {
				Name string `json:"name"`
				Code string `json:"code"`
			} `json:"detectedLanguage"`
		} `json:"language"`
		Matches []struct {
			Offset       int    `json:"offset"`
			Length       int    `json:"length"`
			Message      string `json:"message"`
			ShortMessage string `json:"shortMessage"`
			Replacements []struct {
				Value string `json:"value"`
			} `json:"replacements"`
			Rule struct {
				ID        string `json:"id"`
				IssueType string `json:"issueType"`
			} `json:"rule"`
		} `json:"matches"`
	}
	if err := c.do(req, &raw); err != nil {
		return ProofingResult{}, err
	}
	out := ProofingResult{ProofingLanguage: ProofingLanguage{Name: raw.ProofingLanguage.Name, Code: raw.ProofingLanguage.Code}, Findings: make([]ProofingFinding, 0, len(raw.Matches))}
	if language == "auto" && raw.ProofingLanguage.DetectedLanguage.Code != "" {
		out.ProofingLanguage = ProofingLanguage{Name: raw.ProofingLanguage.DetectedLanguage.Name, Code: raw.ProofingLanguage.DetectedLanguage.Code}
	}
	for _, m := range raw.Matches {
		f := ProofingFinding{Offset: m.Offset, Length: m.Length, Message: m.Message, Short: m.ShortMessage, Kind: m.Rule.IssueType, Rule: m.Rule.ID,
			Replacements: []string{}}
		for _, r := range m.Replacements {
			if len(f.Replacements) == maxReplacements {
				break
			}
			f.Replacements = append(f.Replacements, r.Value)
		}
		out.Findings = append(out.Findings, f)
	}
	return out, nil
}

// Languages lists the languages the server checks, by name, kept for an
// hour (the server's list changes only with a new image).
func (c *Client) Languages(ctx context.Context) ([]ProofingLanguage, error) {
	if c == nil {
		return nil, ErrOff
	}
	c.mu.Lock()
	langs, failed := c.langs, c.failed
	fresh, waits := time.Since(c.fetched) < languagesFor, time.Since(c.failedAt) < failedFor
	c.mu.Unlock()
	if langs != nil && fresh {
		return langs, nil
	}
	if failed != nil && waits {
		return nil, failed
	}
	asked := c.asking.DoChan("", func() (any, error) {
		langs, err := c.languages(context.WithoutCancel(ctx))
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.failed, c.failedAt = err, time.Now(); err == nil {
			c.langs, c.fetched = langs, time.Now()
		}
		return langs, err
	})
	select {
	case r := <-asked:
		langs, _ := r.Val.([]ProofingLanguage)
		return langs, r.Err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, ctx.Err())
	}
}

// languages asks the server for its list.
func (c *Client) languages(ctx context.Context) ([]ProofingLanguage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v2/languages", nil)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name     string `json:"name"`
		LongCode string `json:"longCode"`
	}
	if err := c.do(req, &raw); err != nil {
		return nil, err
	}
	langs := make([]ProofingLanguage, 0, len(raw))
	for _, l := range raw {
		langs = append(langs, ProofingLanguage{Name: l.Name, Code: l.LongCode})
	}
	slices.SortFunc(langs, func(a, b ProofingLanguage) int { return strings.Compare(a.Name, b.Name) })
	return langs, nil
}

// Ready says whether the server answers (the health checks).
func (c *Client) Ready(ctx context.Context) error {
	_, err := c.Languages(ctx)
	return err
}

// do sends a request and reads its JSON answer; any failure of the server
// is ErrUnavailable (its own text is logged by the caller's error path,
// never shown).
func (c *Client) do(req *http.Request, into any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(req.Context().Err(), context.Canceled) {
			return req.Context().Err()
		}
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return fmt.Errorf("%w: LanguageTool answered HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(into); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}
