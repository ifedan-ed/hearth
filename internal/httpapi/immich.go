package httpapi

// A person's own Immich (internal/immichlive), connected in Settings with
// their own API key: the connection, the admins' default address, what
// the Immich picker reads (months, a month's photos, albums, search, the
// pictures and an original, streamed), the picker's Favourite and Delete
// (to Immich's trash), Send to Immich, and the lookup for older clients;
// and what the Immich side of Photos adds (immich_photos.go).
//
// Every call acts with the person's own key, so Immich decides what they
// may see; an asset id from the browser is checked to be an Immich id
// before it goes anywhere. Nothing is stored but the connection, and no
// job runs.

import (
	"context"
	"crypto/sha1"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/immichlive"
)

type immichStatusOutput struct {
	Body immichlive.ImmichStatus
}

type immichConnectInput struct {
	Body struct {
		URL string `json:"url" minLength:"1" maxLength:"2048"`
		Key string `json:"key" minLength:"1" maxLength:"256"`
	}
}

type immichAdminOutput struct {
	Body struct {
		DefaultURL string `json:"defaultUrl"`
		// CacheBytes is what the disk cache of pictures holds.
		CacheBytes string `json:"cacheBytes"`
	}
}

type immichAdminInput struct {
	Body struct {
		DefaultURL string `json:"defaultUrl" maxLength:"2048"`
	}
}

// ImmichViewQuery narrows the timeline to an album, a person or the
// favourites (one of them). It and ImmichAssetPath are exported because
// other inputs embed them: huma reads no parameter of an embedded type
// that is not.
type ImmichViewQuery struct {
	Album      string `query:"album" maxLength:"36"`
	Person     string `query:"person" maxLength:"36"`
	Favourites bool   `query:"favourites"`
}

func (q ImmichViewQuery) filter() (immichlive.Filter, error) {
	for _, id := range []string{q.Album, q.Person} {
		if id != "" && !immichlive.ValidID(id) {
			return immichlive.Filter{}, immichlive.ErrNotFound
		}
	}
	return immichlive.Filter{Album: q.Album, Person: q.Person, Favourites: q.Favourites}, nil
}

type immichMonthsOutput struct {
	Body struct {
		Months []immichlive.ImmichMonth `json:"months"`
	}
}

type immichMonthInput struct {
	ImmichViewQuery
	Bucket string `query:"bucket" required:"true" pattern:"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"`
}

type immichItemsOutput struct {
	Body immichlive.ImmichItems
}

type immichPictureInput struct {
	Asset       string `path:"asset" maxLength:"36"`
	Size        string `path:"size" enum:"thumbnail,preview"`
	V           string `query:"v" maxLength:"200" doc:"The asset's ThumbHash: with it the answer is cached for good"`
	IfNoneMatch string `header:"If-None-Match"`
}

type ImmichAssetPath struct {
	Asset string `path:"asset" maxLength:"36"`
}

type immichOriginalInput struct {
	ImmichAssetPath
	Download bool `query:"download" doc:"Answer it as a download"`
}

type immichAlbumsOutput struct {
	Body struct {
		Albums []immichlive.ImmichAlbum `json:"albums"`
	}
}

type immichSearchInput struct {
	Q    string `query:"q" maxLength:"500" required:"true"`
	By   string `query:"by" enum:"meaning,name,description,text" default:"meaning" doc:"By meaning, or by words in the file name, the description or the picture"`
	Page int    `query:"page" minimum:"1" default:"1"`
}

type immichPageOutput struct {
	Body immichlive.ImmichPage
}

type immichFileInput struct {
	Body struct {
		File int64 `json:"file"`
	}
}

type immichFavouriteInput struct {
	Asset string `path:"asset" maxLength:"36"`
	Body  struct {
		Favourite bool `json:"favourite"`
	}
}

type immichTrashInput struct {
	Body struct {
		Assets []string `json:"assets" minItems:"1" maxItems:"500"`
	}
}

