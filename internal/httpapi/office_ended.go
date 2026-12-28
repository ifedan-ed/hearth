package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// officeEndedInput names a link's visitor, as they opened its document.
type officeEndedInput struct {
	tokenParam
	linkAuth
	Visitor string `query:"visitor" minLength:"8" maxLength:"64"`
}

// registerOfficeEnded is the stream a link's visitor holds while they have
// its document open: the one word that the link was deleted or no longer
// lets them change it (internal/office ended.go). A signed-in person hears
// it on their own stream (/events).
func (s *Server) registerOfficeEnded() {
	register(s, huma.Operation{OperationID: "public-office-ended", Method: http.MethodGet, Path: "/public/{token}/office/ended", Tags: []string{"Office"},
		Summary: "Hear that a link's document may no longer be open, or no longer be changed (server-sent events)",
		Responses: map[string]*huma.Response{"200": {Description: "text/event-stream: files.ended, its data {file, view}; and ping",
			Content: map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: huma.TypeString}}}}}}, Public,
		func(ctx context.Context, in *officeEndedInput) (*huma.StreamResponse, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			sub, stop := s.office.VisitorEnded(l.Share.ID, in.Visitor)
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer stop()
				w, rc := beginEvents(hctx)
				tick := time.NewTicker(pingEvery)
				defer tick.Stop()
				line := "retry: 3000\n\n"
				for {
					if _, err := fmt.Fprint(w, line); err != nil || rc.Flush() != nil {
						return
					}
					select {
					case <-hctx.Context().Done():
						return
					case ev, ok := <-sub.C:
						if !ok {
							return
						}
						line = fmt.Sprintf("event: %s\ndata: %s\n\n", ev.Type, ev.Data)
					case <-tick.C:
						line = "event: ping\ndata: {}\n\n"
					}
				}
			}}, nil
		})
}
