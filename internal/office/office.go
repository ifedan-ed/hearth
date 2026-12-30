// Package office is Hearth's Office: the one WOPI host through which an
// office engine opens, edits and saves documents kept in Hearth's files,
// and everything around it (which engine, who may use it, new documents
// and templates, fonts, secure view, the editor's assistant).
//
// The engine is Hearth Office, Hearth's fork of Euro-Office, and only it
// (docs/decisions.md, 2026-11-28, "Hearth Office only"). The admins set
// its addresses and may switch Office off (office_settings.enabled).
//
// Browsers never speak WOPI. Hearth's web page asks Open for an access
// token and the engine's address, and posts the token to the engine in a
// frame; the engine's server then calls the WOPI endpoints (wopi.go) with
// that token. Every WOPI request is checked in one place (Authorize): the
// signed token, the engine's network address, the engine's proof-key
// signature, and the person's current access to the file through
// internal/files, so an account disabled stops an open editor at its next
// request; a share removed or lowered closes it at once (ended.go).
package office

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
	"hearth/internal/orgpolicy"
	"hearth/internal/secretbox"
	"hearth/internal/shares"
	"hearth/internal/telemetry"
	"hearth/internal/theming"
)

// Refusals.
var (
	ErrOff         = fault.New(503, "office_off", "Office is switched off on this server")
	ErrNotSetUp    = fault.New(503, "office_not_set_up", "Office is not set up: the engine's addresses are missing")
	ErrUnavailable = fault.New(503, "office_unavailable", "The office engine cannot be reached")
	ErrNotAllowed  = fault.New(403, "office_not_allowed", "Office is not available to you")
	ErrFileType    = fault.Invalid("office_file_type", "This kind of file does not open in Office")
	ErrBadName     = fault.Invalid("office_bad_name", "Not a valid document name")
)

// Deps is what the service is built from.
type Deps struct {
	// Off: the server's settings switch Office off (APPS_OFF), whatever
	// the admins' own switch says.
	Off     bool
	Pool    *pgxpool.Pool
	KV      valkey.Client
	Files   *files.Service
	Shares  *shares.Service
	Theming *theming.Service
	// MasterKey derives the token-signing key and seals personal secrets.
	MasterKey []byte
	// Origin is Hearth's own origin (https://hearth.example): the only
	// origin the editor's page may post messages to.
	Origin string
	// LiteLLMURL and LiteLLMKey reach the model proxy for the editor's
	// assistant; empty: the assistant cannot be switched on.
	LiteLLMURL, LiteLLMKey string
	// Assistant is the shared assistant settings (internal/copilot): the
	// switch for the editor's assistant and the model it uses, set in
	// Administration, Copilot, so the Copilot and the editor share one
	// model. Nil: the editor's assistant is off.
	Assistant AssistantSettings
	// EngineKey is the secret the engine's server presents to Hearth's
	// assistant gateway (the provider key in its aiSettings); empty: the
	// gateway refuses everything.
	EngineKey string
	// Proofing: Hearth has a LanguageTool server (LANGUAGETOOL_URL), so
	// the editor's Spelling and grammar add-in is started.
	Proofing bool
	// SharedDir is the folder Hearth shares with the Hearth Office
	// container: themes/ (its colour themes, written from theming) and
	// fonts/ (the admins' extra fonts). Empty: neither is written.
	SharedDir string
	// JWTSecret is Hearth Office's JWT secret (OFFICE_JWT_SECRET), which
	// signs conversions to PDF (convert.go); empty: Hearth Office does not
	// convert.
	JWTSecret string
	Log       *slog.Logger
}

// AssistantSettings says whether the editor's assistant is on and which
// model it uses (internal/copilot keeps both).
type AssistantSettings interface {
	OfficeAssistant(ctx context.Context) (on bool, model string, err error)
}

