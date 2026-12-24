package httpapi

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/extract"
	"hearth/internal/fault"
	"hearth/internal/readaudit"
)

// The words of an office document, for the viewer of a server without
// Office (or a person who may not use it): the document cannot be drawn
// there, but it can be read.

// fileTextMax is the largest document read for this: it is held in
// memory while its text is taken out.
const fileTextMax = 20 << 20

var (
	officeText = regexp.MustCompile(`(?i)\.(doc[xm]|dotx|xls[xm]|ppt[xm]|od[tsp]|ott)$`)
	errNoText  = fault.New(404, "no_text", "No text can be shown for this file")
	// textReaders bounds the documents in memory at once.
	textReaders = make(chan struct{}, 2)
)

type fileTextOutput struct {
	Body struct {
		Text string `json:"text"`
	}
}

func (s *Server) registerFileText() {
	register(s, huma.Operation{OperationID: "files-text", Method: http.MethodGet, Path: "/files/text", Tags: []string{"files"},
		Summary: "The text of an office document (Word, Excel, PowerPoint, OpenDocument), without its layout"}, Browser,
		func(ctx context.Context, in *pathQuery) (*fileTextOutput, error) {
			u := fuser(principal(ctx))
			n, err := s.files.Stat(ctx, u, in.Path)
			if err != nil {
				return nil, err
			}
			// A viewer whose copies are marked gets marked copies only.
			if n.IsDir || n.Size > fileTextMax || !officeText.MatchString(n.Name) || markOfViewer(principal(ctx), n, time.Now()) != nil || s.files.EndToEnd(ctx, u, in.Path) {
				return nil, errNoText
			}
			select {
			case textReaders <- struct{}{}:
				defer func() { <-textReaders }()
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			r, n, _, err := s.openFileBytes(ctx, u, in.Path, bytesAsked{expectedFileID: n.ID, expectedETag: n.ETag})
			if err != nil {
				return nil, err
			}
			defer r.Close()
			data, err := io.ReadAll(io.LimitReader(r, fileTextMax))
			if err != nil {
				return nil, err
			}
			out := &fileTextOutput{}
			if out.Body.Text, err = extract.New(nil).Text(ctx, n.Name, n.Mime, data); err != nil || out.Body.Text == "" {
				return nil, errNoText
			}
			s.reads.File(ctx, u.ID, n.ID, n.Name, readaudit.Opened)
			return out, nil
		})
}
