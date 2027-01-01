// Package index is Hearth's content index (docs/copilot-v2.md C1, step
// S2a): the text of everything a person can read, found by its words and
// by its meaning, for the Copilot's search tool and the header's search.
//
// The answer it is built on: embeddings alone miss exact things (a code,
// a dose, a name) and word search alone misses paraphrase, so both
// finders run on every search and their rankings are fused by reciprocal
// rank; the model then reads whole documents (step S2d), which the parts
// kept here make one indexed read.
//
// Where things live:
//   - Words in Postgres (index_parts, full text with GIN), beside the
//     tables that say who may read what, so the permission filter and the
//     word search are one statement.
//   - Meaning in Hearth's Qdrant (internal/vectors), one point per part,
//     through the LiteLLM embedding model the admin chose (internal/embed);
//     vectors can always be rebuilt from Postgres.
//   - Text by content hash (index_texts): a copy of a file costs no
//     reading and no embedding.
//
// Who knows what: this package knows no module. Each kind of thing comes
// from a Source (source.go; files and Notes pages are internal/index/
// filesrc), which reads as the server for indexing and answers as the
// person for searching. Permissions are never stored per person: a
// search's filter is built from the person's areas now, and every hit is
// checked again through the module before its text is read (search.go).
//
// The work runs in the "index" job lane (internal/jobs): two at a time
// across instances, the backlog paused under load and capped per minute
// by the admin's rates, what a person just saved never held back.
package index

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/embed"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/vectors"
)

// Deps is what the index runs on.
type Deps struct {
	Pool   *pgxpool.Pool
	Jobs   *jobs.Runner
	Log    *slog.Logger
	Reader Reader
	// LiteLLMURL and LiteLLMKey: the model proxy (empty: no meaning leg
	// whatever the setting says, and the admin screen says why).
	LiteLLMURL, LiteLLMKey string
	// QdrantURL and QdrantKey: Hearth's own Qdrant (empty: as above).
	QdrantURL, QdrantKey string
	// Collection is the prefix of the collections' names
	// ("hearth_content"); this database's space and the model's name are
	// added, as one model's vectors never share a collection with
	// another's.
	Collection string
	// Night is the night window, when the backlog's higher rate applies.
	Night jobs.Hours
	// OCR reads scans and pictures (internal/ocrtext over the background
	// engines); nil: this server has no text recognition, and they wait
	// with that reason.
	OCR Recogniser
}

// Service is the content index.
type Service struct {
	Deps
	q       *store.Queries
	sources []Source
	byKind  map[string]Source

	// off are the documents of apps that are switched off (SetOff).
	off func(ctx context.Context) (kinds, scopes []string)

	setMu sync.Mutex
	set   store.IndexSetting
	setAt time.Time
	// Whether a backlog waits (behind), read as rarely as the settings.
	late   bool
	lateAt time.Time

	// The meaning leg for the current model: built when the model is
	// first needed, rebuilt when it changes.
	vecMu sync.Mutex
	// ensureMu makes the making of a collection one job's at a time
	// (ensureCollection).
	ensureMu sync.Mutex
	vecFor   string
	emb      *embed.Client
	vec      *vectors.Client
	vecDims  int

	// terms caches word counts for the word finder (terms.go).
	terms termStats
}

// New is the index. Sources are added with AddSource, then Register.
func New(d Deps) *Service {
	if d.Collection == "" {
		d.Collection = "hearth_content"
	}
	return &Service{Deps: d, q: store.New(d.Pool), byKind: map[string]Source{}}
}

// AddSource adds a kind of document. Call before Register.
func (s *Service) AddSource(src Source) {
	s.sources = append(s.sources, src)
	for _, k := range src.Kinds() {
		s.byKind[k] = src
	}
}

// Kinds are the kinds of document the index holds, in the order their
// sources were added.
func (s *Service) Kinds() []string {
	var out []string
	for _, src := range s.sources {
		out = append(out, src.Kinds()...)
	}
	return out
}

