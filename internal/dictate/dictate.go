// Package dictate is Dictate, voice typing: the web app records speech,
// cuts it into short pieces at pauses and sends each here; this package
// passes it to a speech model through LiteLLM's /audio/transcriptions
// (never straight to a provider), turns the spoken commands into
// punctuation and line breaks, and returns the text. Any text field can
// use it (web/src/ui/dictate).
//
// Audio is never stored: each piece lives in one request's memory and is
// dropped when the model has answered.
//
// The model is one admin setting (dictate_settings, migration 00020); a
// person may choose another, and their spoken language (user_dictate).
// The models offered are those LiteLLM lists with mode
// audio_transcription.
package dictate

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// MaxAudio is the largest piece accepted: 16 kHz 16-bit mono WAV, as the
// web app sends, is 32 KB a second, and it cuts pieces at 15 seconds
// (web/src/ui/dictate/vad.ts), so this leaves room and refuses anything
// that is not dictation.
const MaxAudio = 1 << 20

// Instance means "the admins' model" in a person's model choice.
const Instance = "instance"

// Language is a language people may dictate in.
type Language struct {
	Code string `json:"code" doc:"ISO 639-1"`
	Name string `json:"name"`
}

// Languages are the spoken languages offered, by ISO 639-1 code as
// /audio/transcriptions takes them. Every model listed understands
// English; the others depend on the model (the medical one is English
// only), and a model that refuses one says so in its error.
var Languages = []Language{
	{"en", "English"}, {"fr", "French"}, {"de", "German"}, {"es", "Spanish"}, {"pt", "Portuguese"},
	{"it", "Italian"}, {"nl", "Dutch"}, {"ar", "Arabic"}, {"zh", "Chinese"}, {"hi", "Hindi"},
	{"yo", "Yoruba"}, {"ha", "Hausa"},
}

// Dictation is what a person's Dictate uses and may choose from.
type Dictation struct {
	// Enabled: a model proxy is set up. Without it the microphone is not
	// shown.
	Enabled bool `json:"enabled"`
	// Model is their choice: "instance" (the admins') or a model name.
	Model string `json:"model"`
	// DefaultModel is the admins' model.
	DefaultModel string `json:"defaultModel"`
	// Language is the spoken language's code.
	Language  string     `json:"language"`
	Languages []Language `json:"languages"`
}

// Choice is what a person may change.
type Choice struct {
	Model    string `json:"model" minLength:"1" maxLength:"200" doc:"instance (the admins' model) or a model name"`
	Language string `json:"language" minLength:"2" maxLength:"8"`
}

// AdminModel is the admins' setting.
type AdminModel struct {
	Model string `json:"model" minLength:"1" maxLength:"200"`
	// Models are the speech models LiteLLM offers (read only).
	Models []string `json:"models" readOnly:"true"`
}

// Transcript is one piece of speech as text.
type Transcript struct {
	// Text is the words with the spoken commands applied ("\n" for a new
	// line, "\n\n" for a new paragraph).
	Text string `json:"text"`
	// ModelMs is how long the model took, in milliseconds.
	ModelMs int64 `json:"modelMs"`
}

// Service is Dictate on the server.
type Service struct {
	q   *store.Queries
	llm *litellm // nil: no model proxy, Dictate is off
	log *slog.Logger
	// slots bounds the pieces in flight across everyone, so many people
	// talking at once queue here rather than flood LiteLLM.
	slots chan struct{}
}

// New builds the service. An empty liteLLMURL turns Dictate off: it says
// so rather than guessing another way to reach a model.
func New(pool *pgxpool.Pool, liteLLMURL, liteLLMKey string, log *slog.Logger) *Service {
	s := &Service{q: store.New(pool), log: log, slots: make(chan struct{}, 16)}
	if liteLLMURL != "" {
		s.llm = newLiteLLM(liteLLMURL, liteLLMKey)
	}
	return s
}

// Enabled says whether a model proxy is set up.
func (s *Service) Enabled() bool { return s.llm != nil }

var (
	errOff      = fault.New(503, "dictate_off", "Dictate is not set up on this server")
	errModel    = fault.Invalid("bad_model", "That speech model is not offered")
	errLanguage = fault.Invalid("bad_language", "That language is not offered")
	errAudio    = fault.Invalid("bad_audio", "The recording is not 16-bit WAV of up to 1 MB")
	errModels   = fault.New(502, "models_unreachable", "The list of speech models could not be fetched")
)

// defaultModel is the admins' model.
func (s *Service) defaultModel(ctx context.Context) (string, error) {
	row, err := s.q.GetDictateSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		// The migration writes the row; put it back if it went.
		if err := s.q.EnsureDictateSettings(ctx); err != nil {
			return "", err
		}
		row, err = s.q.GetDictateSettings(ctx)
	}
	return row.Model, err
}

