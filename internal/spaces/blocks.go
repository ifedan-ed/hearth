package spaces

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Blocks are what pages are built from (SharePoint's web parts). A page's
// content is a list of blocks; each has a kind, a width in thirds of the
// row on a wide screen (full width on a phone) and the settings its kind
// needs. The server checks every block when a page is saved, so a page
// never holds a block that points outside its space or at a host that may
// not be embedded.

// Block is one part of a page. Fields not used by its kind stay empty.
type Block struct {
	ID   string `json:"id" pattern:"^[A-Za-z0-9_-]{1,40}$"`
	Kind string `json:"kind" enum:"text,image,links,embed,library,list,news,people,events,divider,form"`
	// Span: thirds of the row (1 to 3).
	Span int `json:"span,omitempty" minimum:"0" maximum:"3"`
	// Title heads the block (all kinds but text and divider).
	Title string `json:"title,omitempty" maxLength:"200"`
	// text: Markdown.
	Text string `json:"text,omitempty" maxLength:"100000"`
	// image: a file of one of the space's libraries; library: the folder
	// shown.
	LibraryID int64  `json:"libraryId,omitempty"`
	Path      string `json:"path,omitempty" maxLength:"4096"`
	Alt       string `json:"alt,omitempty" maxLength:"300"`
	Caption   string `json:"caption,omitempty" maxLength:"500"`
	// links
	Links []Link `json:"links,omitempty" maxItems:"50"`
	// embed: an https page of an allowed host, and the frame's height.
	URL    string `json:"url,omitempty" maxLength:"2000"`
	Height int    `json:"height,omitempty" minimum:"0" maximum:"2000"`
	// list (and library): which view, how many rows.
	ListID int64 `json:"listId,omitempty"`
	ViewID int64 `json:"viewId,omitempty"`
	Limit  int   `json:"limit,omitempty" minimum:"0" maximum:"50"`
	// news: this space's, its hub's, or every space's one can read.
	Scope string `json:"scope,omitempty" enum:"space,hub,all,"`
	// people, with the names the editor picked them by (there is no
	// way for a reader to look a person up by id, so the names travel
	// with the block; one per id, in the same order).
	UserIDs []int64  `json:"userIds,omitempty" maxItems:"50"`
	Names   []string `json:"names,omitempty" maxItems:"50"`
	// events: a calendar (one the reader can see) and how many days ahead.
	CalendarID int64 `json:"calendarId,omitempty"`
	Days       int   `json:"days,omitempty" minimum:"0" maximum:"365"`
	// form: the form's address token (/p/f/<token>). The page shows the
	// form's own fill page in a frame, so the form's sharing decides who
	// may answer it there: a page reader the form is not for reads why.
	FormToken string `json:"formToken,omitempty" maxLength:"64"`
}

// Content is a page's body.
type Content struct {
	Blocks []Block `json:"blocks,omitempty" maxItems:"100"`
}

var blockID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// formToken is a form's address token (forms.token).
var formToken = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)

