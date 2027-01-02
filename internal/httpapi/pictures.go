package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/pictures"
)

// Files' picture tools (internal/pictures): a picture's details, edits
// saved as a version or a copy, the place removed, SVG cleaned and
// exported, batch actions. Every operation names the file by id and acts
// as the signed-in person; Browser access (the web app, never an app
// password).

type pictureIDPath struct {
	FileID int64 `path:"id" doc:"The picture's file id"`
}

type pictureInfoOutput struct{ Body imageops.PictureInfo }

type pictureEditInput struct {
	FileID int64 `path:"id" doc:"The picture's file id"`
	Body   struct {
		ETag   string          `json:"etag,omitempty" maxLength:"200" doc:"The version the editor opened (required for a new version)"`
		Recipe imageops.Recipe `json:"recipe"`
		Save   pictures.Save   `json:"save"`
	}
}

type pictureEstimateInput struct {
	FileID int64 `path:"id" doc:"The picture's file id"`
	Body   struct {
		Recipe imageops.Recipe `json:"recipe"`
	}
}

type pictureEstimateOutput struct{ Body pictures.Estimate }

type pictureStripInput struct {
	FileID int64 `path:"id" doc:"The picture's file id"`
	Body   struct {
		ETag string `json:"etag" maxLength:"200"`
		What string `json:"what" enum:"location,all"`
	}
}

type pictureNodeOutput struct{ Body FileItem }

type svgTextInput struct {
	Body struct {
		Text string `json:"text" maxLength:"16777216"`
	}
}

type svgCleanOutput struct {
	Body struct {
		SVG     string   `json:"svg" doc:"The sanitised SVG"`
		Removed []string `json:"removed"`
		Count   int      `json:"count"`
	}
}

type svgCleanFileInput struct {
	FileID int64 `path:"id" doc:"The SVG's file id"`
	Body   struct {
		ETag string `json:"etag" maxLength:"200"`
	}
}

type svgCleanFileOutput struct {
	Body struct {
		File    FileItem `json:"file"`
		Removed []string `json:"removed"`
		Count   int      `json:"count"`
	}
}

type svgExportInput struct {
	FileID int64 `path:"id" doc:"The SVG's file id"`
	Body   struct {
		Width  int    `json:"width" minimum:"1" maximum:"16384"`
		Format string `json:"format" enum:"png,jpeg,webp,avif"`
	}
}

type batchInput struct{ Body pictures.BatchRequest }

type batchOutput struct{ Body pictures.BatchState }

type batchIDPath struct {
	ID string `path:"bid" maxLength:"64"`
}

// registerPictures registers the picture tools' operations.
func (s *Server) registerPictures() {
	tags := []string{"Pictures"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	// Drawings on a picture are SVG of up to 4 MB inside the edit, and the
	// code view sends a whole SVG (16 MB); both grow by JSON's escapes.
	large := func(o huma.Operation, limit int64) huma.Operation { o.MaxBodyBytes = limit; return o }
	const drawnBody, svgBody = 6 << 20, 20 << 20
	p := s.pictures
	me := func(ctx context.Context) files.User { return fuser(principal(ctx)) }

	register(s, op("picture-info", http.MethodGet, "/pictures/{id}", "A picture's size, format and details (camera, date, place)"), Browser,
		func(ctx context.Context, in *pictureIDPath) (*pictureInfoOutput, error) {
			info, err := p.Info(ctx, me(ctx), in.FileID)
			return &pictureInfoOutput{Body: info}, err
		})
	register(s, large(op("picture-edit", http.MethodPost, "/pictures/{id}/edit", "Apply an edit and save it as a new version or a copy"), drawnBody), Browser,
		func(ctx context.Context, in *pictureEditInput) (*pictureNodeOutput, error) {
			n, err := p.Edit(ctx, me(ctx), in.FileID, in.Body.ETag, in.Body.Recipe, in.Body.Save)
			return s.pictureNode(ctx, n, err)
		})
	register(s, large(op("picture-estimate", http.MethodPost, "/pictures/{id}/estimate", "The size an edit's result would have"), drawnBody), Browser,
		func(ctx context.Context, in *pictureEstimateInput) (*pictureEstimateOutput, error) {
			e, err := p.Estimate(ctx, me(ctx), in.FileID, in.Body.Recipe)
			return &pictureEstimateOutput{Body: e}, err
		})
	register(s, op("picture-strip", http.MethodPost, "/pictures/{id}/strip", "Remove the place, or every detail, as a new version (the pixels stay)"), Browser,
		func(ctx context.Context, in *pictureStripInput) (*pictureNodeOutput, error) {
			n, err := p.Strip(ctx, me(ctx), in.FileID, in.Body.ETag, in.Body.What)
			return s.pictureNode(ctx, n, err)
		})
	register(s, large(op("svg-clean-text", http.MethodPost, "/pictures/svg/clean", "Sanitise SVG text (the code view's preview)"), svgBody), Browser,
		func(ctx context.Context, in *svgTextInput) (*svgCleanOutput, error) {
			clean, rep, err := pictures.CleanSVGText(in.Body.Text)
			out := &svgCleanOutput{}
			out.Body.SVG, out.Body.Removed, out.Body.Count = string(clean), rep.Removed, rep.Count
			if out.Body.Removed == nil {
				out.Body.Removed = []string{}
			}
			return out, err
		})
	register(s, op("svg-clean-file", http.MethodPost, "/pictures/{id}/svg/clean", "Save an SVG's sanitised form as a new version"), Browser,
		func(ctx context.Context, in *svgCleanFileInput) (*svgCleanFileOutput, error) {
			n, rep, err := p.CleanSVG(ctx, me(ctx), in.FileID, in.Body.ETag)
			if err != nil {
				return nil, err
			}
			out := &svgCleanFileOutput{}
			out.Body.Removed, out.Body.Count = rep.Removed, rep.Count
			if out.Body.Removed == nil {
				out.Body.Removed = []string{}
			}
			out.Body.File, err = s.item(ctx, me(ctx), n)
			return out, err
		})
	register(s, op("svg-export", http.MethodPost, "/pictures/{id}/svg/export", "Draw an SVG at a width and save it beside the file"), Browser,
		func(ctx context.Context, in *svgExportInput) (*pictureNodeOutput, error) {
			n, err := p.ExportSVG(ctx, me(ctx), in.FileID, in.Body.Width, in.Body.Format)
			return s.pictureNode(ctx, n, err)
		})
	register(s, large(op("picture-batch", http.MethodPost, "/pictures/batch", "Start a batch action on a selection of pictures"), drawnBody), Browser,
		func(ctx context.Context, in *batchInput) (*batchOutput, error) {
			st, err := p.StartBatch(ctx, me(ctx), in.Body)
			return &batchOutput{Body: st}, err
		})
	register(s, op("picture-batch-state", http.MethodGet, "/pictures/batch/{bid}", "A batch's progress"), Browser,
		func(ctx context.Context, in *batchIDPath) (*batchOutput, error) {
			st, err := p.Batch(ctx, me(ctx), in.ID)
			return &batchOutput{Body: st}, err
		})
}

// pictureNode answers with the file a tool wrote, as Files shows it.
func (s *Server) pictureNode(ctx context.Context, n files.Node, err error) (*pictureNodeOutput, error) {
	if err != nil {
		return nil, err
	}
	it, err := s.item(ctx, fuser(principal(ctx)), n)
	return &pictureNodeOutput{Body: it}, err
}
