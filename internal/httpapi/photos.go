package httpapi

// Photos (internal/photos): the timeline's two requests, one photo's
// details and pictures, actions on a selection, the trash, settings.
//
// Every operation on one photo by its id is registered with the PhotoID
// access rule: the access middleware checks that the photo is in the
// person's timeline and that Files still lets them see it (photos.Visible)
// before any handler runs, and puts the file in the context. A hidden
// photo also needs a recent password confirmation there.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/photos"
)

type photoKey struct{}

// photoNode is the photo the PhotoID rule checked.
func photoNode(ctx context.Context) files.Node {
	n, _ := ctx.Value(photoKey{}).(files.Node)
	return n
}

// photoAccess runs photos.Visible for the {id} in the path (after the
// person is known) and passes the file on.
func (s *Server) photoAccess(ctx huma.Context, p *Principal) (context.Context, error) {
	if s.photos == nil {
		return nil, errNotFound
	}
	id, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
	if err != nil {
		return nil, errNotFound
	}
	u := fuser(p)
	n, err := s.photos.Visible(ctx.Context(), u, id)
	if err != nil {
		return nil, err
	}
	if hidden, err := s.photos.IsHidden(ctx.Context(), u, id); err != nil {
		return nil, err
	} else if hidden && (p.Session == nil || !s.auth.Confirmed(p.Session)) {
		return nil, errConfirm
	}
	return context.WithValue(ctx.Context(), photoKey{}, n), nil
}

type photoViewInput struct {
	View string `query:"view" enum:",favourites,videos,archive" default:""`
	// Folder narrows the timeline to a folder and its subfolders (Files'
	// Timeline view); "" or "/" is all of Files.
	Folder string `query:"folder" maxLength:"4096"`
	// First: the first window comes with the spine (First), so the view
	// draws after one request.
	First bool `query:"first"`
}

type photoSpineOutput struct {
	Body photos.TimelineSpine
}

type photoWindowInput struct {
	View    string `query:"view" enum:",favourites,videos,archive" default:""`
	Folder  string `query:"folder" maxLength:"4096"`
	From    int    `query:"from" minimum:"0"`
	Count   int    `query:"count" minimum:"1" maximum:"500" default:"500"`
	Version int64  `query:"v"`
}

// photoHiddenInput is the hidden view's spine: in a folder, with its
// first window.
type photoHiddenInput struct {
	Folder string `query:"folder" maxLength:"4096"`
	First  bool   `query:"first"`
}

type photoHiddenWindowInput struct {
	Folder  string `query:"folder" maxLength:"4096"`
	From    int    `query:"from" minimum:"0"`
	Count   int    `query:"count" minimum:"1" maximum:"500" default:"500"`
	Version int64  `query:"v"`
}

type photoWindowOutput struct {
	Body photos.TimelineWindow
}

type photoAssetOutput struct {
	Body photos.PhotoDetails
}

type photoTierInput struct {
	ID   int64  `path:"id"`
	Tier string `path:"tier" enum:"grid,preview"`
	// K is the version from Window.Keys. Cache the picture for a year
	// only when that version still matches the returned bytes.
	K string `query:"k" maxLength:"16"`
}

type photoActionInput struct {
	Body struct {
		IDs    []int64 `json:"ids" minItems:"1" maxItems:"5000"`
		Action string  `json:"action" enum:"favourite,unfavourite,archive,unarchive,hide,unhide,delete"`
	}
}

type photoActionOutput struct {
	Body struct {
		Done int `json:"done"`
	}
}

type photoTrashOutput struct {
	Body struct {
		Items []photos.DeletedPhoto `json:"items"`
	}
}

type photoTrashTierInput struct {
	ID   int64  `path:"id"`
	Tier string `path:"tier" enum:"grid,preview"`
}

type photoSettingsOutput struct {
	Body struct {
		Sources       []photos.PhotoFolder `json:"sources"`
		IndexProgress photos.IndexProgress `json:"progress"`
	}
}

// photoMountInput shows an external or network mount (at Folder) in the
// person's timelines, or leaves it out again.
type photoMountInput struct {
	Body struct {
		Folder string `json:"folder" minLength:"1" maxLength:"4096"`
		Shown  bool   `json:"shown"`
	}
}

type photoSourceInput struct {
	Body struct {
		Path string `json:"path" minLength:"1" maxLength:"4096"`
	}
}

type photoSourceOutput struct {
	Body photos.PhotoFolder
}