// checkContent refuses a block that is malformed or reaches outside the
// space, and fills in defaults (a full width, a few rows).
func (s *Service) checkContent(ctx context.Context, q *store.Queries, spaceID int64, c *Content) error {
	if c.Blocks == nil {
		c.Blocks = []Block{}
	}
	if len(c.Blocks) > 100 {
		return fault.Invalid("blocks", "At most 100 blocks")
	}
	seen := map[string]bool{}
	bad := func(msg string) error { return fault.Invalid("block", msg) }
	for i := range c.Blocks {
		b := &c.Blocks[i]
		if !blockID.MatchString(b.ID) || seen[b.ID] {
			return bad("Each block needs its own id")
		}
		seen[b.ID] = true
		if b.Span < 1 || b.Span > 3 {
			b.Span = 3
		}
		if b.Limit <= 0 {
			b.Limit = 5
		}
		switch b.Kind {
		case "text", "divider":
		case "image":
			if err := s.ownLibrary(ctx, q, spaceID, b.LibraryID); err != nil || strings.TrimSpace(b.Path) == "" {
				return bad("Pick a picture from one of this space's libraries")
			}
		case "library":
			if err := s.ownLibrary(ctx, q, spaceID, b.LibraryID); err != nil {
				return bad("Pick one of this space's libraries")
			}
		case "links":
			links, err := cleanLinks(b.Links)
			if err != nil {
				return err
			}
			b.Links = links
		case "embed":
			if !s.embeddable(b.URL) {
				return bad("Only pages from sites your administrator allows can be shown here")
			}
			if b.Height < 100 {
				b.Height = 400
			}
		case "list":
			if _, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: b.ListID, SpaceID: &spaceID}); err != nil {
				return bad("Pick one of this space's lists")
			}
		case "news":
			if b.Scope == "" {
				b.Scope = "space"
			}
		case "people":
			if len(b.UserIDs) == 0 {
				return bad("Pick at least one person")
			}
			if len(b.Names) != len(b.UserIDs) {
				return bad("Each person needs a name")
			}
			for _, n := range b.Names {
				if len([]rune(n)) > 100 {
					return bad("A name is too long")
				}
			}
		case "form":
			if !formToken.MatchString(b.FormToken) {
				return bad("Pick a form")
			}
			if _, err := q.FormByToken(ctx, b.FormToken); err != nil {
				return bad("Pick a form")
			}
		case "events":
			if b.CalendarID == 0 {
				return bad("Pick a calendar")
			}
			if b.Days <= 0 {
				b.Days = 30
			}
		default:
			return bad("Unknown block")
		}
	}
	return nil
}

func (s *Service) ownLibrary(ctx context.Context, q *store.Queries, spaceID, id int64) error {
	_, err := q.GetLibrary(ctx, store.GetLibraryParams{ID: id, SpaceID: spaceID})
	return err
}

// embeddable: an https address whose host is one of SPACES_EMBED_HOSTS
// (or below one: "youtube.com" allows "www.youtube.com").
func (s *Service) embeddable(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range s.opt.EmbedHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// EmbedHosts are the hosts embeds may come from (the CSP's frame-src).
func (s *Service) EmbedHosts() []string { return s.opt.EmbedHosts }

// plainText is a page's words, for search, teasers and wiki links: the
// text blocks' Markdown as written, captions and titles.
func plainText(c Content) string {
	var b strings.Builder
	for _, bl := range c.Blocks {
		for _, t := range []string{bl.Title, bl.Text, bl.Caption, bl.Alt} {
			if t != "" {
				b.WriteString(t)
				b.WriteByte('\n')
			}
		}
		for _, l := range bl.Links {
			b.WriteString(l.Title)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

var mdMarks = regexp.MustCompile("(?m)^\\s{0,3}(#{1,6}|>|[-*+]|\\d+\\.)\\s+|[*_`~]|!?\\[([^\\]]*)\\]\\([^)]*\\)|\\[\\[|\\]\\]")

// blockMark is a Markdown line's block mark (a heading, quote, list item).
var blockMark = regexp.MustCompile(`^\s{0,3}(#{1,6}|>|[-*+]|\d+\.)\s+`)

// teaser is the start of a page's text without Markdown's marks, for news
// cards and search results. Blocks (headings, list items, paragraphs) are
// joined with " · " where the one before ends without a stop, so a list
// reads "Plant sale: Chi · Tours: Ben", not "Plant sale: Chi Tours: Ben";
// lines wrapped inside a paragraph are joined with a space.
func teaser(md string, n int) string {
	var b strings.Builder
	block, prevBlock := false, false // this line, and the one before, stand alone
	for _, line := range strings.Split(md, "\n") {
		if strings.TrimSpace(line) == "" {
			block = true
			continue
		}
		marked := blockMark.MatchString(line)
		t := mdMarks.ReplaceAllStringFunc(line, func(m string) string {
			if i := strings.Index(m, "]("); i > 0 {
				return strings.TrimPrefix(strings.TrimPrefix(m[:i], "!"), "[")
			}
			return ""
		})
		t = strings.Join(strings.Fields(t), " ")
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			prev := b.String()
			if (block || marked || prevBlock) && !strings.ContainsAny(prev[len(prev)-1:], ".!?:;,") {
				b.WriteString(" · ")
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(t)
		block, prevBlock = false, marked
	}
	t := b.String()
	if r := []rune(t); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return t
}
