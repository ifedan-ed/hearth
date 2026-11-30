// Package dict is Look up's dictionaries: English definitions from Open
// English WordNet (CC BY 4.0) and words in Spanish, French and English
// from Wiktionary (kaikki.org's extracts, CC BY-SA 4.0), both kept in
// Hearth's own Postgres (migration 00090).
//
// They are imported once, by `hearth dict import` (wordnet.go,
// wiktionary.go), never fetched while someone reads: a lookup is one
// indexed statement (DictLookup) over the word, the forms guessed from it
// (key.go) and the headwords Wiktionary names for it, so it costs a few
// index probes and nothing on the first page. Phrases are translated by
// LibreTranslate instead (internal/translate).
package dict

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Languages Look up knows: English, Spanish and French.
var Languages = []string{"en", "es", "fr"}

// What one lookup returns at most: a word like "run" has 57 senses in
// WordNet and some 200 translation rows; the popover shows the first
// ones, so the statement stops there.
const (
	maxSenses       = 24
	maxTranslations = 24
)

var errLanguage = fault.Invalid("bad_language", "Look up knows English, Spanish and French")

// Service looks words up.
type Service struct {
	pool *pgxpool.Pool
	q    *store.Queries
}

// New is the dictionaries in this database.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool, q: store.New(pool)}
}

// WordSense is one meaning of an English word.
type WordSense struct {
	Lemma      string   `json:"lemma"`
	POS        string   `json:"pos"`
	Definition string   `json:"definition"`
	Examples   []string `json:"examples"`
	Synonyms   []string `json:"synonyms"`
}

// WordTranslation is a word's equivalents in another language for one
// sense (Sense says which, in the words of the source: "male canine").
type WordTranslation struct {
	Lemma string   `json:"lemma"`
	POS   string   `json:"pos"`
	Sense string   `json:"sense"`
	Words []string `json:"words"`
}

// WordLookup is what a lookup found. Phrase: the text is longer than a
// word or a set phrase, so only translating it makes sense.
type WordLookup struct {
	Word         string            `json:"word"`
	Phrase       bool              `json:"phrase"`
	Senses       []WordSense       `json:"senses"`
	Translations []WordTranslation `json:"translations"`
}

// Lookup finds text's definitions (English only: WordNet is English) and
// its words in language to. from is the text's language when known (a
// book says it); "" is English for definitions and, into English, either
// Spanish or French.
func (s *Service) Lookup(ctx context.Context, text, from, to string) (WordLookup, error) {
	if (from != "" && !slices.Contains(Languages, from)) || !slices.Contains(Languages, to) {
		return WordLookup{}, errLanguage
	}
	key := Key(text)
	out := WordLookup{Word: key, Senses: []WordSense{}, Translations: []WordTranslation{}}
	if key == "" || len(key) > MaxKey || words(key) > MaxWords {
		out.Phrase = true
		return out, nil
	}
	lang := from
	if lang == "" {
		lang = "en"
	}
	// Translations come from the text's language; with none known and
	// English asked for, the text is Spanish or French (an English word
	// needs no English). Forms are looked for in the same languages, and
	// in English for the definitions.
	srcs := []string{lang}
	langs := []string{lang}
	if from == "" && to == "en" {
		srcs = []string{"es", "fr"}
		langs = []string{"en", "es", "fr"}
	}
	srcs = slices.DeleteFunc(srcs, func(l string) bool { return l == to })
	keys := []string{key}
	if lang == "en" {
		keys = append(keys, guesses(key)...)
	}
	row, err := s.q.DictLookup(ctx, store.DictLookupParams{
		Keys: keys, Langs: langs, Word: key, Senses: lang == "en", MaxSenses: maxSenses,
		Srcs: srcs, Dst: to, MaxTranslations: maxTranslations,
	})
	if err != nil {
		return WordLookup{}, err
	}
	if err := json.Unmarshal(row.Senses, &out.Senses); err != nil {
		return WordLookup{}, fmt.Errorf("dict: senses: %w", err)
	}
	if err := json.Unmarshal(row.Translations, &out.Translations); err != nil {
		return WordLookup{}, fmt.Errorf("dict: translations: %w", err)
	}
	// Two entries of one headword can carry the same gloss ("manger" the
	// verb twice): shown once.
	out.Translations = slices.CompactFunc(out.Translations, func(a, b WordTranslation) bool {
		return a.Lemma == b.Lemma && a.POS == b.POS && a.Sense == b.Sense && slices.Equal(a.Words, b.Words)
	})
	return out, nil
}

// Dictionary is one imported dictionary, as `hearth dict show` and
// Administration list them.
type Dictionary struct {
	Source     string    `json:"source"`
	Version    string    `json:"version"`
	SHA256     string    `json:"sha256"`
	Entries    int64     `json:"entries"`
	ImportedAt time.Time `json:"importedAt"`
}

// Sources lists what was imported.
func (s *Service) Sources(ctx context.Context) ([]Dictionary, error) {
	rows, err := s.q.DictSources(ctx)
	out := make([]Dictionary, len(rows))
	for i, r := range rows {
		out[i] = Dictionary{Source: r.Source, Version: r.Version, SHA256: r.Sha256, Entries: r.Entries, ImportedAt: r.ImportedAt}
	}
	return out, err
}