type immichFindInput struct {
	File int64 `query:"file" required:"true"`
}

type immichSentOutput struct {
	Body struct {
		// URL opens the asset in Immich's own web app.
		URL string `json:"url"`
		// Already: Immich had the same picture.
		Already bool `json:"already"`
	}
}

// immichMaxSend bounds what Send to Immich reads from Files.
const immichMaxSend = 20 << 30

// immichSource rejects an oversized video before upload. A limited
// reader alone would treat a truncated file as a successful upload.
func immichSource(r io.Reader, size int64) (io.Reader, error) {
	if size > immichMaxSend {
		return nil, fault.New(413, "too_large", "Send to Immich accepts files up to 20 GiB")
	}
	if size < 0 {
		return nil, fault.Invalid("unknown_size", "The file size could not be read")
	}
	return &immichBody{r: r, left: size}, nil
}

type immichBody struct {
	r    io.Reader
	left int64
}

// Require the entire file. If storage returns a different length,
// interrupt the multipart body before it can have a closing boundary.
func (b *immichBody) Read(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		p = p[:b.left+1]
	}
	n, err := b.r.Read(p)
	if int64(n) > b.left || (err == io.EOF && int64(n) != b.left) {
		return 0, fault.New(409, "file_changed", "The file size changed. Open the file again and retry.")
	}
	b.left -= int64(n)
	return n, err
}

