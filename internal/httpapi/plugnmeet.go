package httpapi

import (
	"context"
	"mime"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/fault"
)

// plugNmeetHookInput keeps the exact bytes covered by the signed digest.
type plugNmeetHookInput struct {
	RawBody []byte `contentType:"application/webhook+json"`
	headers http.Header
}

// Resolve retains all values of both signature headers. Reading only
// the first value would conceal conflicting duplicate headers.
func (in *plugNmeetHookInput) Resolve(ctx huma.Context) []error {
	req, _ := humago.Unwrap(ctx)
	in.headers = req.Header
	return nil
}

// registerPlugNmeet takes notifications from the configured provider.
// Both JSON media types occur in deployed webhook protocol versions.
func (s *Server) registerPlugNmeet() {
	register(s, huma.Operation{
		OperationID: "plugnmeet-hook", Method: http.MethodPost, Path: "/meetings/plugnmeet/hook",
		Tags: []string{"Meetings"}, Summary: "Accept a signed plugNmeet session notification",
		MaxBodyBytes: 1 << 20,
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{
			// Huma treats a schema on application/json as a decoded Body,
			// even with a RawBody field. The connector must check the
			// signature against the exact bytes before decoding any JSON.
			"application/json": {},
		}},
	}, Access{name: "plugnmeet-hook", level: levelPlugNmeet},
		func(ctx context.Context, in *plugNmeetHookInput) (*empty, error) {
			kind, _, err := mime.ParseMediaType(in.headers.Get("Content-Type"))
			if err != nil || (kind != "application/json" && kind != "application/webhook+json") {
				return nil, fault.New(http.StatusUnsupportedMediaType, "plugnmeet_content_type", "Send JSON")
			}
			return nil, s.plugnmeet.Notify(ctx, in.headers, in.RawBody)
		})
}
