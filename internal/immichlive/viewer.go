package immichlive

// What only the Immich side of Photos reads (Maintainer, 2026-12-23): the
// timeline's opening answer, people, Immich's search by words, one
// picture's details and a video's bytes. Everything here is a read; the
// changes are the pickers' own (SetFavourite, Trash).

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Opening is a view's first answer: every month's count, and the photos of
// the newest months, enough for a first screen, so the screen draws after
// one request.
type ImmichOpening struct {
	Months []ImmichMonth `json:"months"`
	// First are the photos of the first len(First) months.
	First []ImmichItems `json:"first"`
}

// How much the opening answer carries: months until firstPhotos are in, at
// most firstMonths of them.
const (
	firstPhotos = 120
	firstMonths = 6
)

// Open reads a view's months and its first screen's photos. Months that
// could not be read are left out, with those after them: the screen asks
// for them like any other month.
func (c *Client) Open(ctx context.Context, f Filter) (ImmichOpening, error) {
	ms, err := c.Months(ctx, f)
	if err != nil {
		return ImmichOpening{}, err
	}
	n, photos := 0, 0
	for n < len(ms) && n < firstMonths && photos < firstPhotos {
		photos += ms[n].Count
		n++
	}
	items, errs := make([]ImmichItems, n), make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { items[i], errs[i] = c.MonthItems(ctx, f, ms[i].Bucket) })
	}
	wg.Wait()
	out := ImmichOpening{Months: ms, First: []ImmichItems{}}
	for i := range n {
		if errs[i] != nil {
			break
		}
		out.First = append(out.First, items[i])
	}
	return out, nil
}

// Ways are the searches this Immich answers: by file name and description
// always; by meaning (its machine learning) and by the text in pictures
// only where its admins have them on.
type ImmichWays struct {
	Meaning bool `json:"meaning"`
	Text    bool `json:"text"`
}

// Ways reads what the server has on.
func (c *Client) Ways(ctx context.Context) (ImmichWays, error) {
	var f struct {
		SmartSearch bool `json:"smartSearch"`
		OCR         bool `json:"ocr"`
	}
	err := c.get(ctx, "/api/server/features", nil, &f)
	return ImmichWays{Meaning: f.SmartSearch, Text: f.OCR}, err
}

// wordFields are the ways to search by words and Immich's field for each.
var wordFields = map[string]string{"name": "originalFileName", "description": "description", "text": "ocr"}

// Words is Immich's search by words in one field (a key of wordFields),
// newest first, over the timeline's pictures (shown).
func (c *Client) Words(ctx context.Context, by, query string, page int) (ImmichPage, error) {
	field, ok := wordFields[by]
	if !ok {
		return ImmichPage{}, ErrNotFound
	}
	var r searchAnswer
	err := c.send(ctx, http.MethodPost, "/api/search/metadata", map[string]any{field: query, "page": max(page, 1), "size": PageSize,
		"order": "desc", "visibility": shown}, &r)
	return c.page(r), err
}

// Person is someone Immich found in the pictures; Name is empty until the
// person names them there.
type ImmichPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Version changes when their picture may have (its address).
	Version string `json:"version,omitempty"`
}

// People is one page of them, in Immich's order, and the next page's
// number (0: no more).
type ImmichPeople struct {
	People []ImmichPerson `json:"people"`
	Next   int            `json:"next"`
}

// peoplePage is how many people one page holds.
const peoplePage = 200

type personAnswer struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsHidden  bool   `json:"isHidden"`
	UpdatedAt string `json:"updatedAt"`
}

// People lists the people, those hidden in Immich left out.
func (c *Client) People(ctx context.Context, page int) (ImmichPeople, error) {
	page = max(page, 1)
	var r struct {
		People      []personAnswer `json:"people"`
		HasNextPage bool           `json:"hasNextPage"`
	}
	q := url.Values{"page": {strconv.Itoa(page)}, "size": {strconv.Itoa(peoplePage)}, "withHidden": {"false"}}
	if err := c.get(ctx, "/api/people", q, &r); err != nil {
		return ImmichPeople{}, err
	}
	out := ImmichPeople{People: make([]ImmichPerson, 0, len(r.People))}
	for _, p := range r.People {
		if !p.IsHidden {
			out.People = append(out.People, ImmichPerson{ID: p.ID, Name: p.Name, Version: p.UpdatedAt})
		}
	}
	if r.HasNextPage {
		out.Next = page + 1
	}
	return out, nil
}

// PersonOf reads one person (the title over their pictures).
func (c *Client) PersonOf(ctx context.Context, id string) (ImmichPerson, error) {
	var p personAnswer
	if err := c.get(ctx, "/api/people/"+id, nil, &p); err != nil {
		return ImmichPerson{}, err
	}
	if p.IsHidden {
		return ImmichPerson{}, ErrNotFound
	}
	return ImmichPerson{ID: p.ID, Name: p.Name, Version: p.UpdatedAt}, nil
}

// Face streams a person's picture.
func (c *Client) Face(ctx context.Context, id string) (*http.Response, error) {
	return c.do(ctx, request{method: http.MethodGet, path: "/api/people/" + id + "/thumbnail"})
}

