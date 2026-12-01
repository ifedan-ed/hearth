package talk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// xkcd in Talk (decisions.md, "Talk: GIFs, stickers and xkcd"): a small
// index of xkcd's comics (title, alt text, transcript) kept from
// xkcd.com's own JSON (info.0.json and /<n>/info.0.json), refreshed by
// the daily job "talk.xkcd"; /xkcd in the composer finds a comic by number
// or words, and the server fetches its picture from imgs.xkcd.com so the
// member's device can seal it into the chat like any picture. xkcd is by
// Randall Munroe under CC BY-NC 2.5: the card always names xkcd, the
// comic's number and title and links to it.

// XkcdSpace is where the comics' JSON and pictures come from (a field so
// tests can point it at a stand-in; live it is always xkcd.com).
type XkcdSpace struct {
	// Base: https://xkcd.com; Images: the pictures' host, imgs.xkcd.com.
	Base   string
	Images string
}

// Xkcd is xkcd.com itself.
var Xkcd = XkcdSpace{Base: "https://xkcd.com", Images: "imgs.xkcd.com"}

// Comic is one comic as the picker shows it.
type Comic struct {
	Num       int32  `json:"num"`
	Title     string `json:"title"`
	Alt       string `json:"alt"`
	Published string `json:"published,omitempty"`
}

var (
	ErrNoComic   = fault.New(404, "talk_no_comic", "No such xkcd")
	errXkcdShape = fault.New(502, "xkcd_unreadable", "xkcd.com's answer was not understood")
)

// xkcdClient fetches from xkcd: a fixed space, short timeouts.
var xkcdClient = &http.Client{Timeout: 20 * time.Second}

// XkcdSearch finds comics: a number is that comic, words are searched in
// titles, alt texts and transcripts (titles first). One statement.
func (s *Service) XkcdSearch(ctx context.Context, q string) ([]Comic, error) {
	q = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(q), "#"))
	out := []Comic{}
	if q == "" {
		return out, nil
	}
	st := store.New(s.d.Pool)
	if n, err := strconv.Atoi(q); err == nil {
		r, err := st.XkcdByNum(ctx, int32(n))
		if db.NotFound(err) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		return append(out, comic(r.Num, r.Title, r.Alt, r.Published)), nil
	}
	rows, err := st.XkcdSearch(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, comic(r.Num, r.Title, r.Alt, r.Published))
	}
	return out, nil
}

func comic(num int32, title, alt string, pub pgtype.Date) Comic {
	c := Comic{Num: num, Title: title, Alt: alt}
	if pub.Valid {
		c.Published = pub.Time.Format("2006-01-02")
	}
	return c
}

// XkcdPicture fetches a comic's picture from xkcd's picture host, for the
// member's device to seal. Its address comes from the index (xkcd's own
// JSON), and only that host is ever fetched.
func (s *Service) XkcdPicture(ctx context.Context, num int32) (string, []byte, error) {
	r, err := store.New(s.d.Pool).XkcdByNum(ctx, num)
	if db.NotFound(err) {
		return "", nil, ErrNoComic
	}
	if err != nil {
		return "", nil, err
	}
	u, err := url.Parse(r.Img)
	if err != nil || u.Host != s.xkcd().Images || (u.Scheme != "https" && s.xkcd().Images == Xkcd.Images) {
		return "", nil, ErrNoComic
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	res, err := xkcdClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", nil, ErrNoComic
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxComic+1))
	if err != nil {
		return "", nil, err
	}
	mime := stickerMime(b)
	if mime == "" || len(b) > maxComic {
		return "", nil, ErrNoComic
	}
	return mime, b, nil
}

func (s *Service) xkcd() XkcdSpace {
	if s.d.Xkcd.Base == "" {
		return Xkcd
	}
	return s.d.Xkcd
}

// xkcdJSON is a comic as xkcd.com gives it.
type xkcdJSON struct {
	Num        int32  `json:"num"`
	SafeTitle  string `json:"safe_title"`
	Alt        string `json:"alt"`
	Transcript string `json:"transcript"`
	Img        string `json:"img"`
	Year       string `json:"year"`
	Month      string `json:"month"`
	Day        string `json:"day"`
}

func (s *Service) fetchComic(ctx context.Context, n int32) (xkcdJSON, bool, error) {
	path := "/info.0.json"
	if n > 0 {
		path = fmt.Sprintf("/%d/info.0.json", n)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.xkcd().Base+path, nil)
	res, err := xkcdClient.Do(req)
	if err != nil {
		return xkcdJSON{}, false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		// Comic 404 does not exist, on purpose.
		return xkcdJSON{}, false, nil
	}
	if res.StatusCode != http.StatusOK {
		return xkcdJSON{}, false, fmt.Errorf("xkcd: %s for %s", res.Status, path)
	}
	var c xkcdJSON
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&c); err != nil || c.Num <= 0 || c.Img == "" {
		return xkcdJSON{}, false, errXkcdShape
	}
	return c, true, nil
}

// XkcdRefresh is the daily job: the newest comic's number, then every
// comic the index lacks, at most four a second (xkcd.com is a small
// space), newest first, so a first run that is stopped has the comics
// people ask for most. The newest is fetched again each day (its
// transcript can come later).
func (s *Service) XkcdRefresh(ctx context.Context) error {
	st := store.New(s.d.Pool)
	latest, ok, err := s.fetchComic(ctx, 0)
	if err != nil || !ok {
		return err
	}
	have, err := st.XkcdNums(ctx)
	if err != nil {
		return err
	}
	held := make(map[int32]bool, len(have))
	for _, n := range have {
		held[n] = true
	}
	if err := s.keepComic(ctx, st, latest); err != nil {
		return err
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for n := latest.Num - 1; n > 0; n-- {
		if held[n] {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		c, ok, err := s.fetchComic(ctx, n)
		if err != nil {
			return err
		}
		if ok {
			if err := s.keepComic(ctx, st, c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) keepComic(ctx context.Context, st *store.Queries, c xkcdJSON) error {
	var pub pgtype.Date
	if t, err := time.Parse("2006-1-2", c.Year+"-"+c.Month+"-"+c.Day); err == nil {
		pub = pgtype.Date{Time: t, Valid: true}
	}
	return st.XkcdPut(ctx, store.XkcdPutParams{Num: c.Num, Title: c.SafeTitle, Alt: c.Alt, Transcript: c.Transcript, Img: c.Img, Published: pub})
}

// UseXkcd points the service at another xkcd (tests: a stand-in server).
func (s *Service) UseXkcd(x XkcdSpace) { s.d.Xkcd = x }

// maxComic is the largest xkcd picture fetched (xkcd's are far smaller).
const maxComic = 4 << 20