func (s *Server) registerImmich() {
	tags := []string{"Immich"}
	op := func(id, method, p, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: p, Summary: summary, Tags: tags}
	}
	// conn is the person's connection.
	conn := func(ctx context.Context) (*immichlive.Conn, error) {
		return s.immich.Of(ctx, principal(ctx).User.ID)
	}
	asset := func(id string) error {
		if !immichlive.ValidID(id) {
			return immichlive.ErrNotFound
		}
		return nil
	}

	register(s, op("immich", http.MethodGet, "/immich", "The person's Immich connection"), MemberDevice,
		func(ctx context.Context, _ *empty) (*immichStatusOutput, error) {
			st, err := s.immich.StatusOf(ctx, principal(ctx).User.ID)
			return &immichStatusOutput{Body: st}, err
		})
	register(s, op("immich-connect", http.MethodPut, "/immich", "Connect the person's Immich with their own API key"), Member,
		func(ctx context.Context, in *immichConnectInput) (*immichStatusOutput, error) {
			st, err := s.immich.Connect(ctx, principal(ctx).User.ID, in.Body.URL, in.Body.Key)
			return &immichStatusOutput{Body: st}, err
		})
	disc := op("immich-disconnect", http.MethodDelete, "/immich", "Forget the person's Immich connection and key")
	disc.DefaultStatus = 204
	register(s, disc, Member,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return nil, s.immich.Disconnect(ctx, principal(ctx).User.ID)
		})
	register(s, op("admin-immich", http.MethodGet, "/admin/immich", "Immich: the default address offered"), Admin,
		func(ctx context.Context, _ *empty) (*immichAdminOutput, error) {
			out := &immichAdminOutput{}
			var err error
			out.Body.DefaultURL, err = s.immich.DefaultURL(ctx)
			out.Body.CacheBytes = s.immich.CacheBytes()
			return out, err
		})
	register(s, op("admin-immich-set", http.MethodPut, "/admin/immich", "Immich: set the default address (empty: none)"), AdminFresh,
		func(ctx context.Context, in *immichAdminInput) (*immichAdminOutput, error) {
			out := &immichAdminOutput{}
			var err error
			out.Body.DefaultURL, err = s.immich.SetDefaultURL(ctx, in.Body.DefaultURL)
			out.Body.CacheBytes = s.immich.CacheBytes()
			return out, err
		})

	register(s, op("immich-months", http.MethodGet, "/immich/months", "The library's months and their counts (or an album's)"), MemberDevice,
		func(ctx context.Context, in *ImmichViewQuery) (*immichMonthsOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			out := &immichMonthsOutput{}
			out.Body.Months, err = c.Months(ctx, f)
			return out, immichErr(err)
		})
	register(s, op("immich-month", http.MethodGet, "/immich/month", "One month's photos, as parallel arrays"), MemberDevice,
		func(ctx context.Context, in *immichMonthInput) (*immichItemsOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			items, err := c.MonthItems(ctx, f, in.Bucket)
			return &immichItemsOutput{Body: items}, immichErr(err)
		})
	register(s, op("immich-albums", http.MethodGet, "/immich/albums", "The person's albums"), MemberDevice,
		func(ctx context.Context, _ *empty) (*immichAlbumsOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			out := &immichAlbumsOutput{}
			out.Body.Albums, err = c.Albums(ctx)
			return out, immichErr(err)
		})
	register(s, op("immich-search", http.MethodGet, "/immich/search", "Immich's search, by meaning or by words"), MemberDevice,
		func(ctx context.Context, in *immichSearchInput) (*immichPageOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			q := strings.TrimSpace(in.Q)
			if q == "" {
				return nil, fault.Invalid("no_query", "Say what to look for")
			}
			var p immichlive.ImmichPage
			if in.By == "meaning" {
				p, err = c.Smart(ctx, q, in.Page)
			} else {
				p, err = c.Words(ctx, in.By, q, in.Page)
			}
			return &immichPageOutput{Body: p}, immichErr(err)
		})

	pic := op("immich-picture", http.MethodGet, "/immich/assets/{asset}/picture/{size}", "A photo's thumbnail or preview, cached")
	pic.Responses = map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/webp": {}, "image/jpeg": {}}},
		"304": {Description: "Not modified"}}
	register(s, pic, MemberDevice,
		func(ctx context.Context, in *immichPictureInput) (*huma.StreamResponse, error) {
			if err := asset(in.Asset); err != nil {
				return nil, err
			}
			return s.immichPicture(ctx, in.Asset, in.Size, in.V, in.IfNoneMatch)
		})
	orig := op("immich-original", http.MethodGet, "/immich/assets/{asset}/original", "A photo's original (a picked photo, attached or inserted)")
	register(s, withBytes("The file, with Immich's media type", []string{"image/*", "video/*"}, orig), MemberDevice,
		func(ctx context.Context, in *immichOriginalInput) (*huma.StreamResponse, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if err := asset(in.Asset); err != nil {
				return nil, err
			}
			res, err := c.Original(ctx, in.Asset)
			if err != nil {
				return nil, immichErr(err)
			}
			if in.Download {
				res.Header.Set("Content-Disposition", contentDisposition("attachment", immichFileName(res.Header.Get("Content-Disposition"), in.Asset)))
			}
			return immichBytes(res), nil
		})

	fav := op("immich-favourite", http.MethodPut, "/immich/assets/{asset}/favourite", "Set or clear a photo's favourite in Immich")
	fav.DefaultStatus = 204
	register(s, fav, Member,
		func(ctx context.Context, in *immichFavouriteInput) (*empty, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if err := asset(in.Asset); err != nil {
				return nil, err
			}
			if !c.Can(immichlive.Favouring...) {
				return nil, fault.New(403, "immich_permission", "The Immich API key may not change photos (asset.update)")
			}
			return nil, immichErr(c.SetFavourite(ctx, in.Asset, in.Body.Favourite))
		})
	trash := op("immich-trash", http.MethodPost, "/immich/trash", "Move photos to Immich's trash")
	trash.DefaultStatus = 204
	register(s, trash, Member,
		func(ctx context.Context, in *immichTrashInput) (*empty, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			for _, id := range in.Body.Assets {
				if err := asset(id); err != nil {
					return nil, err
				}
			}
			if !c.Can(immichlive.Trashing...) {
				return nil, fault.New(403, "immich_permission", "The Immich API key may not delete photos (asset.delete)")
			}
			return nil, immichErr(c.Trash(ctx, in.Body.Assets))
		})
	s.registerImmichPhotos(op, conn, asset)

	register(s, op("immich-send", http.MethodPost, "/immich/send", "Send a picture or video from Files to Immich, as a new asset"), Member,
		func(ctx context.Context, in *immichFileInput) (*immichSentOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if !c.Can(immichlive.Sending...) {
				return nil, fault.New(403, "immich_permission", "The Immich API key may not upload (asset.upload)")
			}
			u := fuser(principal(ctx))
			// Bind the bytes to the chosen file even across a concurrent
			// move. ReadEntry releases its hold before the upload starts.
			r, d, err := s.files.ReadEntry(ctx, u, in.Body.File, "", 0, -1)
			if err != nil {
				return nil, err
			}
			defer r.Close()
			n := d.Node
			if !strings.HasPrefix(n.Mime, "image/") && !strings.HasPrefix(n.Mime, "video/") {
				return nil, fault.Invalid("not_media", "Only pictures and videos go to Immich")
			}
			body, err := immichSource(r, n.Size)
			if err != nil {
				return nil, err
			}
			id, dup, err := c.Send(ctx, body, n.Name, n.Mime, n.MTime, n.MTime)
			if err != nil {
				return nil, immichErr(err)
			}
			out := &immichSentOutput{}
			out.Body.URL, out.Body.Already = c.WebURL(id), dup
			return out, nil
		})
	register(s, op("immich-find", http.MethodGet, "/immich/find", "Where a picture from Files is in Immich (by its checksum)"), MemberDevice,
		func(ctx context.Context, in *immichFindInput) (*immichSentOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			u := fuser(principal(ctx))
			r, d, err := s.files.ReadEntry(ctx, u, in.File, "", 0, -1)
			if err != nil {
				return nil, err
			}
			defer r.Close()
			body, err := immichSource(r, d.Node.Size)
			if err != nil {
				return nil, err
			}
			h := sha1.New()
			if _, err := io.Copy(h, body); err != nil {
				return nil, err
			}
			id, err := c.Find(ctx, h.Sum(nil))
			if err != nil {
				return nil, immichErr(err)
			}
			if id == "" {
				return nil, fault.New(404, "not_in_immich", "Not in Immich")
			}
			out := &immichSentOutput{}
			out.Body.URL, out.Body.Already = c.WebURL(id), true
			return out, nil
		})
}