// Details is one picture as the viewer shows it, in the words of Hearth's
// own (photos.PhotoDetails), so one panel draws both.
type ImmichDetails struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	// Taken is the moment; TakenLocal the clock where it was taken, and
	// Offset that place's minutes from UTC when Immich knows them.
	Taken       time.Time      `json:"taken"`
	TakenLocal  string         `json:"takenLocal"`
	Offset      *int           `json:"offset,omitempty"`
	Size        int64          `json:"size"`
	Width       int            `json:"width"`
	Height      int            `json:"height"`
	DurationMs  int64          `json:"durationMs"`
	CameraMake  string         `json:"cameraMake"`
	CameraModel string         `json:"cameraModel"`
	Lens        string         `json:"lens"`
	Exif        map[string]any `json:"exif"`
	Place       string         `json:"place"`
	Description string         `json:"description"`
	// Mine: the key's own picture, which it may change if its permissions
	// allow.
	Mine bool `json:"mine"`
	// Stack is how many pictures are stacked under this one in Immich (0:
	// none); the timeline shows the first only, as Immich's does.
	Stack int `json:"stack"`
}

// DetailsOf reads one picture. One that is locked, archived, hidden or in
// the trash is not found, whatever the key could read: no screen of
// Hearth's shows those.
func (c *Client) DetailsOf(ctx context.Context, id string) (ImmichDetails, error) {
	var a struct {
		found
		Name       string    `json:"originalFileName"`
		Mime       string    `json:"originalMimeType"`
		Created    time.Time `json:"fileCreatedAt"`
		Visibility string    `json:"visibility"`
		IsTrashed  bool      `json:"isTrashed"`
		Stack      *struct {
			Count int `json:"assetCount"`
		} `json:"stack"`
		Exif struct {
			Make         *string  `json:"make"`
			Model        *string  `json:"model"`
			Lens         *string  `json:"lensModel"`
			FNumber      *float64 `json:"fNumber"`
			ISO          *float64 `json:"iso"`
			ExposureTime *string  `json:"exposureTime"`
			FocalLength  *float64 `json:"focalLength"`
			City         *string  `json:"city"`
			State        *string  `json:"state"`
			Country      *string  `json:"country"`
			TimeZone     *string  `json:"timeZone"`
			Description  *string  `json:"description"`
			Size         *int64   `json:"fileSizeInByte"`
		} `json:"exifInfo"`
	}
	if err := c.get(ctx, "/api/assets/"+id, nil, &a); err != nil {
		return ImmichDetails{}, err
	}
	if a.Visibility != shown || a.IsTrashed {
		return ImmichDetails{}, ErrNotFound
	}
	x := a.Exif
	d := ImmichDetails{ID: a.ID, Name: a.Name, Mime: a.Mime, Taken: a.Created, TakenLocal: a.LocalDateTime.UTC().Format("2006-01-02T15:04:05"),
		CameraMake: str(x.Make), CameraModel: str(x.Model), Lens: str(x.Lens), Exif: map[string]any{}, Description: str(x.Description),
		Mine: c.others(a.OwnerID) == 0}
	if str(x.TimeZone) != "" {
		// The local clock is given as if it were UTC, so the difference is
		// the zone; more than a day apart is no zone.
		if m := int(math.Round(a.LocalDateTime.Sub(a.Created).Minutes())); m > -24*60 && m < 24*60 {
			d.Offset = &m
		}
	}
	if x.Size != nil {
		d.Size = *x.Size
	}
	if a.Width != nil && a.Height != nil {
		d.Width, d.Height = *a.Width, *a.Height
	}
	if a.Duration != nil {
		d.DurationMs = *a.Duration
	}
	if a.Stack != nil {
		d.Stack = a.Stack.Count
	}
	// The names the panel reads (photos' exif).
	if v := str(x.ExposureTime); v != "" {
		d.Exif["exposure"] = v
	}
	for k, v := range map[string]*float64{"fNumber": x.FNumber, "iso": x.ISO, "focalLength": x.FocalLength} {
		if v != nil {
			d.Exif[k] = *v
		}
	}
	for _, p := range []*string{x.City, x.State, x.Country} {
		if v := str(p); v != "" {
			if d.Place != "" {
				d.Place += ", "
			}
			d.Place += v
		}
	}
	return d, nil
}

// CoverOf is the picture an album is shown with and its ThumbHash: the
// cover Immich chose (cover), unless that one is archived or otherwise not
// of the timeline, which Immich minds not; then the album's newest that
// is.
func (c *Client) CoverOf(ctx context.Context, album, cover string) (id, hash string, err error) {
	var a struct {
		Visibility string  `json:"visibility"`
		IsTrashed  bool    `json:"isTrashed"`
		Thumbhash  *string `json:"thumbhash"`
	}
	if err := c.get(ctx, "/api/assets/"+cover, nil, &a); err == nil && a.Visibility == shown && !a.IsTrashed {
		return cover, str(a.Thumbhash), nil
	}
	f := Filter{Album: album}
	ms, err := c.Months(ctx, f)
	if err != nil {
		return "", "", err
	}
	if len(ms) == 0 {
		return "", "", ErrNotFound
	}
	items, err := c.MonthItems(ctx, f, ms[0].Bucket)
	if err != nil {
		return "", "", err
	}
	if len(items.IDs) == 0 {
		return "", "", ErrNotFound
	}
	return items.IDs[0], items.Hashes[0], nil
}

// Video streams a video as Immich has it: the copy it already made for
// browsers, else the original. The range asked for is passed on, so
// seeking reads only what plays. It starts no transcoding (policy).
func (c *Client) Video(ctx context.Context, id, rng, ifRange string) (*http.Response, error) {
	// Named, so no transport compresses the answer: the lengths and ranges
	// are the file's.
	h := http.Header{"Accept-Encoding": {"identity"}}
	if rng != "" {
		h.Set("Range", rng)
		if ifRange != "" {
			h.Set("If-Range", ifRange)
		}
	}
	return c.do(ctx, request{method: http.MethodGet, path: "/api/assets/" + id + "/video/playback", header: h})
}
