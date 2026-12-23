package httpapi

// The Immich side of Photos (Maintainer, 2026-12-23): the timeline's opening
// answer, people, the searches Immich has on, one picture's details, a
// video with seeking, and Save to Files. The months, albums, search,
// pictures, originals, Favourite and Delete are the pickers' routes
// (immich.go).
//
// Everything is read when someone asks, with their own key; the one thing
// kept is a file a person saves, written to Files as them.

import (
	"context"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/files"
	"hearth/internal/immichlive"
)

type immichOpeningOutput struct {
	Body immichlive.ImmichOpening
}

type immichWaysOutput struct {
	Body immichlive.ImmichWays
}

type immichPeopleInput struct {
	Page int `query:"page" minimum:"1" default:"1"`
}

type immichPeopleOutput struct {
	Body immichlive.ImmichPeople
}

type ImmichPersonPath struct {
	Person string `path:"person" maxLength:"36"`
}

type immichPersonOutput struct {
	Body immichlive.ImmichPerson
}

type immichFaceInput struct {
	ImmichPersonPath
	V           string `query:"v" maxLength:"200" doc:"The person's version: with it the answer is cached for good"`
	IfNoneMatch string `header:"If-None-Match"`
}

type immichCoverInput struct {
	Album string `path:"album" maxLength:"36"`
	Cover string `query:"cover" maxLength:"36" required:"true" doc:"The album's cover, as the list of albums has it"`
	V     string `query:"v" maxLength:"200" doc:"The album's version"`
}

type immichDetailsOutput struct {
	Body immichlive.ImmichDetails
}

type immichVideoInput struct {
	ImmichAssetPath
	Range   string `header:"Range"`
	IfRange string `header:"If-Range"`
}

type immichSaveInput struct {
	ImmichAssetPath
	Body struct {
		Folder string `json:"folder" minLength:"1" maxLength:"4096"`
	}
}

func (s *Server) registerImmichPhotos(op func(id, method, p, summary string) huma.Operation,
	conn func(context.Context) (*immichlive.Conn, error), valid func(string) error) {
	register(s, op("immich-timeline", http.MethodGet, "/immich/timeline", "A view's months and its first screen of photos"), MemberDevice,
		func(ctx context.Context, in *ImmichViewQuery) (*immichOpeningOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			o, err := c.Open(ctx, f)
			return &immichOpeningOutput{Body: o}, immichErr(err)
		})
	register(s, op("immich-ways", http.MethodGet, "/immich/ways", "The searches this Immich has on"), MemberDevice,
		func(ctx context.Context, _ *empty) (*immichWaysOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			w, err := c.Ways(ctx)
			return &immichWaysOutput{Body: w}, immichErr(err)
		})
	register(s, op("immich-people", http.MethodGet, "/immich/people", "The people Immich knows"), MemberDevice,
		func(ctx context.Context, in *immichPeopleInput) (*immichPeopleOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			p, err := c.People(ctx, in.Page)
			return &immichPeopleOutput{Body: p}, immichErr(err)
		})
	register(s, op("immich-person", http.MethodGet, "/immich/people/{person}", "One person"), MemberDevice,
		func(ctx context.Context, in *ImmichPersonPath) (*immichPersonOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if err := valid(in.Person); err != nil {
				return nil, err
			}
			p, err := c.PersonOf(ctx, in.Person)
			return &immichPersonOutput{Body: p}, immichErr(err)
		})
	face := op("immich-face", http.MethodGet, "/immich/people/{person}/picture", "A person's picture, cached")
	face.Responses = map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/jpeg": {}}},
		"304": {Description: "Not modified"}}
	register(s, face, MemberDevice,
		func(ctx context.Context, in *immichFaceInput) (*huma.StreamResponse, error) {
			if err := valid(in.Person); err != nil {
				return nil, err
			}
			return s.immichPicture(ctx, in.Person, immichlive.FaceSize, in.V, in.IfNoneMatch)
		})
	cover := op("immich-cover", http.MethodGet, "/immich/albums/{album}/cover", "An album's cover, never a picture that is archived")
	cover.Responses = map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/webp": {}, "image/jpeg": {}}}}
	register(s, cover, MemberDevice,
		func(ctx context.Context, in *immichCoverInput) (*huma.StreamResponse, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			for _, id := range []string{in.Album, in.Cover} {
				if err := valid(id); err != nil {
					return nil, err
				}
			}
			id, hash, err := c.CoverOf(ctx, in.Album, in.Cover)
			if err != nil {
				return nil, immichErr(err)
			}
			p, err := s.immich.PictureOf(ctx, principal(ctx).User.ID, id, "thumbnail", hash)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				// An hour, not for good: the picture may be archived without
				// the album's version changing.
				hctx.SetHeader("Cache-Control", "private, max-age=3600")
				hctx.SetHeader("Content-Type", p.Mime)
				hctx.SetHeader("Content-Length", strconv.Itoa(len(p.Data)))
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(p.Data)
			}}, nil
		})
	register(s, op("immich-asset", http.MethodGet, "/immich/assets/{asset}", "One photo's details"), MemberDevice,
		func(ctx context.Context, in *ImmichAssetPath) (*immichDetailsOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if err := valid(in.Asset); err != nil {
				return nil, err
			}
			d, err := c.DetailsOf(ctx, in.Asset)
			return &immichDetailsOutput{Body: d}, immichErr(err)
		})
	video := op("immich-video", http.MethodGet, "/immich/assets/{asset}/video", "A video, whole or a range of it")
	register(s, withBytes("The video, as Immich has it", []string{"video/*"}, video), MemberDevice,
		func(ctx context.Context, in *immichVideoInput) (*huma.StreamResponse, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if err := valid(in.Asset); err != nil {
				return nil, err
			}
			res, err := c.Video(ctx, in.Asset, in.Range, in.IfRange)
			if err != nil {
				return nil, immichErr(err)
			}
			return immichBytes(res), nil
		})
	register(s, op("immich-save", http.MethodPost, "/immich/assets/{asset}/save", "Save a photo's original to a folder in Files"), Member,
		func(ctx context.Context, in *immichSaveInput) (*itemOutput, error) {
			c, err := conn(ctx)
			if err != nil {
				return nil, err
			}
			if err := valid(in.Asset); err != nil {
				return nil, err
			}
			u := fuser(principal(ctx))
			n, err := s.saveFromImmich(ctx, u, c, in.Asset, in.Body.Folder)
			if err != nil {
				return nil, err
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})
}

