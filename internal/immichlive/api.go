package immichlive

// The Immich operations Hearth uses (Immich 3 and 4), each answer
// narrowed to what the picker draws. The shapes the browser receives are
// parallel arrays, as Immich's own timeline answer is and as Hearth's
// Files timeline is (internal/photos timeline.go): a month of thousands
// of photos is one small answer.

import (
	"context"
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
)

// Version is Immich's version.
type Version struct {
	Major int `json:"major"`
	Minor int `json:"minor"`
	Patch int `json:"patch"`
}

func (v Version) String() string {
	return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
}

// Version checks the supported API on connect and when an existing
// connection first needs a version-specific method. A client lives for
// connTTL, so upgrading the server does not require reconnecting the key.
func (c *Client) Version(ctx context.Context) (Version, error) {
	if v := c.version.Load(); v != nil {
		return *v, nil
	}
	var v Version
	if err := c.get(ctx, "/api/server/version", nil, &v); err != nil {
		return Version{}, err
	}
	if v.Major != 3 && v.Major != 4 {
		return Version{}, fault.Invalid("immich_version", "Immich "+v.String()+". Hearth works with Immich 3.x and 4.x.")
	}
	c.version.Store(&v)
	return v, nil
}

// Me is the key's account and the key's permissions.
type Me struct {
	ID          string
	Name        string
	Permissions []string
}

// Me reads who the key belongs to and what it may do.
func (c *Client) Me(ctx context.Context) (Me, error) {
	var u struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := c.get(ctx, "/api/users/me", nil, &u); err != nil {
		return Me{}, err
	}
	var k struct {
		Permissions []string `json:"permissions"`
	}
	if err := c.get(ctx, "/api/api-keys/me", nil, &k); err != nil {
		return Me{}, err
	}
	return Me{ID: u.ID, Name: u.Name, Permissions: k.Permissions}, nil
}

// Filter narrows the timeline: the library's main timeline (with
// partners' photos and stacks folded, as Immich shows it), an album, a
// person or the favourites; at most one is set.
type Filter struct {
	Album      string
	Person     string
	Favourites bool
}

// shown is the visibility every read of the pickers asks for: the
// timeline's pictures, never the locked folder's (nor archived or hidden
// ones), named on each request rather than left to Immich's defaults,
// which differ by version and by session.
const shown = "timeline"

func (f Filter) query() url.Values {
	q := url.Values{"order": {"desc"}, "withStacked": {"true"}, "visibility": {shown}}
	switch {
	case f.Album != "":
		q.Set("albumId", f.Album)
	case f.Person != "":
		q.Set("personId", f.Person)
	case f.Favourites:
		// Without partners: Immich refuses the two together, a favourite
		// being its owner's mark.
		q.Set("isFavorite", "true")
	default:
		q.Set("withPartners", "true")
	}
	return q
}

// Month is one month of the timeline as Immich counts it, newest first.
type ImmichMonth struct {
	// Bucket is the month's first day, "2024-06-01".
	Bucket string `json:"bucket"`
	Count  int    `json:"count"`
}

// Months lists the timeline's months.
func (c *Client) Months(ctx context.Context, f Filter) ([]ImmichMonth, error) {
	var bs []struct {
		TimeBucket string `json:"timeBucket"`
		Count      int    `json:"count"`
	}
	if err := c.get(ctx, "/api/timeline/buckets", f.query(), &bs); err != nil {
		return nil, err
	}
	out := make([]ImmichMonth, 0, len(bs))
	for _, b := range bs {
		out = append(out, ImmichMonth{Bucket: dayOf(b.TimeBucket), Count: b.Count})
	}
	return out, nil
}

