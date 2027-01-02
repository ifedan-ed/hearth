package dict

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// kaikki.org's extracts of the English Wiktionary, one JSON object per
// line and entry (a word in one part of speech). Two kinds are read:
//
//   - the English extract (kaikki.org-dictionary-English.jsonl.gz):
//     English entries with their translation tables, of which the Spanish
//     and French rows become English-to-Spanish and English-to-French
//     translations, grouped by the sense they translate;
//   - the Spanish and French extracts: entries of those languages with
//     English glosses, which become Spanish-to-English and
//     French-to-English translations, one per sense.
//
// From all three come forms: an entry that is only a form of another
// ("ran": simple past of run) and the inflection tables of headwords
// ("perros" of perro), so a lookup of an inflected word finds its
// headword. Variant spellings, obsolete and dialect forms are left out:
// they would send a word to the wrong headword.

// The languages an English entry's translations are kept for.
var englishTargets = []string{"es", "fr"}

// Most characters of a sense's note kept: the gloss of a Spanish word can
// carry a whole description in brackets ("dog (the species Canis
// familiaris ...)").
const maxNote = 120

type kEntry struct {
	Word         string    `json:"word"`
	POS          string    `json:"pos"`
	LangCode     string    `json:"lang_code"`
	Forms        []kForm   `json:"forms"`
	Senses       []kSense  `json:"senses"`
	Translations []kTransl `json:"translations"`
}

type kForm struct {
	Form string   `json:"form"`
	Tags []string `json:"tags"`
}

type kSense struct {
	Glosses      []string  `json:"glosses"`
	FormOf       []kWord   `json:"form_of"`
	Translations []kTransl `json:"translations"`
}

type kWord struct {
	Word string `json:"word"`
}

type kTransl struct {
	Code  string `json:"code"`
	Lang  string `json:"lang_code"`
	Sense string `json:"sense"`
	Word  string `json:"word"`
}

// inflection tags make a form a form of its entry's headword; any of the
// unwanted tags rules it out.
var (
	inflection = []string{"plural", "singular", "past", "participle", "present", "future", "third-person", "first-person",
		"second-person", "comparative", "superlative", "gerund", "feminine", "masculine", "imperfect", "preterite",
		"subjunctive", "conditional", "imperative", "indicative"}
	unwanted = []string{"alternative", "obsolete", "archaic", "dialectal", "nonstandard", "rare", "misspelling",
		"pronunciation-spelling", "table-tags", "inflection-template", "class", "romanization", "canonical", "error-unknown-tag"}
)

// kPOS is a reader's word for kaikki's part of speech.
var kPOS = map[string]string{"adj": "adjective", "adv": "adverb", "name": "proper noun", "prep": "preposition",
	"conj": "conjunction", "pron": "pronoun", "intj": "interjection", "det": "determiner", "num": "numeral",
	"prep_phrase": "phrase", "article": "article", "particle": "particle", "noun": "noun", "verb": "verb", "phrase": "phrase"}

func importWiktionary(ctx context.Context, tx pgx.Tx, lang string, r io.Reader, st *Stats) error {
	q := store.New(tx)
	source := "wiktionary-" + lang
	if err := q.DictClearTranslations(ctx, lang); err != nil {
		return err
	}
	if err := q.DictClearForms(ctx, source); err != nil {
		return err
	}
	sc := bufio.NewScanner(r)
	// A long English entry ("set") runs to several megabytes.
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	fs := newForms(lang, source)
	rank := ranks{}
	var pending [][]any
	line := 0
	next := func() ([]any, error) {
		for len(pending) == 0 {
			if !sc.Scan() {
				if err := sc.Err(); err != nil {
					return nil, fmt.Errorf("Wiktionary, line %d: %w", line+1, err)
				}
				return nil, nil
			}
			line++
			var e kEntry
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				return nil, fmt.Errorf("Wiktionary, line %d: %w", line, err)
			}
			if e.LangCode != lang {
				continue
			}
			pending = entryRows(e, lang, fs, rank)
		}
		row := pending[0]
		pending = pending[1:]
		return row, nil
	}
	n, err := tx.CopyFrom(ctx, pgx.Identifier{"dict_translations"}, []string{"src", "dst", "word", "rank", "lemma", "pos", "sense", "words"},
		pgx.CopyFromFunc(next))
	if err != nil {
		return err
	}
	if line == 0 {
		return fmt.Errorf("Wiktionary: the file is empty")
	}
	if n == 0 {
		return fmt.Errorf("Wiktionary: no translations for %q in the file: is it another language's?", lang)
	}
	st.Translations = n
	st.Forms, err = fs.copy(ctx, tx)
	return err
}

