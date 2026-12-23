package savedpages

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// openLimit is how long opening a page may take before it is said that
	// the archive does not answer.
	openLimit = 10 * time.Second
	// textLimit is how long its text may.
	textLimit = 20 * time.Second

	// maxHTML and maxText bound a text read whole. Beyond maxHTML the plain
	// text is shown instead; beyond maxText it is cut, and says so.
	maxHTML = 4 << 20
	maxText = 2 << 20
	// maxPage is the largest saved page shown: a phone cannot draw more.
	// A larger one is shown as its picture or PDF.
	maxPage = 25 << 20
	// thinText: a clean text this short usually missed the page.
	thinText = 500
)

// SavedPageOpen is an opened page: what the list knows of it and the ways
// it can be seen.
type SavedPageOpen struct {
	SavedPage
	// Text is the text to show first: "clean" (menus and the rest left
	// out), "all" (every word), or "" when the archive has none.
	Text string `json:"text" enum:"clean,all,"`
	// Short: every word is shown first because the clean text left most of
	// the page out (a forum thread's answers, usually).
	Short bool `json:"short,omitempty"`
	// Clean and All: each of the two is there.
	Clean bool `json:"clean"`
	All   bool `json:"all"`
	// Saved are the ways it can be seen as it was, the best first.
	Saved []string `json:"saved" enum:"page,picture,pdf"`
	// Media are its videos and sounds, by place.
	Media []SavedPageMedia `json:"media"`
	// Archive opens the page in the archive itself.
	Archive string `json:"archive"`
}

// SavedPageMedia is a video or a sound kept with a page.
type SavedPageMedia struct {
	Name string `json:"name"`
	Kind string `json:"kind" enum:"video,audio"`
	Size int64  `json:"size"`
}

// page reads a page and what the archive holds of it, or gives what it said
// a moment ago.
func (s *Service) page(ctx context.Context, user int64, id uuid.UUID) (*conn, Page, Copies, error) {
	c, err := s.of(ctx, user)
	if err != nil {
		return nil, Page{}, Copies{}, err
	}
	c.mu.Lock()
	k, ok := c.pages[id]
	c.mu.Unlock()
	if ok && time.Since(k.at) < pageFor {
		return c, k.p, k.c, nil
	}
	if err := s.ask(ctx, user, openLimit, func(ctx context.Context, c *conn) (err error) {
		k.p, k.c, err = c.Page(ctx, id)
		return err
	}); err != nil {
		return c, Page{}, Copies{}, err
	}
	// One still being saved is another in a moment.
	if !k.p.Pending {
		k.at = time.Now()
		c.mu.Lock()
		if len(c.pages) >= maxPages {
			clear(c.pages)
		}
		c.pages[id] = k
		c.mu.Unlock()
	}
	return c, k.p, k.c, nil
}

// Open is a page with the ways it can be seen.
func (s *Service) Open(ctx context.Context, user int64, id uuid.UUID) (SavedPageOpen, error) {
	out := SavedPageOpen{Saved: []string{}, Media: []SavedPageMedia{}}
	at, p, c, err := s.page(ctx, user, id)
	if err != nil {
		return out, err
	}
	out.SavedPage = show(p)
	out.Archive = at.url + "/snapshot/" + id.String()
	out.Clean, out.All = len(c.Texts) > 0, c.All != nil
	out.Short = out.Clean && out.All && missed(c)
	switch {
	case out.Clean && !out.Short:
		out.Text = "clean"
	case out.All:
		out.Text = "all"
	}
	if c.Page != nil && c.Page.Size <= maxPage {
		out.Saved = append(out.Saved, "page")
	}
	if c.Picture != nil {
		out.Saved = append(out.Saved, "picture")
	}
	if c.PDF != nil {
		out.Saved = append(out.Saved, "pdf")
	}
	for _, m := range c.Media {
		kind, _, _ := strings.Cut(m.Mime, "/")
		out.Media = append(out.Media, SavedPageMedia{Name: m.Path[strings.LastIndexByte(m.Path, '/')+1:], Kind: kind, Size: m.Size})
	}
	return out, nil
}

// missed says whether the clean text has less than a third of the page's
// words, on a page with words enough for that to mean something. Over an
// archive of 10,000 pages a third is what tells the two apart: 92 percent of
// its forum threads fall under it, and 4 percent of everything else
// (decisions.md, "Saved pages").
func missed(c Copies) bool { return c.All.Size > 2*thinText && 3*wordy(c) < c.All.Size }

// wordy is the length of the longest clean text.
func wordy(c Copies) int64 {
	var n int64
	for _, t := range c.Texts {
		n = max(n, t.length())
	}
	return n
}