// Service is Office on the server.
type Service struct {
	// off is Deps.Off.
	off     bool
	q       *store.Queries
	pool    *pgxpool.Pool
	kv      valkey.Client
	files   *files.Service
	shares  *shares.Service
	theming *theming.Service
	box     *secretbox.Box
	signKey []byte
	origin  string
	llm     struct{ url, key string }
	ai      AssistantSettings
	engKey  string
	shared  string
	// policy: the people's policies, for the sharing policy's watermark
	// (SetPolicy; nil: none).
	policy *orgpolicy.Cache
	// approved: what readers of a library under content approval open
	// (approved.go; nil: none).
	approved ApprovedFiles
	// people and notes: whom a comment can name, and how they are told
	// (mentions.go; nil: nobody).
	people People
	notes  *notifications.Service
	// hub tells an open editor's page of its copies (copies.go; nil: not
	// told).
	hub *events.Hub
	// proofing: start the Spelling and grammar add-in (Deps.Proofing).
	proofing bool
	log      *slog.Logger
	http     *http.Client
	// repairSlots bounds the repairs running at once (repair.go).
	repairSlots chan struct{}
	// convertSlots bounds the conversions to PDF in flight, jwtSecret
	// signs them for Hearth Office, and convertHTTP carries them, timed
	// by each conversion's context rather than a client timeout, its
	// connections kept for the next poll (convert.go).
	convertSlots chan struct{}
	jwtSecret    []byte
	convertHTTP  *http.Client
	// disc is the engine's discovery document, read when settings
	// change, at first use and every discoveryTTL (discovery.go).
	discMu sync.Mutex
	disc   *discovered
	// settings caches the admins' settings for a moment: every WOPI
	// request reads them.
	setMu  sync.Mutex
	set    *OfficeSettings
	setAt  time.Time
	setFor time.Duration
	// themeFor is the primary colour the theme files were last written
	// for (shared.go).
	themeFor string
	// jobs runs the conversions ahead of an open (prepare.go); nil until
	// RegisterPrepare.
	jobs *jobs.Runner
	// warming: a discovery read started by Warm is under way.
	warming atomic.Bool
	nowFunc func() time.Time
}

// New builds the service.
func New(d Deps) (*Service, error) {
	box, err := secretsBox(d.MasterKey)
	if err != nil {
		return nil, err
	}
	s := &Service{off: d.Off, q: store.New(d.Pool), pool: d.Pool, kv: d.KV, files: d.Files, shares: d.Shares, theming: d.Theming, box: box,
		signKey: deriveKey(d.MasterKey, "office-wopi-tokens"), origin: d.Origin, engKey: d.EngineKey, shared: d.SharedDir, log: d.Log,
		// Discovery and the engine's answers are small and local; a slow
		// engine is a failing one.
		http: &http.Client{Timeout: 15 * time.Second, Transport: telemetry.Transport("office", nil)}, setFor: 2 * time.Second, nowFunc: time.Now,
		repairSlots: make(chan struct{}, repairWorkers), convertSlots: make(chan struct{}, convertWorkers), convertHTTP: &http.Client{Transport: telemetry.Transport("office", nil)}}
	if d.JWTSecret != "" {
		s.jwtSecret = []byte(d.JWTSecret)
	}
	s.llm.url, s.llm.key = d.LiteLLMURL, d.LiteLLMKey
	s.ai = d.Assistant
	s.proofing = d.Proofing
	return s, nil
}

func (s *Service) now() time.Time { return s.nowFunc() }

// settingsRow reads the admins' row, putting it back with its defaults if
// it went (a database emptied by tests).
func (s *Service) settingsRow(ctx context.Context) (store.OfficeSetting, error) {
	row, err := s.q.GetOfficeSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.q.EnsureOfficeSettings(ctx); err != nil {
			return row, err
		}
		row, err = s.q.GetOfficeSettings(ctx)
	}
	return row, err
}

// current is the admins' settings, cached for setFor so the WOPI requests
// of an open document do not read the row each time.
func (s *Service) current(ctx context.Context) (OfficeSettings, error) {
	s.setMu.Lock()
	if s.set != nil && s.now().Sub(s.setAt) < s.setFor {
		out := *s.set
		s.setMu.Unlock()
		return out, nil
	}
	s.setMu.Unlock()
	row, err := s.settingsRow(ctx)
	if err != nil {
		return OfficeSettings{}, err
	}
	set := settingsOf(row)
	set.Enabled = set.Enabled && !s.off
	s.setMu.Lock()
	s.set, s.setAt = &set, s.now()
	s.setMu.Unlock()
	return set, nil
}

// forget drops the cached settings and discovery, after the admins change
// them.
func (s *Service) forget() {
	s.setMu.Lock()
	s.set = nil
	s.setMu.Unlock()
	s.discMu.Lock()
	s.disc = nil
	s.discMu.Unlock()
}