// Settings are the admin's settings.
type Settings struct {
	Enabled bool `json:"enabled"`
	// EmbedModel is the LiteLLM embedding model; "" is off.
	EmbedModel string `json:"embedModel" maxLength:"200"`
	// EmbedPages limits meaning only. Older clients omit it.
	EmbedPages int `json:"embedPages,omitempty" minimum:"1" maximum:"20000"`
	// MinScore is the model's meaning cutoff: the least cosine
	// similarity a part must have to the query to be found by meaning (0
	// keeps every part). Set with the model; Status's Calibrated gives
	// the value measured for the models Hearth knows.
	MinScore  float64 `json:"minScore" minimum:"0" maximum:"0.99"`
	RateDay   int     `json:"rateDay" minimum:"1" maximum:"100000"`
	RateNight int     `json:"rateNight" minimum:"1" maximum:"100000"`
	// OCR: scans and pictures are recognised in the background (ocr.go),
	// at most OCRRateDay pages a minute by day and OCRRateNight in the
	// night window.
	OCR bool `json:"ocr"`
	// OCRMail is the same for the scans and pictures attached to mail, a
	// switch of its own (OCR is then everything else), so an admin can
	// have mail read without the files' backlog. A client from before it
	// leaves it out, and it stays as it is.
	OCRMail      *bool `json:"ocrMail,omitempty"`
	OCRRateDay   int   `json:"ocrRateDay" minimum:"1" maximum:"10000"`
	OCRRateNight int   `json:"ocrRateNight" minimum:"1" maximum:"10000"`
	// Signals: personal ranking (rank.go; internal/signals). Off, nothing
	// is recorded about what people open, edit and share, nothing of it
	// is used, and what was recorded is deleted.
	Signals bool `json:"signals"`
}

// settingsTTL is how long a read of the settings row is reused: the
// lane's rate is asked on every claim, and a search on every request.
const settingsTTL = 10 * time.Second

func (s *Service) settings(ctx context.Context) (store.IndexSetting, error) {
	s.setMu.Lock()
	defer s.setMu.Unlock()
	if time.Since(s.setAt) < settingsTTL {
		return s.set, nil
	}
	r, err := s.q.IndexSettings(ctx)
	if err != nil {
		return store.IndexSetting{}, err
	}
	row := store.IndexSetting(r)
	s.set, s.setAt = row, time.Now()
	return row, nil
}

// backlogMin is how many documents must wait in the lane before a search
// is told the index is behind: the few a day's edits queue are read
// within seconds and are no backlog.
const backlogMin = 50

