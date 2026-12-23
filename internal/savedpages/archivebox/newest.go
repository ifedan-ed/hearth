package archivebox

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"hearth/internal/fault"
	"hearth/internal/savedpages"
)

// The pages newest first. ArchiveBox's list promises no order (it gives
// them as they were put in), and its one list that has an order, the feed
// (snapshots.rss: by the day saved, the newest first), goes on only from a
// time, to the second. Pages brought in together all have the same time,
// thousands of them, more than one answer of the feed holds. So the feed
// says what comes next, and a second that would be cut in two is read from
// the list instead, which can be asked for that one second and does go on
// from a place.

// spot is where the next part starts: the pages saved up to and in the
// second At, and in that second those from Skip on.
type spot struct {
	At   int64
	Skip int
}

func (p spot) String() string {
	return strconv.FormatInt(p.At, 10) + "." + strconv.Itoa(p.Skip)
}

func parsePlace(cursor string) (spot, error) {
	if cursor == "" {
		// A day on: the archive's clock may be ahead of this one.
		return spot{At: time.Now().Add(24 * time.Hour).Unix()}, nil
	}
	at, skip, ok := strings.Cut(cursor, ".")
	var p spot
	var err, err2 error
	p.At, err = strconv.ParseInt(at, 10, 64)
	p.Skip, err2 = strconv.Atoi(skip)
	if !ok || err != nil || err2 != nil || p.Skip < 0 || p.At < 0 || p.At > 1<<35 {
		return p, fault.Invalid("bad_cursor", "Start the list again")
	}
	return p, nil
}

// enough is how many pages a part has at least, unless the list ends.
const enough = 20

// Newest is the part of the list that starts at a cursor.
func (c *Client) Newest(ctx context.Context, cursor string) (savedpages.Batch, error) {
	at, err := parsePlace(cursor)
	if err != nil {
		return savedpages.Batch{}, err
	}
	var out savedpages.Batch
	// Three questions are the most a second cut in two takes; more would be
	// an archive that answers strangely.
	for range 4 {
		var got []savedpages.Page
		var more bool
		if at.Skip > 0 {
			got, more, err = c.second(ctx, &at)
		} else {
			got, more, err = c.feed(ctx, &at)
		}
		if err != nil {
			return savedpages.Batch{}, err
		}
		out.Pages = append(out.Pages, got...)
		if !more {
			return out, nil
		}
		if len(out.Pages) >= enough {
			break
		}
	}
	out.Next = at.String()
	return out, nil
}

// second reads on in one second's pages, and moves at on.
func (c *Client) second(ctx context.Context, at *spot) ([]savedpages.Page, bool, error) {
	from := time.Unix(at.At, 0).UTC()
	l, err := c.list(ctx, url.Values{"limit": {strconv.Itoa(perPart)}, "offset": {strconv.Itoa(at.Skip)},
		"bookmarked_at__gte": {from.Format(time.RFC3339)}, "bookmarked_at__lt": {from.Add(time.Second).Format(time.RFC3339)}})
	if err != nil {
		return nil, false, err
	}
	at.Skip += len(l.Items)
	if len(l.Items) == 0 || at.Skip >= *l.Total {
		*at = spot{At: at.At - 1}
	}
	return l.pages(), true, nil
}

// feed reads the next pages by time, and moves at on. The last second it
// met may go on past its answer, so that one is left for the next time,
// unless it is all there is: then its pages are read from the list.
func (c *Client) feed(ctx context.Context, at *spot) ([]savedpages.Page, bool, error) {
	pages, err := c.rss(ctx, time.Unix(at.At, 999_999_000).UTC(), perPart)
	if err != nil {
		return nil, false, err
	}
	if len(pages) < perPart {
		return pages, false, nil
	}
	last := pages[len(pages)-1].SavedAt.Unix()
	n := len(pages)
	for n > 0 && pages[n-1].SavedAt.Unix() == last {
		n--
	}
	*at = spot{At: last}
	if n > 0 {
		return pages[:n], true, nil
	}
	return c.second(ctx, at)
}

// rss is the feed of the pages saved up to a time.
func (c *Client) rss(ctx context.Context, before time.Time, limit int) ([]savedpages.Page, error) {
	raw, err := c.read(ctx, http.MethodGet, "/api/v1/core/snapshots.rss",
		url.Values{"limit": {strconv.Itoa(limit)}, "before": {before.Format("2006-01-02T15:04:05.000000Z07:00")}}, nil)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Items []struct {
			ID    string   `xml:"guid"`
			Title string   `xml:"title"`
			About string   `xml:"description"`
			Date  string   `xml:"pubDate"`
			Tags  []string `xml:"category"`
		} `xml:"channel>item"`
	}
	if xml.Unmarshal(raw, &doc) != nil {
		return nil, savedpages.ErrUnread
	}
	out := make([]savedpages.Page, 0, len(doc.Items))
	for _, it := range doc.Items {
		id, err := uuid.Parse(strings.TrimSpace(it.ID))
		at, err2 := time.Parse(time.RFC1123Z, strings.TrimSpace(it.Date))
		first, _, _ := strings.Cut(it.About, "\n")
		address, ok := strings.CutPrefix(first, "Original URL: ")
		if err != nil || err2 != nil || !ok {
			return nil, savedpages.ErrUnread
		}
		out = append(out, savedpages.Page{ID: id, URL: address, Title: it.Title, Tags: it.Tags, SavedAt: at.UTC()})
	}
	return out, nil
}