// saveFromImmich writes an asset's original into folder as the person,
// under its own name (or a free one), dated when it was taken.
func (s *Server) saveFromImmich(ctx context.Context, u files.User, c *immichlive.Conn, id, folder string) (files.Node, error) {
	d, err := c.DetailsOf(ctx, id)
	if err != nil {
		return files.Node{}, immichErr(err)
	}
	// Asked first, so a full home refuses before a long video travels.
	room, err := s.files.RoomIn(ctx, u, folder)
	if err != nil {
		return files.Node{}, err
	}
	if room >= 0 && d.Size > room {
		return files.Node{}, files.ErrQuota
	}
	name, err := s.files.FreeName(ctx, u, folder, immichCleanName(d.Name, id))
	if err != nil {
		return files.Node{}, err
	}
	res, err := c.Original(ctx, id)
	if err != nil {
		return files.Node{}, immichErr(err)
	}
	defer res.Body.Close()
	// Never over a file that took the name meanwhile.
	n, _, err := s.files.Write(ctx, u, path.Join(folder, name), res.Body, res.ContentLength, files.WriteOptions{MTime: d.Taken, IfNoneMatch: "*"})
	return n, err
}

// immichCleanName is an asset's name as a file's: no folders, no control
// characters, not too long, never empty.
func immichCleanName(name, id string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == '/' || r == '\\' || r == 127 {
			return '_'
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." {
		return id
	}
	if ext := path.Ext(name); len(name) > 200 && len(ext) <= 20 {
		return strings.ToValidUTF8(name[:200-len(ext)], "") + ext
	}
	return name
}

// immichFileName is the name in Immich's own Content-Disposition.
func immichFileName(disposition, id string) string {
	_, p, err := mime.ParseMediaType(disposition)
	if err != nil {
		return id
	}
	return immichCleanName(p["filename"], id)
}

// immichBytes streams a file's answer from Immich, whole or a range. The
// bytes are someone's: kept by their browser only, and never run as a page
// of this site, whatever type Immich gives them.
func immichBytes(res *http.Response) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		defer res.Body.Close()
		for _, h := range []string{"Content-Type", "Content-Length", "Content-Disposition", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
			if v := res.Header.Get(h); v != "" {
				hctx.SetHeader(h, v)
			}
		}
		hctx.SetHeader("Cache-Control", "private, max-age=3600")
		hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
		status := http.StatusOK
		if res.StatusCode == http.StatusPartialContent {
			status = http.StatusPartialContent
		}
		hctx.SetStatus(status)
		// Cut short by Immich: the connection ends as an error, so nothing
		// takes half a file for the whole.
		if _, err := io.Copy(hctx.BodyWriter(), res.Body); err != nil {
			panic(http.ErrAbortHandler)
		}
	}}
}