// length is how long the text is, as far as the archive's list of files
// says: its plain text's size, else its HTML's.
func (t Text) length() int64 {
	if t.Plain != nil {
		return t.Plain.Size
	}
	if t.HTML != nil {
		return t.HTML.Size
	}
	return 0
}

// SavedPageText is a page's text: cleaned HTML (clean.go), or plain text
// when the archive has only that.
type SavedPageText struct {
	HTML string `json:"html,omitempty"`
	Text string `json:"text,omitempty"`
	// Cut: longer than is shown.
	Cut bool `json:"cut,omitempty"`
}

// ReadText is a page's clean text, or every word of it.
func (s *Service) ReadText(ctx context.Context, user int64, id uuid.UUID, all bool) (SavedPageText, error) {
	var out SavedPageText
	_, p, c, err := s.page(ctx, user, id)
	if err != nil {
		return out, err
	}
	if all {
		if c.All == nil {
			return out, ErrGone
		}
		out.Text, out.Cut, err = s.whole(ctx, user, id, *c.All, maxText)
		out.Text = strings.TrimSpace(out.Text)
		return out, err
	}
	// The archive's best text that found the page; else its longest.
	texts := slices.Clone(c.Texts)
	slices.SortStableFunc(texts, func(a, b Text) int {
		la, lb := a.length(), b.length()
		switch {
		case la >= thinText && lb >= thinText:
			return 0
		case la >= thinText, lb >= thinText:
			if la >= thinText {
				return -1
			}
			return 1
		}
		return int(lb - la)
	})
	for _, t := range texts {
		if t.HTML != nil && t.HTML.Size <= maxHTML {
			raw, cut, err := s.whole(ctx, user, id, *t.HTML, maxHTML)
			if err != nil {
				return out, err
			}
			if html := clean(raw, p.URL); html != "" && !cut {
				out.HTML = html
				return out, nil
			}
		}
		if t.Plain != nil {
			if out.Text, out.Cut, err = s.whole(ctx, user, id, *t.Plain, maxText); err != nil {
				return out, err
			}
			if out.Text = strings.TrimSpace(out.Text); out.Text != "" {
				return out, nil
			}
		}
	}
	return out, ErrGone
}

// whole reads a file of text up to limit; cut says it goes on.
func (s *Service) whole(ctx context.Context, user int64, id uuid.UUID, f File, limit int64) (text string, cut bool, err error) {
	err = s.ask(ctx, user, textLimit, func(ctx context.Context, c *conn) error {
		st, err := c.Open(ctx, id, f.Path, "")
		if err != nil {
			return err
		}
		defer st.Body.Close()
		b, err := io.ReadAll(io.LimitReader(st.Body, limit+1))
		if err != nil {
			return err
		}
		cut = int64(len(b)) > limit
		text = clip(string(b), int(limit))
		return nil
	})
	return text, cut, err
}

// OpenFile is an open file of a page, to be sent on as it arrives.
type OpenFile struct {
	*Stream
	Mime string
	Name string
}

// ReadSaved opens a page as it was saved: "page", "picture" or "pdf".
func (s *Service) ReadSaved(ctx context.Context, user int64, id uuid.UUID, as, byteRange string) (OpenFile, error) {
	at, _, c, err := s.page(ctx, user, id)
	if err != nil {
		return OpenFile{}, err
	}
	var f *File
	switch as {
	case "page":
		if f = c.Page; f != nil && f.Size > maxPage {
			f = nil
		}
	case "picture":
		f = c.Picture
	case "pdf":
		f = c.PDF
	}
	if f == nil {
		return OpenFile{}, ErrGone
	}
	return s.stream(ctx, at, id, *f, byteRange)
}

// ReadMedia opens a page's n-th video or sound.
func (s *Service) ReadMedia(ctx context.Context, user int64, id uuid.UUID, n int, byteRange string) (OpenFile, error) {
	at, _, c, err := s.page(ctx, user, id)
	if err != nil {
		return OpenFile{}, err
	}
	if n < 0 || n >= len(c.Media) {
		return OpenFile{}, ErrGone
	}
	return s.stream(ctx, at, id, c.Media[n], byteRange)
}

// stream opens a file with no limit on how long it takes to read: a video
// is as long as it is watched. The source itself bounds the wait for its
// first byte.
func (s *Service) stream(ctx context.Context, c *conn, id uuid.UUID, f File, byteRange string) (OpenFile, error) {
	st, err := c.Open(ctx, id, f.Path, byteRange)
	if err != nil {
		return OpenFile{}, s.heard(ctx, c, err)
	}
	return OpenFile{Stream: st, Mime: f.Mime, Name: f.Path[strings.LastIndexByte(f.Path, '/')+1:]}, nil
}
