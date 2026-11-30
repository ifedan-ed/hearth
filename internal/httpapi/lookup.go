package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/dict"
	"hearth/internal/fault"
	"hearth/internal/translate"
)

// The reader's Look up (internal/dict, internal/translate): a selected
// word's definitions and its words in another language from the
// dictionaries on this server, and a phrase translated by LibreTranslate,
// streamed sentence by sentence. Nothing is kept or logged: the words a
// person looks up are what they read.

type lookupInput struct {
	Q    string `query:"q" minLength:"1" maxLength:"200" doc:"The selected words"`
	From string `query:"from" enum:"en,es,fr" doc:"Their language when known (a book says); left out: English, or Spanish or French into English"`
	To   string `query:"to" required:"true" enum:"en,es,fr" doc:"The language to give words in"`
}

type lookupOutput struct {
	// No-store: what a person looks up is theirs, never in a shared cache.
	CacheControl string `header:"Cache-Control"`
	Body         dict.WordLookup
}

type translateInput struct {
	Body struct {
		Text string `json:"text" minLength:"1" maxLength:"20000" doc:"What to translate, at most 5000 characters"`
		From string `json:"from,omitempty" enum:"en,es,fr" doc:"Its language when known; left out, the server tells"`
		To   string `json:"to" enum:"en,es,fr"`
	}
}

// translateLine is one line of the stream: a piece of the translation,
// or at the end done, or an error that cut it short.
type translateLine struct {
	Text  string     `json:"text,omitempty"`
	Done  bool       `json:"done,omitempty"`
	Error *lineError `json:"error,omitempty"`
}

// lineError is a refusal once the stream has begun, in the shape of the
// API's other errors' code and message.
type lineError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// asLine is err as the stream says it: a refusal as it is, anything else
// as the server not answering.
func asLine(err error) *lineError {
	f, ok := fault.As(err)
	if !ok {
		f = translate.ErrUnavailable
	}
	return &lineError{Code: f.Code, Message: f.Message}
}

type lookupStateOutput struct {
	Body struct {
		// Sources are the dictionaries imported (`hearth dict import`).
		Sources []dict.Dictionary `json:"sources"`
		// Translate is whether phrases are translated: "off" (no
		// LIBRETRANSLATE_URL), "ok", or what is wrong.
		Translate string `json:"translate"`
	}
}

func (s *Server) registerLookup() {
	tags := []string{"reader"}
	register(s, huma.Operation{OperationID: "reader-lookup", Method: http.MethodGet, Path: "/reader/lookup", Tags: tags,
		Summary: "A word's definitions and its words in another language, from the dictionaries on this server"}, Browser,
		func(ctx context.Context, in *lookupInput) (*lookupOutput, error) {
			r, err := s.dict.Lookup(ctx, in.Q, in.From, in.To)
			return &lookupOutput{CacheControl: "no-store", Body: r}, err
		})

	register(s, huma.Operation{OperationID: "reader-translate", Method: http.MethodPost, Path: "/reader/translate", Tags: tags,
		Summary: "Words translated by the translation server, streamed as JSON lines, a sentence or a batch at a time. Nothing is kept.",
		Responses: map[string]*huma.Response{"200": {Description: "One JSON object a line: {text}, then {done} or {error}",
			Content: map[string]*huma.MediaType{"application/x-ndjson": {}}}}}, Browser,
		func(ctx context.Context, in *translateInput) (*huma.StreamResponse, error) {
			// The first sentence before anything is sent: a refusal is
			// then an ordinary error with its status.
			st, err := s.lt.Start(ctx, in.Body.Text, in.Body.From, in.Body.To)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/x-ndjson")
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetStatus(http.StatusOK)
				w := hctx.BodyWriter()
				f, _ := w.(http.Flusher)
				enc := json.NewEncoder(w)
				// Read by script only, never as HTML: < and & stay as
				// they are.
				enc.SetEscapeHTML(false)
				line := func(l translateLine) error {
					if err := enc.Encode(l); err != nil {
						return err
					}
					if f != nil {
						f.Flush()
					}
					return nil
				}
				for _, p := range st.First {
					if line(translateLine{Text: p.Text}) != nil {
						return
					}
				}
				err := st.Rest(hctx.Context(), func(p translate.Piece) error { return line(translateLine{Text: p.Text}) })
				switch {
				case err == nil:
					_ = line(translateLine{Done: true})
				case hctx.Context().Err() == nil:
					_ = line(translateLine{Error: asLine(err)})
				}
			}}, nil
		})

	register(s, huma.Operation{OperationID: "reader-lookup-state", Method: http.MethodGet, Path: "/reader/lookup/state", Tags: tags,
		Summary: "Look up's dictionaries and whether the translation server answers"}, Admin,
		func(ctx context.Context, _ *struct{}) (*lookupStateOutput, error) {
			out := &lookupStateOutput{}
			srcs, err := s.dict.Sources(ctx)
			if err != nil {
				return nil, err
			}
			out.Body.Sources = srcs
			switch err := s.lt.Check(ctx); {
			case s.lt == nil:
				out.Body.Translate = "off"
			case err != nil:
				out.Body.Translate = asLine(err).Message
			default:
				out.Body.Translate = "ok"
			}
			return out, nil
		})
}