// dayOf keeps the date of an Immich bucket ("2024-06-01T00:00:00.000Z").
func dayOf(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// Flags of an item in a grid.
const (
	FlagFavourite = 1 << iota
	FlagVideo
	FlagLive
	FlagStack
	// FlagOthers: someone else's picture (a partner's, or in an album
	// shared with the person): seen and copied, never changed.
	FlagOthers
)

// Items are pictures for a grid, as parallel arrays: Immich's id, the
// shape (width over height), the ThumbHash (base64), the local time
// (seconds since 1970 as if it were UTC), the flags, a video's length
// (ms) and a stack's size.
type ImmichItems struct {
	IDs      []string  `json:"ids"`
	Ratios   []float64 `json:"ratios"`
	Hashes   []string  `json:"hashes"`
	Taken    []int64   `json:"taken"`
	Flags    []int32   `json:"flags"`
	Duration []int32   `json:"duration"`
	Stack    []int32   `json:"stack"`
}

func (it *ImmichItems) add(id string, ratio float64, hash string, taken time.Time, flags int32, duration int32, stack int32) {
	if ratio <= 0 {
		ratio = 1
	}
	it.IDs = append(it.IDs, id)
	it.Ratios = append(it.Ratios, ratio)
	it.Hashes = append(it.Hashes, hash)
	it.Taken = append(it.Taken, taken.Unix())
	it.Flags = append(it.Flags, flags)
	it.Duration = append(it.Duration, duration)
	it.Stack = append(it.Stack, stack)
}

func emptyItems() ImmichItems {
	return ImmichItems{IDs: []string{}, Ratios: []float64{}, Hashes: []string{}, Taken: []int64{}, Flags: []int32{}, Duration: []int32{}, Stack: []int32{}}
}

// MonthItems reads one month's photos, newest first.
func (c *Client) MonthItems(ctx context.Context, f Filter, bucket string) (ImmichItems, error) {
	q := f.query()
	q.Set("timeBucket", bucket+"T00:00:00.000Z")
	var b struct {
		ID               []string   `json:"id"`
		OwnerID          []string   `json:"ownerId"`
		Ratio            []float64  `json:"ratio"`
		Thumbhash        []*string  `json:"thumbhash"`
		FileCreatedAt    []string   `json:"fileCreatedAt"`
		LocalOffsetHours []float64  `json:"localOffsetHours"`
		IsFavorite       []bool     `json:"isFavorite"`
		IsImage          []bool     `json:"isImage"`
		Duration         []*int64   `json:"duration"`
		LivePhotoVideoID []*string  `json:"livePhotoVideoId"`
		Stack            [][]string `json:"stack"`
	}
	if err := c.get(ctx, "/api/timeline/bucket", q, &b); err != nil {
		return ImmichItems{}, err
	}
	out := emptyItems()
	for i, id := range b.ID {
		var flags int32
		if at(b.IsFavorite, i) {
			flags |= FlagFavourite
		}
		flags |= c.others(atS(b.OwnerID, i))
		if i < len(b.IsImage) && !b.IsImage[i] {
			flags |= FlagVideo
		}
		if i < len(b.LivePhotoVideoID) && b.LivePhotoVideoID[i] != nil {
			flags |= FlagLive
		}
		var stack int32
		if i < len(b.Stack) && len(b.Stack[i]) == 2 {
			n, _ := strconv.Atoi(b.Stack[i][1])
			stack = int32(n)
			flags |= FlagStack
		}
		taken := bucketTime(atS(b.FileCreatedAt, i))
		if i < len(b.LocalOffsetHours) {
			taken = taken.Add(time.Duration(b.LocalOffsetHours[i] * float64(time.Hour)))
		}
		var dur int32
		if i < len(b.Duration) && b.Duration[i] != nil {
			dur = int32(*b.Duration[i])
		}
		var hash string
		if i < len(b.Thumbhash) && b.Thumbhash[i] != nil {
			hash = *b.Thumbhash[i]
		}
		ratio := 1.0
		if i < len(b.Ratio) {
			ratio = b.Ratio[i]
		}
		out.add(id, ratio, hash, taken, flags, dur, stack)
	}
	c.shownIDs.add(out.IDs...)
	return out, nil
}

// bucketTime reads a month's fileCreatedAt. Immich 3.4 and 4.0 give it in
// UTC and do not say so ("2026-11-20T15:00:00"); everywhere else its times
// name their zone.
func bucketTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	t, _ := time.Parse("2006-01-02T15:04:05.999999999", s)
	return t
}

// others is FlagOthers when owner is known and not the key's account.
func (c *Client) others(owner string) int32 {
	if c.me == "" || owner == "" || owner == c.me {
		return 0
	}
	return FlagOthers
}

func at(v []bool, i int) bool { return i < len(v) && v[i] }

