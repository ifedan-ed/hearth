package dict

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// Open English WordNet in WN-LMF (english-wordnet-<year>.xml.gz from its
// releases): lexical entries (a headword, its irregular forms and its
// senses, each naming a synset) and then synsets (a definition, examples
// and the entries that share it). The synsets come after every entry, so
// the file is read whole before rows are written; parsed, it is some
// 150,000 entries and 120,000 synsets, well under 200 MB.

// Most examples and synonyms kept per sense: the popover shows one or
// two, and a synset like "be" has dozens of members.
const (
	maxExamples = 3
	maxSynonyms = 6
)

type wnEntry struct {
	id, lemma, pos string
	forms          []string
	synsets        []string
}

type wnSynset struct {
	definition string
	examples   []string
	members    []string
}

// wnPOS is WordNet's part of speech by its letter ("s" is an adjective
// satellite, an adjective to a reader).
var wnPOS = map[string]string{"n": "noun", "v": "verb", "a": "adjective", "s": "adjective", "r": "adverb",
	"c": "conjunction", "p": "adposition", "x": "other", "u": "other"}

func importWordNet(ctx context.Context, tx pgx.Tx, r io.Reader, st *Stats) error {
	entries, synsets, version, err := readWordNet(r)
	if err != nil {
		return err
	}
	if version != "" {
		st.Version = version
	}
	if st.Version == "" {
		return errors.New("WordNet: the file names no version and none was given")
	}
	q := store.New(tx)
	if err := q.DictClearSenses(ctx); err != nil {
		return err
	}
	if err := q.DictClearForms(ctx, SourceWordNet); err != nil {
		return err
	}
	lemmas := make(map[string]string, len(entries))
	for _, e := range entries {
		lemmas[e.id] = e.lemma
	}
	rank := ranks{}
	fs := newForms("en", SourceWordNet)
	// Senses in file order: each entry's in WordNet's order, which is by
	// how often each sense is met.
	ei, si := 0, -1
	n, err := tx.CopyFrom(ctx, pgx.Identifier{"dict_senses"}, []string{"word", "rank", "lemma", "pos", "definition", "examples", "synonyms"},
		pgx.CopyFromFunc(func() ([]any, error) {
			for ei < len(entries) {
				e := entries[ei]
				if si == -1 {
					for _, f := range e.forms {
						fs.add(Key(f), Key(e.lemma))
					}
				}
				si++
				if si >= len(e.synsets) {
					ei, si = ei+1, -1
					continue
				}
				ss, ok := synsets[e.synsets[si]]
				if !ok || ss.definition == "" {
					continue
				}
				key := Key(e.lemma)
				if key == "" || len(key) > MaxKey {
					continue
				}
				syn := []string{}
				for _, m := range ss.members {
					if l := lemmas[m]; m != e.id && l != "" && !strings.EqualFold(l, e.lemma) && !slices.Contains(syn, l) && len(syn) < maxSynonyms {
						syn = append(syn, l)
					}
				}
				ex := []string{}
				if len(ss.examples) > 0 {
					ex = ss.examples[:min(len(ss.examples), maxExamples)]
				}
				pos := wnPOS[e.pos]
				if pos == "" {
					pos = "other"
				}
				return []any{key, rank.next(key), e.lemma, pos, ss.definition, ex, syn}, nil
			}
			return nil, nil
		}))
	if err != nil {
		return fmt.Errorf("WordNet: writing senses: %w", err)
	}
	st.Senses = n
	st.Forms, err = fs.copy(ctx, tx)
	return err
}

// readWordNet reads the entries in file order and the synsets by id.
func readWordNet(r io.Reader) ([]wnEntry, map[string]*wnSynset, string, error) {
	d := xml.NewDecoder(r)
	// The file declares a DTD by its address; nothing is fetched.
	d.Strict = true
	var (
		entries []wnEntry
		synsets = map[string]*wnSynset{}
		version string
		entry   *wnEntry
		synset  *wnSynset
		text    *strings.Builder
		into    func(string)
	)
	attr := func(se xml.StartElement, name string) string {
		for _, a := range se.Attr {
			if a.Name.Local == name {
				return a.Value
			}
		}
		return ""
	}
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, "", fmt.Errorf("WordNet: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Lexicon":
				if attr(t, "language") != "en" {
					return nil, nil, "", errors.New("WordNet: not an English lexicon")
				}
				version = attr(t, "version")
			case "LexicalEntry":
				entries = append(entries, wnEntry{id: attr(t, "id")})
				entry = &entries[len(entries)-1]
			case "Lemma":
				if entry != nil {
					entry.lemma, entry.pos = attr(t, "writtenForm"), attr(t, "partOfSpeech")
				}
			case "Form":
				if entry != nil {
					entry.forms = append(entry.forms, attr(t, "writtenForm"))
				}
			case "Sense":
				if entry != nil {
					entry.synsets = append(entry.synsets, attr(t, "synset"))
				}
			case "Synset":
				synset = &wnSynset{members: strings.Fields(attr(t, "members"))}
				synsets[attr(t, "id")] = synset
			case "Definition":
				if synset != nil && synset.definition == "" {
					text = &strings.Builder{}
					s := synset
					into = func(v string) { s.definition = v }
				}
			case "Example":
				if synset != nil {
					text = &strings.Builder{}
					s := synset
					into = func(v string) { s.examples = append(s.examples, v) }
				}
			}
		case xml.CharData:
			if text != nil {
				text.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "LexicalEntry":
				entry = nil
			case "Synset":
				synset = nil
			case "Definition", "Example":
				if text != nil {
					into(strings.Join(strings.Fields(text.String()), " "))
					text, into = nil, nil
				}
			}
		}
	}
	if len(entries) == 0 {
		return nil, nil, "", errors.New("WordNet: no entries in the file")
	}
	return entries, synsets, version, nil
}