// entryRows are one entry's translation rows; its forms go to fs.
func entryRows(e kEntry, lang string, fs *forms, rank ranks) [][]any {
	key := Key(e.Word)
	if key == "" || len(key) > MaxKey {
		return nil
	}
	pos := kPOS[e.POS]
	if pos == "" {
		pos = strings.ReplaceAll(e.POS, "_", " ")
	}
	// An entry that is only forms of other words ("ran") has no
	// inflections of its own to list.
	formsOnly := len(e.Senses) > 0
	for _, s := range e.Senses {
		for _, f := range s.FormOf {
			fs.add(key, Key(f.Word))
		}
		if len(s.FormOf) == 0 {
			formsOnly = false
		}
	}
	if !formsOnly {
		for _, f := range e.Forms {
			if !strings.Contains(f.Form, " ") && hasAny(f.Tags, inflection) && !hasAny(f.Tags, unwanted) {
				fs.add(Key(f.Form), key)
			}
		}
	}
	var rows [][]any
	if lang == "en" {
		// The entry's own table and each sense's (kaikki puts a table
		// under the sense it matched), in order, one row per sense
		// they translate.
		all := e.Translations
		for _, s := range e.Senses {
			all = append(all, s.Translations...)
		}
		for _, to := range englishTargets {
			type group struct {
				sense string
				words []string
			}
			var groups []group
			for _, t := range all {
				code := t.Code
				if code == "" {
					code = t.Lang
				}
				w := strings.TrimSpace(t.Word)
				if code != to || w == "" || len(w) > 100 {
					continue
				}
				sense := clip(strings.TrimSpace(t.Sense))
				i := slices.IndexFunc(groups, func(g group) bool { return g.sense == sense })
				if i < 0 {
					groups = append(groups, group{sense: sense})
					i = len(groups) - 1
				}
				if !slices.Contains(groups[i].words, w) {
					groups[i].words = append(groups[i].words, w)
				}
			}
			for _, g := range groups {
				rows = append(rows, []any{"en", to, key, rank.next(to + " " + key), e.Word, pos, g.sense, g.words})
			}
		}
		return rows
	}
	// Spanish or French: each sense's English gloss (the last of its
	// glosses is its own; those before are its parents' headings).
	for _, s := range e.Senses {
		if len(s.FormOf) > 0 || len(s.Glosses) == 0 {
			continue
		}
		head, note := splitGloss(s.Glosses[len(s.Glosses)-1])
		if head == "" {
			continue
		}
		rows = append(rows, []any{lang, "en", key, rank.next(key), e.Word, pos, note, []string{head}})
	}
	return rows
}

// splitGloss parts "dog (the species Canis familiaris ...)" into the
// words and the note in brackets after them.
func splitGloss(g string) (string, string) {
	g = strings.Join(strings.Fields(g), " ")
	if i := strings.Index(g, " ("); i > 0 && strings.HasSuffix(g, ")") {
		return g[:i], clip(g[i+2 : len(g)-1])
	}
	return g, ""
}

// clip shortens a note to maxNote characters, at a word.
func clip(s string) string {
	if len([]rune(s)) <= maxNote {
		return s
	}
	r := []rune(s)[:maxNote]
	if i := strings.LastIndexByte(string(r), ' '); i > maxNote/2 {
		return string(r)[:i] + "…"
	}
	return string(r) + "…"
}

func hasAny(tags, of []string) bool {
	for _, t := range tags {
		if slices.Contains(of, t) {
			return true
		}
	}
	return false
}