func atS(v []string, i int) string {
	if i < len(v) {
		return v[i]
	}
	return ""
}

// Album is an album with its cover.
type ImmichAlbum struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Count  int    `json:"count"`
	Cover  string `json:"cover,omitempty"`
	Shared bool   `json:"shared"`
	// By is the owner's name when the album is someone else's.
	By string `json:"by,omitempty"`
	// Version changes when the album does (its cover's address, so the
	// browser may keep the picture).
	Version string `json:"version,omitempty"`
}

// Albums lists the albums the person owns or that are shared with them.
func (c *Client) Albums(ctx context.Context) ([]ImmichAlbum, error) {
	var as []struct {
		ID         string  `json:"id"`
		AlbumName  string  `json:"albumName"`
		AssetCount int     `json:"assetCount"`
		Thumb      *string `json:"albumThumbnailAssetId"`
		Shared     bool    `json:"shared"`
		UpdatedAt  string  `json:"updatedAt"`
		Users      []struct {
			Role string `json:"role"`
			User struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"user"`
		} `json:"albumUsers"`
	}
	if err := c.get(ctx, "/api/albums", nil, &as); err != nil {
		return nil, err
	}
	out := make([]ImmichAlbum, 0, len(as))
	for _, a := range as {
		al := ImmichAlbum{ID: a.ID, Name: a.AlbumName, Count: a.AssetCount, Cover: str(a.Thumb), Shared: a.Shared, Version: a.UpdatedAt}
		for _, u := range a.Users {
			if u.Role == "owner" && c.others(u.User.ID) != 0 {
				al.By = u.User.Name
			}
		}
		out = append(out, al)
	}
	return out, nil
}

// AlbumName reads one album's name.
func (c *Client) AlbumName(ctx context.Context, id string) (string, error) {
	var a struct {
		AlbumName string `json:"albumName"`
	}
	err := c.get(ctx, "/api/albums/"+id, nil, &a)
	return a.AlbumName, err
}

// Page is one page of search results and the next page's number (0: no
// more).
type ImmichPage struct {
	Items ImmichItems `json:"items"`
	Next  int         `json:"next"`
}

// PageSize is how many results a page of search holds.
const PageSize = 200

// found is one asset of a search answer, the fields read.
type found struct {
	ID               string    `json:"id"`
	OwnerID          string    `json:"ownerId"`
	Type             string    `json:"type"`
	LocalDateTime    time.Time `json:"localDateTime"`
	IsFavorite       bool      `json:"isFavorite"`
	Width            *int      `json:"width"`
	Height           *int      `json:"height"`
	Thumbhash        *string   `json:"thumbhash"`
	Duration         *int64    `json:"duration"`
	LivePhotoVideoID *string   `json:"livePhotoVideoId"`
}

// searchAnswer is Immich's answer to a search.
type searchAnswer struct {
	Assets struct {
		Items    []found `json:"items"`
		NextPage *string `json:"nextPage"`
	} `json:"assets"`
}

func (c *Client) page(a searchAnswer) ImmichPage {
	out := ImmichPage{Items: emptyItems()}
	for _, x := range a.Assets.Items {
		var flags int32
		if x.IsFavorite {
			flags |= FlagFavourite
		}
		if x.Type == "VIDEO" {
			flags |= FlagVideo
		}
		if x.LivePhotoVideoID != nil {
			flags |= FlagLive
		}
		flags |= c.others(x.OwnerID)
		ratio := 1.0
		if x.Width != nil && x.Height != nil && *x.Height > 0 {
			ratio = float64(*x.Width) / float64(*x.Height)
		}
		var dur int32
		if x.Duration != nil {
			dur = int32(*x.Duration)
		}
		out.Items.add(x.ID, ratio, str(x.Thumbhash), x.LocalDateTime, flags, dur, 0)
	}
	c.shownIDs.add(out.Items.IDs...)
	if a.Assets.NextPage != nil {
		out.Next, _ = strconv.Atoi(*a.Assets.NextPage)
	}
	return out
}

// Smart is Immich's search by meaning ("a dog on a beach"), over the
// timeline's pictures (shown).
func (c *Client) Smart(ctx context.Context, query string, page int) (ImmichPage, error) {
	var r searchAnswer
	err := c.send(ctx, http.MethodPost, "/api/search/smart", map[string]any{"query": query, "page": max(page, 1), "size": PageSize,
		"visibility": shown}, &r)
	return c.page(r), err
}

// Sizes of a picture Immich makes: thumbnail (250 px, WebP) and preview
// (1440 px, JPEG).
var Sizes = map[string]bool{"thumbnail": true, "preview": true}

// Picture streams an asset's thumbnail or preview.
func (c *Client) Picture(ctx context.Context, id, size string) (*http.Response, error) {
	return c.do(ctx, request{method: http.MethodGet, path: "/api/assets/" + id + "/thumbnail", query: url.Values{"size": {size}}})
}

// Original streams an asset's original file (a picked photo attached or
// inserted elsewhere in Hearth), if Hearth shows it (shown.go).
func (c *Client) Original(ctx context.Context, id string) (*http.Response, error) {
	if err := c.Allowed(ctx, id, fullTime); err != nil {
		return nil, err
	}
	return c.do(ctx, request{method: http.MethodGet, path: "/api/assets/" + id + "/original"})
}

// Send uploads a file from Files to Immich as a new asset (Files' "Send
// to Immich"); Immich answers "duplicate" with the asset it already has
// when the same bytes are there. It answers the asset's id.
func (c *Client) Send(ctx context.Context, body io.Reader, name, mime string, created, modified time.Time) (id string, duplicate bool, err error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			for _, f := range [][2]string{{"fileCreatedAt", created.UTC().Format(time.RFC3339Nano)}, {"fileModifiedAt", modified.UTC().Format(time.RFC3339Nano)},
				{"filename", name}} {
				if err := mw.WriteField(f[0], f[1]); err != nil {
					return err
				}
			}
			h := textproto.MIMEHeader{}
			h.Set("Content-Disposition", `form-data; name="assetData"; filename="`+strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(name)+`"`)
			h.Set("Content-Type", mime)
			w, err := mw.CreatePart(h)
			if err != nil {
				return err
			}
			if _, err := io.Copy(w, body); err != nil {
				return err
			}
			return mw.Close()
		}()
		pw.CloseWithError(err)
	}()
	var r struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	err = c.call(ctx, request{method: http.MethodPost, path: "/api/assets", body: pr, ctype: mw.FormDataContentType()}, &r)
	_ = pr.Close()
	if err != nil {
		return "", false, err
	}
	if !ValidID(r.ID) || (r.Status != "created" && r.Status != "duplicate") {
		return "", false, ErrUnreachable
	}
	return r.ID, r.Status == "duplicate", nil
}

// SetFavourite sets or clears an asset's favourite (asset.update).
func (c *Client) SetFavourite(ctx context.Context, id string, on bool) error {
	if !ValidID(id) {
		return ErrRefused
	}
	v, err := c.Version(ctx)
	if err != nil {
		return err
	}
	method := http.MethodPut
	if v.Major == 4 {
		method = http.MethodPatch
	}
	return c.send(ctx, method, "/api/assets/"+id, map[string]bool{"isFavorite": on}, nil)
}

// Trash asks Immich to move assets to its trash (asset.delete), never
// to force deletion. The Immich server sets the retention period.
func (c *Client) Trash(ctx context.Context, ids []string) error {
	// After it, so a list read meanwhile does not bring them back.
	defer c.shownIDs.remove(ids...)
	return c.send(ctx, http.MethodDelete, "/api/assets", map[string]any{"ids": ids, "force": false}, nil)
}

// Find is the asset with this SHA-1 in the key's library ("" when none):
// retained for clients that link to existing assets.
func (c *Client) Find(ctx context.Context, sha1 []byte) (string, error) {
	var r searchAnswer
	err := c.send(ctx, http.MethodPost, "/api/search/metadata", map[string]any{"checksum": base64.StdEncoding.EncodeToString(sha1), "size": 1}, &r)
	if err != nil || len(r.Assets.Items) == 0 {
		return "", err
	}
	return r.Assets.Items[0].ID, nil
}

// WebURL is the address of an asset in Immich's own web app.
func (c *Client) WebURL(id string) string { return c.base + "/photos/" + id }

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