func (s *Server) registerPhotos() {
	tags := []string{"Photos"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	register(s, op("photos-timeline", http.MethodGet, "/photos/timeline", "The timeline's spine: every photo's day and shape, packed"), MemberDevice,
		photosOn(s, func(ctx context.Context, in *photoViewInput) (*photoSpineOutput, error) {
			u := fuser(principal(ctx))
			sp, err := s.photos.Timeline(ctx, u, in.View, in.Folder)
			if err == nil && in.First {
				w, werr := s.photos.WindowOf(ctx, u, in.View, in.Folder, 0, photos.WindowSize, sp.Version)
				if werr != nil {
					return nil, werr
				}
				sp.First = &w
			}
			return &photoSpineOutput{Body: sp}, err
		}))
	register(s, op("photos-hidden-timeline", http.MethodGet, "/photos/hidden/timeline", "The hidden photos' spine"), PhotoFresh,
		photosOn(s, func(ctx context.Context, in *photoHiddenInput) (*photoSpineOutput, error) {
			u := fuser(principal(ctx))
			sp, err := s.photos.Timeline(ctx, u, "hidden", in.Folder)
			if err == nil && in.First {
				w, werr := s.photos.WindowOf(ctx, u, "hidden", in.Folder, 0, photos.WindowSize, sp.Version)
				if werr != nil {
					return nil, werr
				}
				sp.First = &w
			}
			return &photoSpineOutput{Body: sp}, err
		}))
	register(s, op("photos-window", http.MethodGet, "/photos/timeline/window", "Photos n to n+count of a timeline, as parallel arrays"), MemberDevice,
		photosOn(s, func(ctx context.Context, in *photoWindowInput) (*photoWindowOutput, error) {
			w, err := s.photos.WindowOf(ctx, fuser(principal(ctx)), in.View, in.Folder, in.From, in.Count, in.Version)
			return &photoWindowOutput{Body: w}, err
		}))
	register(s, op("photos-hidden-window", http.MethodGet, "/photos/hidden/timeline/window", "A window of the hidden photos"), PhotoFresh,
		photosOn(s, func(ctx context.Context, in *photoHiddenWindowInput) (*photoWindowOutput, error) {
			w, err := s.photos.WindowOf(ctx, fuser(principal(ctx)), "hidden", in.Folder, in.From, in.Count, in.Version)
			return &photoWindowOutput{Body: w}, err
		}))
	register(s, op("photos-asset", http.MethodGet, "/photos/{id}", "One photo's details"), PhotoID,
		photosOn(s, func(ctx context.Context, _ *idPath) (*photoAssetOutput, error) {
			a, err := s.photos.AssetOf(ctx, fuser(principal(ctx)), photoNode(ctx))
			return &photoAssetOutput{Body: a}, err
		}))
	tierResp := map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/jpeg": {}, "image/png": {}}}}
	tierOp := op("photos-tier", http.MethodGet, "/photos/{id}/tier/{tier}", "A photo's picture: grid (360 px) or preview (1600 px)")
	tierOp.Responses = tierResp
	register(s, tierOp, PhotoID,
		photosOn(s, func(ctx context.Context, in *photoTierInput) (*huma.StreamResponse, error) {
			t, _ := photos.ParseTier(in.Tier)
			pic, err := s.photos.TierOf(ctx, in.ID, t)
			// Marked as Files' own previews are (watermark.go); the mark
			// carries the minute, so the browser keeps none.
			n := photoNode(ctx)
			if m := markOfViewer(principal(ctx), n, time.Now()); m != nil && err == nil {
				n.ETag = pic.ETag
				c, ok, err := s.marked(ctx, n, m, "photo-"+in.Tier, pic.Type, func() bool { return false },
					func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(pic.Data)), nil })
				if err != nil {
					return nil, err
				}
				if ok {
					return serveMarked(c, "inline", n.Name), nil
				}
			}
			return s.picture(pic, in.K, err)
		}))
	register(s, op("photos-action", http.MethodPost, "/photos/actions", "Favourite, archive, hide or delete photos"), MemberDevice,
		photosOn(s, func(ctx context.Context, in *photoActionInput) (*photoActionOutput, error) {
			u := fuser(principal(ctx))
			on, off := true, false
			var n int
			var err error
			switch in.Body.Action {
			case "favourite", "unfavourite":
				n, err = s.photos.Favourite(ctx, u, in.Body.IDs, in.Body.Action == "favourite")
			case "archive":
				n, err = s.photos.Mark(ctx, u, in.Body.IDs, &on, nil)
			case "unarchive":
				n, err = s.photos.Mark(ctx, u, in.Body.IDs, &off, nil)
			case "hide":
				n, err = s.photos.Mark(ctx, u, in.Body.IDs, nil, &on)
			case "unhide":
				n, err = s.photos.Mark(ctx, u, in.Body.IDs, nil, &off)
			case "delete":
				n, err = s.photos.Delete(ctx, u, in.Body.IDs)
			}
			out := &photoActionOutput{}
			out.Body.Done = n
			return out, err
		}))
	register(s, op("photos-trash", http.MethodGet, "/photos/trash", "Deleted photos and videos (Files' trash)"), MemberDevice,
		photosOn(s, func(ctx context.Context, _ *empty) (*photoTrashOutput, error) {
			items, err := s.photos.Trash(ctx, fuser(principal(ctx)))
			out := &photoTrashOutput{}
			out.Body.Items = items
			return out, err
		}))
	trashOp := op("photos-trash-tier", http.MethodGet, "/photos/trash/{id}/tier/{tier}", "A deleted photo's picture")
	trashOp.Responses = tierResp
	register(s, trashOp, MemberDevice,
		photosOn(s, func(ctx context.Context, in *photoTrashTierInput) (*huma.StreamResponse, error) {
			t, _ := photos.ParseTier(in.Tier)
			pic, err := s.photos.TrashTier(ctx, fuser(principal(ctx)), in.ID, t)
			return s.picture(pic, "", err)
		}))
	register(s, op("photos-settings", http.MethodGet, "/photos/settings", "Photos settings: folders and progress"), MemberDevice,
		photosOn(s, func(ctx context.Context, _ *empty) (*photoSettingsOutput, error) {
			u := fuser(principal(ctx))
			if err := s.photos.Open(ctx, u); err != nil {
				return nil, err
			}
			out := &photoSettingsOutput{}
			var err error
			if out.Body.Sources, err = s.photos.Sources(ctx, u); err != nil {
				return nil, err
			}
			out.Body.IndexProgress, err = s.photos.ProgressOf(ctx, u)
			return out, err
		}))
	register(s, op("photos-mount", http.MethodPut, "/photos/mounts", "Show an external or network mount in the timeline, or leave it out"), MemberDevice,
		photosOn(s, func(ctx context.Context, in *photoMountInput) (*empty, error) {
			return &empty{}, s.photos.Include(ctx, fuser(principal(ctx)), in.Body.Folder, in.Body.Shown)
		}))
	add := op("photos-source-add", http.MethodPost, "/photos/sources", "Show a folder in Photos")
	add.DefaultStatus = 201
	register(s, add, MemberDevice,
		photosOn(s, func(ctx context.Context, in *photoSourceInput) (*photoSourceOutput, error) {
			src, err := s.photos.AddSource(ctx, fuser(principal(ctx)), in.Body.Path)
			return &photoSourceOutput{Body: src}, err
		}))
	register(s, op("photos-source-remove", http.MethodDelete, "/photos/sources/{id}", "Stop showing a folder in Photos"), MemberDevice,
		photosOn(s, func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.photos.RemoveSource(ctx, fuser(principal(ctx)), in.ID)
		}))
	register(s, op("photos-source-rescan", http.MethodPost, "/photos/sources/{id}/rescan", "Read a folder again"), MemberDevice,
		photosOn(s, func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.photos.Rescan(ctx, fuser(principal(ctx)), in.ID)
		}))
}