// immichErr turns a client error into the API's words.
func immichErr(err error) error {
	if err == nil {
		return nil
	}
	return immichlive.Public(err)
}

// immichPicture answers a picture: 304 when the browser's copy is still
// it (no read at all), else from the cache or Immich.
func (s *Server) immichPicture(ctx context.Context, id, size, version, ifNoneMatch string) (*huma.StreamResponse, error) {
	user := principal(ctx).User.ID
	etag := immichlive.ETagOf(user, id, size, version)
	cache := func(hctx huma.Context) {
		hctx.SetHeader("ETag", etag)
		if version != "" {
			hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
		} else {
			hctx.SetHeader("Cache-Control", "private, no-cache")
		}
	}
	if ifNoneMatch == etag {
		// Still connected, and still shown? The browser keeps its copies,
		// but is not told they hold.
		if err := s.immich.Holds(ctx, user, id, size); err != nil {
			return nil, err
		}
		return &huma.StreamResponse{Body: func(hctx huma.Context) {
			cache(hctx)
			hctx.SetStatus(http.StatusNotModified)
		}}, nil
	}
	p, err := s.immich.PictureOf(ctx, user, id, size, version)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		cache(hctx)
		hctx.SetHeader("Content-Type", p.Mime)
		hctx.SetHeader("Content-Length", strconv.Itoa(len(p.Data)))
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(p.Data)
	}}, nil
}