// personal is a person's choices; no row means the admins' model and
// English, as the table's defaults say.
func (s *Service) personal(ctx context.Context, userID int64) (Choice, error) {
	row, err := s.q.GetUserDictate(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Choice{Model: Instance, Language: "en"}, nil
	}
	return Choice{Model: row.Model, Language: row.Language}, err
}

// models is LiteLLM's list of speech models, or a refusal saying it could
// not be had.
func (s *Service) models(ctx context.Context) ([]string, error) {
	if s.llm == nil {
		return nil, errOff
	}
	m, err := s.llm.Models(ctx)
	if err != nil {
		s.log.Warn("dictate: speech models", "err", err)
		return nil, errModels
	}
	return m, nil
}

// Models are the speech models LiteLLM offers, for the settings screens.
// They are apart from For, so the microphone works while the list cannot
// be had.
func (s *Service) Models(ctx context.Context) ([]string, error) { return s.models(ctx) }

// For is a person's Dictate settings with the languages they may choose
// from. With no model proxy it says only that Dictate is off.
func (s *Service) For(ctx context.Context, userID int64) (Dictation, error) {
	if s.llm == nil {
		return Dictation{Languages: Languages}, nil
	}
	def, err := s.defaultModel(ctx)
	if err != nil {
		return Dictation{}, err
	}
	p, err := s.personal(ctx, userID)
	if err != nil {
		return Dictation{}, err
	}
	return Dictation{Enabled: true, Model: p.Model, DefaultModel: def, Language: p.Language, Languages: Languages}, nil
}

// SetPersonal saves a person's model and language.
func (s *Service) SetPersonal(ctx context.Context, userID int64, p Choice) (Dictation, error) {
	if !slices.ContainsFunc(Languages, func(l Language) bool { return l.Code == p.Language }) {
		return Dictation{}, errLanguage
	}
	if p.Model != Instance {
		models, err := s.models(ctx)
		if err != nil {
			return Dictation{}, err
		}
		if !slices.Contains(models, p.Model) {
			return Dictation{}, errModel
		}
	}
	if err := s.q.PutUserDictate(ctx, store.PutUserDictateParams{UserID: userID, Model: p.Model, Language: p.Language}); err != nil {
		return Dictation{}, err
	}
	return s.For(ctx, userID)
}

// AdminSettings is the admins' model and the models offered.
func (s *Service) AdminSettings(ctx context.Context) (AdminModel, error) {
	def, err := s.defaultModel(ctx)
	if err != nil {
		return AdminModel{}, err
	}
	models, err := s.models(ctx)
	if err != nil {
		return AdminModel{}, err
	}
	return AdminModel{Model: def, Models: models}, nil
}

// SetAdmin changes the admins' model, to one LiteLLM offers.
func (s *Service) SetAdmin(ctx context.Context, a AdminModel) (AdminModel, error) {
	models, err := s.models(ctx)
	if err != nil {
		return AdminModel{}, err
	}
	if !slices.Contains(models, a.Model) {
		return AdminModel{}, errModel
	}
	if _, err := s.q.SetDictateModel(ctx, a.Model); err != nil {
		return AdminModel{}, err
	}
	return s.AdminSettings(ctx)
}

// Transcribe turns one piece of a person's speech into text with their
// model and language. The audio is not kept: it is passed on and dropped.
func (s *Service) Transcribe(ctx context.Context, userID int64, wav []byte) (Transcript, error) {
	if s.llm == nil {
		return Transcript{}, errOff
	}
	if !isWAV(wav) {
		return Transcript{}, errAudio
	}
	p, err := s.personal(ctx, userID)
	if err != nil {
		return Transcript{}, err
	}
	model := p.Model
	if model == Instance {
		if model, err = s.defaultModel(ctx); err != nil {
			return Transcript{}, err
		}
	}
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return Transcript{}, ctx.Err()
	}
	defer func() { <-s.slots }()
	start := time.Now()
	text, err := s.llm.Transcribe(ctx, model, p.Language, wav)
	took := time.Since(start)
	if me, ok := errors.AsType[*modelError](err); ok {
		s.log.Warn("dictate: model failed", "model", model, "status", me.Status, "reason", me.Reason)
		return Transcript{}, fault.New(502, "model_failed", "The speech model "+model+" failed: "+me.Reason)
	}
	if err != nil {
		return Transcript{}, err
	}
	// Timings only; never the words.
	s.log.Debug("dictate: piece", "model", model, "bytes", len(wav), "ms", took.Milliseconds())
	return Transcript{Text: ApplyCommands(text), ModelMs: took.Milliseconds()}, nil
}

// isWAV checks the RIFF/WAVE header and the size: only dictation passes.
func isWAV(b []byte) bool {
	return len(b) > 44 && len(b) <= MaxAudio && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE"
}
