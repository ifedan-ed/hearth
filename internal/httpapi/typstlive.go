package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/typstlive"
)

// Co-editing of Typst documents (internal/typstlive): an editor joins a
// file's live session, sends its changes against a version, fetches the
// changes it missed, says where its caret is, and leaves. Browser access,
// as the person, with Files' own rights on the file (reading joins,
// changing needs the right to change it).

type liveJoinIn struct {
	File int64 `path:"file" doc:"The .typ file's id"`
	Body struct {
		ClientID string `json:"clientId" minLength:"1" maxLength:"64" doc:"This editor's own id (one per open editor)"`
	}
}

type liveSessionOut struct{ Body typstlive.Session }

type livePushIn struct {
	File int64 `path:"file" doc:"The .typ file's id"`
	Body struct {
		ClientID string             `json:"clientId" minLength:"1" maxLength:"64" doc:"This editor's own id (one per open editor)"`
		Epoch    string             `json:"epoch"`
		Version  int64              `json:"version" doc:"The version the changes were made against"`
		Changes  []typstlive.Change `json:"changes" maxItems:"1000" doc:"CodeMirror ChangeSets as JSON, in order"`
	}
}

type livePushOut struct {
	Body struct {
		Version int64 `json:"version"`
	}
}

type liveUpdatesIn struct {
	File  int64  `path:"file" doc:"The .typ file's id"`
	Epoch string `query:"epoch"`
	After int64  `query:"after"`
}

type liveUpdatesOut struct {
	Body struct {
		Updates []typstlive.Update `json:"updates"`
	}
}

type liveRejoinIn struct {
	File int64 `path:"file" doc:"The .typ file's id"`
	Body struct {
		ClientID string `json:"clientId" minLength:"1" maxLength:"64" doc:"This editor's own id (one per open editor)"`
		Base     string `json:"base" doc:"The text this editor last had from the server"`
		Text     string `json:"text" doc:"Its text now"`
	}
}

type livePresenceIn struct {
	File int64 `path:"file" doc:"The .typ file's id"`
	Body struct {
		ClientID string               `json:"clientId" minLength:"1" maxLength:"64" doc:"This editor's own id (one per open editor)"`
		Version  int64                `json:"version"`
		Sel      *typstlive.Selection `json:"sel,omitempty"`
	}
}

type liveEditorsOut struct {
	Body struct {
		Editors []typstlive.Editor `json:"editors"`
	}
}

// registerTypstLive registers the operations.
func (s *Server) registerTypstLive() {
	tags := []string{"Documents"}
	name := func(p *Principal) string {
		if p.User.DisplayName != "" {
			return p.User.DisplayName
		}
		return p.User.Username
	}
	register(s, huma.Operation{OperationID: "typst-live-join", Method: http.MethodPost, Path: "/typst/live/{file}/join", Tags: tags,
		Summary: "Open a Typst document's live session (started from the file when none is open)"}, Browser,
		func(ctx context.Context, in *liveJoinIn) (*liveSessionOut, error) {
			p := principal(ctx)
			sess, err := s.typstlive.Join(ctx, fuser(p), name(p), sessionOf(p), in.Body.ClientID, in.File)
			return &liveSessionOut{Body: sess}, err
		})
	register(s, huma.Operation{OperationID: "typst-live-push", Method: http.MethodPost, Path: "/typst/live/{file}/push", Tags: tags,
		Summary: "Send changes made against a version (409 live_behind: fetch, rebase, send again)", MaxBodyBytes: typstlive.MaxText}, Browser,
		func(ctx context.Context, in *livePushIn) (*livePushOut, error) {
			p := principal(ctx)
			v, err := s.typstlive.Push(ctx, fuser(p), sessionOf(p), in.Body.ClientID, in.File, in.Body.Epoch, in.Body.Version, in.Body.Changes)
			out := &livePushOut{}
			out.Body.Version = v
			return out, err
		})
	register(s, huma.Operation{OperationID: "typst-live-updates", Method: http.MethodGet, Path: "/typst/live/{file}/updates", Tags: tags,
		Summary: "The changes after a version"}, Browser,
		func(ctx context.Context, in *liveUpdatesIn) (*liveUpdatesOut, error) {
			us, err := s.typstlive.Pull(ctx, fuser(principal(ctx)), in.File, in.Epoch, in.After)
			out := &liveUpdatesOut{}
			out.Body.Updates = us
			if out.Body.Updates == nil {
				out.Body.Updates = []typstlive.Update{}
			}
			return out, err
		})
	register(s, huma.Operation{OperationID: "typst-live-rejoin", Method: http.MethodPost, Path: "/typst/live/{file}/rejoin", Tags: tags,
		// Two texts, with room for JSON's escapes.
		Summary: "Merge the text of an editor whose session ended into the document, and open the session again", MaxBodyBytes: 3 * typstlive.MaxText}, Browser,
		func(ctx context.Context, in *liveRejoinIn) (*liveSessionOut, error) {
			p := principal(ctx)
			sess, err := s.typstlive.Rejoin(ctx, fuser(p), name(p), sessionOf(p), in.Body.ClientID, in.File, in.Body.Base, in.Body.Text)
			return &liveSessionOut{Body: sess}, err
		})
	register(s, huma.Operation{OperationID: "typst-live-presence", Method: http.MethodPost, Path: "/typst/live/{file}/presence", Tags: tags,
		Summary: "Say where this editor's caret is (or that it is still there); who else is"}, Browser,
		func(ctx context.Context, in *livePresenceIn) (*liveEditorsOut, error) {
			p := principal(ctx)
			eds, err := s.typstlive.Presence(ctx, fuser(p), name(p), sessionOf(p), in.Body.ClientID, in.File, in.Body.Version, in.Body.Sel)
			out := &liveEditorsOut{}
			out.Body.Editors = eds
			return out, err
		})
	register(s, huma.Operation{OperationID: "typst-live-leave", Method: http.MethodPost, Path: "/typst/live/{file}/leave", Tags: tags,
		Summary: "Close this editor (the file is written when the last one leaves)", DefaultStatus: http.StatusNoContent}, Browser,
		func(ctx context.Context, in *liveJoinIn) (*struct{}, error) {
			return nil, s.typstlive.Leave(ctx, fuser(principal(ctx)), in.Body.ClientID, in.File)
		})
}
