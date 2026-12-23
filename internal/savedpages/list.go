package savedpages

import (
	"context"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"hearth/internal/fault"
	"hearth/internal/netguard"
)

const (
	// listLimit is how long a list or a search of titles may take.
	listLimit = 10 * time.Second
	// insideLimit is how long a search of the pages' text may take.
	insideLimit = 20 * time.Second
)

// SavedPage is a page as the lists show it.
type SavedPage struct {
	ID    string   `json:"id"`
	URL   string   `json:"url"`
	Title string   `json:"title"`
	Host  string   `json:"host"`
	Tags  []string `json:"tags"`
	// Pending: the archive is still saving it.
	Pending bool      `json:"pending,omitempty"`
	SavedAt time.Time `json:"savedAt"`
}

// SavedPageList is one part of a list.
type SavedPageList struct {
	Items []SavedPage `json:"items"`
	Next  string      `json:"next,omitempty"`
	// Total is how many pages were found, for a search or a tag.
	Total int `json:"total,omitempty"`
}

// SavedPageTag is a tag and how many pages have it.
type SavedPageTag struct {
	Name  string `json:"name"`
	Pages int64  `json:"pages"`
}

func show(p Page) SavedPage {
	out := SavedPage{ID: p.ID.String(), URL: clip(p.URL, 8000), Title: clip(strings.Join(strings.Fields(p.Title), " "), 1000), Host: hostOf(p.URL),
		Tags: append([]string{}, p.Tags...), Pending: p.Pending, SavedAt: p.SavedAt}
	if out.Title == "" {
		out.Title = out.URL
	}
	return out
}

func shown(b Batch) SavedPageList {
	out := SavedPageList{Items: make([]SavedPage, 0, len(b.Pages)), Next: b.Next, Total: b.Total}
	for _, p := range b.Pages {
		out.Items = append(out.Items, show(p))
	}
	return out
}

// List is the pages newest first; with words, a tag or both, the pages
// found.
func (s *Service) List(ctx context.Context, user int64, words, tag, cursor string) (SavedPageList, error) {
	words = typed(words)
	var b Batch
	err := s.ask(ctx, user, listLimit, func(ctx context.Context, c *conn) (err error) {
		if words == "" && tag == "" {
			b, err = c.Newest(ctx, cursor)
			return err
		}
		at := 0
		if cursor != "" {
			if at, err = strconv.Atoi(cursor); err != nil || at < 0 {
				return fault.Invalid("bad_cursor", "Start the search again")
			}
		}
		if b, err = c.Find(ctx, words, tag, at); err == nil && b.Offset > 0 {
			b.Next = strconv.Itoa(b.Offset)
		}
		return err
	})
	return shown(b), err
}

// Inside searches the pages' own text, by the archive's full-text search:
// slower, so only when asked for. It ends when the person cancels.
func (s *Service) Inside(ctx context.Context, user int64, words string) (SavedPageList, error) {
	words = typed(words)
	var b Batch
	if words == "" {
		return shown(b), nil
	}
	err := s.ask(ctx, user, insideLimit, func(ctx context.Context, c *conn) (err error) {
		b, err = c.Inside(ctx, words)
		return err
	})
	return shown(b), err
}

// Tags are the archive's tags in use, by name.
func (s *Service) Tags(ctx context.Context, user int64) ([]SavedPageTag, error) {
	out := []SavedPageTag{}
	err := s.ask(ctx, user, listLimit, func(ctx context.Context, c *conn) error {
		tags, err := c.Tags(ctx)
		for _, t := range tags {
			if t.Pages > 0 {
				out = append(out, SavedPageTag{Name: t.Name, Pages: t.Pages})
			}
		}
		return err
	})
	return out, err
}

// SavedPageAdded is an address sent to the archive.
type SavedPageAdded struct {
	// ID is the page when the archive had this address already.
	ID string `json:"id,omitempty"`
}

// Add asks the archive to save an address. One it has already is not
// saved twice: the page is the answer.
func (s *Service) Add(ctx context.Context, user int64, raw string) (SavedPageAdded, error) {
	var out SavedPageAdded
	u, err := webAddress(raw)
	if err != nil {
		return out, err
	}
	return out, s.ask(ctx, user, 15*time.Second, func(ctx context.Context, c *conn) error {
		p, ok, err := c.ByAddress(ctx, u)
		if err != nil {
			return err
		}
		if ok {
			out.ID = p.ID.String()
			return nil
		}
		return c.Add(ctx, u)
	})
}

// webAddress is an address of the open web as typed. The archive fetches
// it from its own network, so one that plainly names a machine there is
// refused here (netguard's rule for what is an open address).
func webAddress(raw string) (string, error) {
	bad := fault.Invalid("saved_pages_address", "Give a web page's address, as https://example.org/page")
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || len(raw) > 2000 || strings.ContainsAny(raw, " \r\n\t") {
		return "", bad
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		if !netguard.Internet(ip) {
			return "", bad
		}
		return u.String(), nil
	}
	name := strings.Split(host, ".")
	last := name[len(name)-1]
	// The last part of a name on the web has a letter in it: "127.1" and
	// "0x7f.1" are addresses in disguise.
	if len(name) < 2 || last == "" || last == "local" || last == "internal" || last == "localhost" || last == "lan" || strings.HasPrefix(last, "0x") ||
		!strings.ContainsFunc(last, unicode.IsLetter) {
		return "", bad
	}
	return u.String(), nil
}

// typed is a search as typed, its spaces single.
func typed(words string) string { return clip(strings.Join(strings.Fields(words), " "), 300) }

// hostOf is an address's site, without its www.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return clip(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."), 300)
}

// clip is at most n bytes of s as plain valid text, never half a
// character.
func clip(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