// behind says whether a backlog of documents is still to be read (an
// import, a first pass, "Read every file again"), so a search can say
// that it shows only what is ready. One bounded statement at most every
// settingsTTL, whatever the backlog's size, and never an error on a
// search's path: unknown counts as not behind.
func (s *Service) behind(ctx context.Context) bool {
	s.setMu.Lock()
	defer s.setMu.Unlock()
	if time.Since(s.lateAt) < settingsTTL {
		return s.late
	}
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM jobs
		WHERE lane = $1 AND state = 'pending' AND kind = $2 LIMIT $3) waiting`, Lane, kindDoc, backlogMin).Scan(&n); err != nil {
		return false
	}
	s.late, s.lateAt = n >= backlogMin, time.Now()
	return s.late
}

// Settings reads the admin's settings.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	row, err := s.settings(ctx)
	return Settings{Enabled: row.Enabled, EmbedModel: row.EmbedModel, EmbedPages: int(row.EmbedPages), MinScore: roundScore(row.EmbedMinScore),
		RateDay: int(row.RateDay), RateNight: int(row.RateNight), OCR: row.Ocr, OCRMail: &row.OcrMail, OCRRateDay: int(row.OcrRateDay), OCRRateNight: int(row.OcrRateNight), Signals: row.Signals}, err
}

// ErrNoMeaning: an embedding model was chosen but the server has no
// LiteLLM or no Qdrant to use it with.
var ErrNoMeaning = fault.New(409, "no_vector_store", "Search by meaning needs the model proxy and the vector store, which this server does not have")

// ErrNotEmbedding: the chosen model is not an embedding model LiteLLM
// offers.
var ErrNotEmbedding = fault.New(422, "not_embedding_model", "That is not an embedding model the model proxy offers")

// SetSettings changes the admin's settings. A new embedding model is
// checked first, and the documents' vectors are made again in its
// collection in the background (the old model's collection is dropped).
func (s *Service) SetSettings(ctx context.Context, in Settings) (Settings, error) {
	s.setMu.Lock()
	s.setAt, s.lateAt = time.Time{}, time.Time{} // read them fresh
	s.setMu.Unlock()
	old, err := s.settings(ctx)
	if err != nil {
		return Settings{}, err
	}
	in.EmbedModel = strings.TrimSpace(in.EmbedModel)
	if in.EmbedModel != "" && in.EmbedModel != old.EmbedModel {
		if !s.meaningPossible() {
			return Settings{}, ErrNoMeaning
		}
		if err := embed.New(s.LiteLLMURL, s.LiteLLMKey, in.EmbedModel, 1).Check(ctx); err != nil {
			if errors.Is(err, embed.ErrModel) {
				return Settings{}, err
			}
			return Settings{}, ErrNotEmbedding
		}
	}
	if in.EmbedModel == "" {
		in.MinScore = 0 // nothing to cut
	}
	if in.EmbedPages == 0 {
		in.EmbedPages = int(old.EmbedPages)
	}
	if in.OCRMail == nil {
		in.OCRMail = &old.OcrMail
	}
	row, err := s.q.SetIndexSettings(ctx, store.SetIndexSettingsParams{Enabled: in.Enabled, EmbedModel: in.EmbedModel, EmbedPages: int32(in.EmbedPages),
		EmbedMinScore: float32(in.MinScore), RateDay: int32(in.RateDay), RateNight: int32(in.RateNight),
		Ocr: in.OCR, OcrMail: *in.OCRMail, OcrRateDay: int32(in.OCRRateDay), OcrRateNight: int32(in.OCRRateNight), Signals: in.Signals})
	if err != nil {
		return Settings{}, err
	}
	s.setMu.Lock()
	s.set, s.setAt = row, time.Now()
	s.setMu.Unlock()
	if old.EmbedModel != row.EmbedModel {
		if old.EmbedModel != "" && s.meaningPossible() {
			// The old model's vectors are no use to the new one. What is
			// known of its collection goes too: chosen again later, the
			// model starts with a new one.
			s.vecMu.Lock()
			s.vecFor = ""
			s.vecMu.Unlock()
			if err := vectors.New(s.QdrantURL, s.QdrantKey, s.collectionFor(old.Space, old.EmbedModel)).Drop(ctx); err != nil {
				s.Log.WarnContext(ctx, "index: old model's collection not dropped", "model", old.EmbedModel, "err", err)
			}
		}
	}
	if row.EmbedModel != "" && (old.EmbedModel != row.EmbedModel || old.EmbedPages != row.EmbedPages) {
		if err := s.queueEmbed(ctx, Later); err != nil {
			return Settings{}, err
		}
	}
	if old.Signals && !row.Signals {
		// Personal ranking switched off: what was recorded goes at once
		// (what still waits in a server's memory is dropped at its next
		// flush, which asks SignalsOn).
		if err := s.q.ClearAllSignals(ctx); err != nil {
			return Settings{}, err
		}
	}
	if row.Enabled && !old.Enabled {
		if err := s.Backfill(ctx); err != nil {
			return Settings{}, err
		}
	}
	if s.ocrFor(row, "file") && !s.ocrFor(old, "file") || s.ocrFor(row, kindMail) && !s.ocrFor(old, kindMail) {
		// Recognition back on, for files or for mail: what waits is queued now, not at the next
		// sweep.
		if err := s.SweepOCR(ctx); err != nil {
			return Settings{}, err
		}
	}
	return s.Settings(ctx)
}

// meaningPossible says whether the server has what search by meaning
// needs, whatever model is chosen.
func (s *Service) meaningPossible() bool {
	return s.LiteLLMURL != "" && s.QdrantURL != ""
}

// collectionName keeps a model's name usable as a collection's.
var collectionName = regexp.MustCompile(`[^a-z0-9_]+`)

// collectionFor is a model's collection in this database's space.
func (s *Service) collectionFor(space, model string) string {
	return s.Collection + "_" + space + "_" + strings.Trim(collectionName.ReplaceAllString(strings.ToLower(model), "_"), "_")
}

// meaning is the embedding client and collection of the current model,
// or nil ones when search by meaning is off.
func (s *Service) meaning(ctx context.Context) (*embed.Client, *vectors.Client, error) {
	set, err := s.settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	if set.EmbedModel == "" || !s.meaningPossible() {
		return nil, nil, nil
	}
	s.vecMu.Lock()
	defer s.vecMu.Unlock()
	if s.vecFor != set.EmbedModel {
		s.emb = embed.New(s.LiteLLMURL, s.LiteLLMKey, set.EmbedModel, 2)
		s.vec = vectors.New(s.QdrantURL, s.QdrantKey, s.collectionFor(set.Space, set.EmbedModel))
		s.vecFor, s.vecDims = set.EmbedModel, 0
	}
	return s.emb, s.vec, nil
}

// contentSpec is how a model's collection is made (docs/copilot-v2.md,
// "Meaning: one collection, a graph per scope"): the scope (a home, a
// team folder, a library) is the tenant, so Qdrant keeps each scope's
// points together and builds a graph per scope and none across them;
// every search names its scopes (filter.searches). Folders (dirs) keep
// links of their own, so a large shared folder is walked as a graph of
// its own inside its scope; the other fields only narrow (kind, date,
// people) or name single points (doc, ref), and get none.
func contentSpec(size int) vectors.Spec {
	return vectors.Spec{Size: size, Tenant: "scope", Keyword: []string{"kind", "ref", "people"},
		Integer: []string{"doc", "dirs", "date"}, Unlinked: []string{"kind", "ref", "people", "doc", "date"}}
}

// ensureCollection makes the model's collection on first use, sized by
// one probe of the model. A collection of the model made by an older
// Hearth (another layout) is dropped and made again, and its documents
// are embedded again: vectors cannot be moved into a new layout, only
// written again.
func (s *Service) ensureCollection(ctx context.Context, emb *embed.Client, vec *vectors.Client) error {
	// One at a time: a collection is made in steps (itself, then each
	// payload index), and a second job checking it between two steps
	// saw a layout that "differs", dropped it and had every document
	// embedded again (found by the mail source's tests, where a search
	// met the dropped collection).
	s.ensureMu.Lock()
	defer s.ensureMu.Unlock()
	s.vecMu.Lock()
	ready := s.vecDims > 0 && s.vec == vec
	s.vecMu.Unlock()
	if ready {
		return nil
	}
	probe, err := emb.Embed(ctx, []string{"dimension probe"})
	if err != nil {
		return err
	}
	spec := contentSpec(len(probe[0]))
	exists, same, err := vec.Matches(ctx, spec)
	if err != nil {
		return err
	}
	if exists && !same {
		s.Log.WarnContext(ctx, "index: the collection's layout is older; making it again and embedding again", "collection", vec.Collection())
		if err := vec.Drop(ctx); err != nil {
			return err
		}
	}
	if !same {
		// Nothing is in it yet, whatever the rows say: the model was
		// chosen before and left (its collection was dropped then), or
		// Qdrant lost its data.
		if err := s.q.ForgetIndexVectors(ctx, emb.Model()); err != nil {
			return err
		}
	}
	if err := vec.Ensure(ctx, spec); err != nil {
		return err
	}
	s.vecMu.Lock()
	if s.vec == vec {
		s.vecDims = len(probe[0])
	}
	s.vecMu.Unlock()
	return nil
}

// EmbeddingModels are the LiteLLM models whose mode is "embedding", for
// the admin's choice.
func (s *Service) EmbeddingModels(ctx context.Context) ([]string, error) {
	if s.LiteLLMURL == "" {
		return []string{}, nil
	}
	modes, err := embed.Modes(ctx, &http.Client{Timeout: 10 * time.Second}, s.LiteLLMURL, s.LiteLLMKey)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for name, mode := range modes {
		if mode == "embedding" {
			out = append(out, name)
		}
	}
	return sortStrings(out), nil
}

// Enabled says whether the index is on (for the search box and the
// Copilot's tool).
func (s *Service) Enabled(ctx context.Context) bool {
	if s == nil {
		return false
	}
	set, err := s.settings(ctx)
	return err == nil && set.Enabled
}
