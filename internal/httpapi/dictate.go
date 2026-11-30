package httpapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/dictate"
	"hearth/internal/fault"
)

type dictateSettingsOutput struct{ Body dictate.Dictation }

type dictatePersonalInput struct{ Body dictate.Choice }

type dictateAdminOutput struct{ Body dictate.AdminModel }

type dictateAdminInput struct {
	Body struct {
		Model string `json:"model" minLength:"1" maxLength:"200"`
	}
}

type dictateModelsOutput struct {
	Body struct {
		Models []string `json:"models"`
	}
}

type dictateResultOutput struct{ Body dictate.Transcript }

// audioBody is one piece of speech, read whole into memory (never to
// disk): at most dictate.MaxAudio, arriving within a minute.
type audioBody struct {
	data    []byte
	tooBig  bool
	readErr error
}

// audioReadTime is how long a piece may take to arrive: a second of
// speech is 32 KB, so even a slow phone sends one in a few seconds.
const audioReadTime = time.Minute

// Resolve reads the body, up to one byte past the limit to tell a piece
// that is too large.
func (b *audioBody) Resolve(ctx huma.Context) []error {
	_ = ctx.SetReadDeadline(time.Now().Add(audioReadTime))
	b.data, b.readErr = io.ReadAll(io.LimitReader(ctx.BodyReader(), dictate.MaxAudio+1))
	b.tooBig = len(b.data) > dictate.MaxAudio
	return nil
}

// registerDictate is Dictate, voice typing (internal/dictate): a person's
// model and language, the admins' model, and the transcription of one
// piece of speech.
func (s *Server) registerDictate() {
	tags := []string{"Dictate"}
	register(s, huma.Operation{OperationID: "me-dictate", Method: http.MethodGet, Path: "/me/dictate", Tags: tags,
		Summary: "Your Dictate settings, and whether Dictate is set up"}, Browser,
		func(ctx context.Context, _ *struct{}) (*dictateSettingsOutput, error) {
			out, err := s.dictate.For(ctx, principal(ctx).User.ID)
			return &dictateSettingsOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "me-dictate-set", Method: http.MethodPut, Path: "/me/dictate", Tags: tags,
		Summary: "Choose your speech model and language"}, Browser,
		func(ctx context.Context, in *dictatePersonalInput) (*dictateSettingsOutput, error) {
			out, err := s.dictate.SetPersonal(ctx, principal(ctx).User.ID, in.Body)
			return &dictateSettingsOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "dictate-models", Method: http.MethodGet, Path: "/dictate/models", Tags: tags,
		Summary: "The speech models LiteLLM offers"}, Browser,
		func(ctx context.Context, _ *struct{}) (*dictateModelsOutput, error) {
			models, err := s.dictate.Models(ctx)
			out := &dictateModelsOutput{}
			out.Body.Models = models
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-dictate", Method: http.MethodGet, Path: "/admin/dictate", Tags: tags,
		Summary: "The speech model everyone uses unless they chose another"}, Admin,
		func(ctx context.Context, _ *struct{}) (*dictateAdminOutput, error) {
			out, err := s.dictate.AdminSettings(ctx)
			return &dictateAdminOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "admin-dictate-set", Method: http.MethodPut, Path: "/admin/dictate", Tags: tags,
		Summary: "Change the default speech model"}, AdminFresh,
		func(ctx context.Context, in *dictateAdminInput) (*dictateAdminOutput, error) {
			out, err := s.dictate.SetAdmin(ctx, dictate.AdminModel{Model: in.Body.Model})
			return &dictateAdminOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "dictate-transcribe", Method: http.MethodPost, Path: "/dictate/transcribe", Tags: tags,
		Summary: "One piece of speech (16-bit WAV, up to 1 MB) as text, with the spoken commands applied. The audio is not kept."}, Browser,
		func(ctx context.Context, in *struct{ audioBody }) (*dictateResultOutput, error) {
			if in.readErr != nil {
				return nil, fault.New(400, "bad_upload", "The recording did not arrive whole")
			}
			if in.tooBig {
				return nil, fault.New(413, "too_large", "A piece of speech is at most 1 MB")
			}
			out, err := s.dictate.Transcribe(ctx, principal(ctx).User.ID, in.data)
			return &dictateResultOutput{Body: out}, err
		})
}