// errPhotosOff answers every Photos operation when PHOTOS=off (the
// operations stay registered, so the API's document is the same).
var errPhotosOff = fault.New(404, "photos_off", "Photos is not on")

// photosOn refuses a Photos operation while the module is off.
func photosOn[I, O any](s *Server, fn func(context.Context, *I) (*O, error)) func(context.Context, *I) (*O, error) {
	return func(ctx context.Context, in *I) (*O, error) {
		if s.photos == nil {
			return nil, errPhotosOff
		}
		return fn(ctx, in)
	}
}

// picture writes a tier: cached for a year when the address carries its
// version, otherwise checked again each time.
func (s *Server) picture(pic photos.Picture, key string, err error) (*huma.StreamResponse, error) {
	if err != nil {
		if _, ok := fault.As(err); ok {
			return nil, err
		}
		// A format with no decoder, or a picture that could not be made:
		// the tile keeps its placeholder.
		s.log.Debug("photos: no picture", "err", err)
		return nil, fault.New(404, "no_picture", "No picture")
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		if pic.MatchesKey(key) {
			hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
		} else {
			hctx.SetHeader("Cache-Control", "private, no-cache")
		}
		hctx.SetHeader("Content-Type", pic.Type)
		hctx.SetHeader("Content-Length", strconv.Itoa(len(pic.Data)))
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(pic.Data)
	}}, nil
}
