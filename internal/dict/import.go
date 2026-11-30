package dict

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"io"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// Sources an import can be: WordNet, and one Wiktionary extract per
// language (kaikki.org's English, Spanish and French dictionaries).
const (
	SourceWordNet      = "wordnet"
	SourceWiktionaryEN = "wiktionary-en"
	SourceWiktionaryES = "wiktionary-es"
	SourceWiktionaryFR = "wiktionary-fr"
)

// SourceNames are the sources in the order `hearth dict` lists them.
var SourceNames = []string{SourceWordNet, SourceWiktionaryEN, SourceWiktionaryES, SourceWiktionaryFR}

// Stats is what an import wrote.
type Stats struct {
	Source       string
	Version      string
	SHA256       string
	Senses       int64
	Translations int64
	Forms        int64
}

// Import replaces one source's rows with what r holds: WordNet's WN-LMF
// XML, or a kaikki.org JSON Lines extract (either may be gzipped as
// published). Everything happens in one transaction, so readers see the
// old dictionary until the new one is whole; a failed import leaves the
// old one. version names the edition (WordNet's file names its own and
// overrides it; kaikki's files do not, so it is required for them).
//
// Rows go in by COPY, streamed as the file is read, so memory stays flat
// on the 3.4 GB English extract: only the forms (small rows, kept as
// compact strings) wait for the end of the file.
func (s *Service) Import(ctx context.Context, source, version string, r io.Reader) (Stats, error) {
	if !slices.Contains(SourceNames, source) {
		return Stats{}, fmt.Errorf("unknown source %q (%s)", source, strings.Join(SourceNames, ", "))
	}
	if source != SourceWordNet && version == "" {
		return Stats{}, errors.New("a Wiktionary extract names no edition: give its date as the version")
	}
	in, sum, err := open(r)
	if err != nil {
		return Stats{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Stats{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after Commit it does nothing
	st := Stats{Source: source, Version: version}
	if source == SourceWordNet {
		err = importWordNet(ctx, tx, in.r, &st)
	} else {
		err = importWiktionary(ctx, tx, strings.TrimPrefix(source, "wiktionary-"), in.r, &st)
	}
	if err != nil {
		return Stats{}, err
	}
	// The whole file is hashed, also what the parser did not need to read
	// (WordNet's closing tags).
	if _, err := io.Copy(io.Discard, in.raw); err != nil {
		return Stats{}, err
	}
	st.SHA256 = hex.EncodeToString(sum.Sum(nil))
	entries := st.Senses + st.Translations
	if err := store.New(tx).DictSetSource(ctx, store.DictSetSourceParams{Source: source, Version: st.Version, Sha256: st.SHA256, Entries: entries}); err != nil {
		return Stats{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Stats{}, err
	}
	// Fresh statistics for the planner, so the first lookups use the
	// indexes as the bench measured.
	_, err = s.pool.Exec(ctx, "ANALYZE dict_senses, dict_translations, dict_forms")
	return st, err
}

// input is a file being read: r is its content (unzipped when it was
// gzipped), raw what is left of its bytes as given.
type input struct {
	r   io.Reader
	raw io.Reader
}

// open hashes everything read from r and unzips it when it starts with
// gzip's magic bytes.
func open(r io.Reader) (input, hash.Hash, error) {
	sum := sha256.New()
	raw := bufio.NewReaderSize(io.TeeReader(r, sum), 1<<20)
	magic, err := raw.Peek(2)
	if err != nil {
		return input{}, nil, fmt.Errorf("reading the file: %w", err)
	}
	if magic[0] != 0x1f || magic[1] != 0x8b {
		return input{r: raw, raw: raw}, sum, nil
	}
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return input{}, nil, err
	}
	return input{r: gz, raw: raw}, sum, nil
}

// forms collects (form, headword) pairs of one language for the end of
// an import, each pair once: as two strings in one growing buffer (a
// million Spanish verb forms take some 30 MB), with a 64-bit hash of each
// pair to drop repeats.
type forms struct {
	lang   string
	buf    []string
	seen   map[uint64]struct{}
	source string
}

func newForms(lang, source string) *forms {
	return &forms{lang: lang, source: source, seen: map[uint64]struct{}{}}
}

// add keeps form as a form of lemma, both keys already. A form that is
// its own headword, or too long to be looked up, is not kept.
func (f *forms) add(form, lemma string) {
	if form == "" || lemma == "" || form == lemma || len(form) > MaxKey || len(lemma) > MaxKey {
		return
	}
	h := fnv.New64a()
	h.Write([]byte(form))
	h.Write([]byte{0})
	h.Write([]byte(lemma))
	k := h.Sum64()
	if _, ok := f.seen[k]; ok {
		return
	}
	f.seen[k] = struct{}{}
	f.buf = append(f.buf, form+"\x00"+lemma)
}

// copy writes the forms kept.
func (f *forms) copy(ctx context.Context, tx pgx.Tx) (int64, error) {
	i := -1
	return tx.CopyFrom(ctx, pgx.Identifier{"dict_forms"}, []string{"lang", "form", "lemma", "source"},
		pgx.CopyFromFunc(func() ([]any, error) {
			i++
			if i >= len(f.buf) {
				return nil, nil
			}
			form, lemma, _ := strings.Cut(f.buf[i], "\x00")
			return []any{f.lang, form, lemma, f.source}, nil
		}))
}

// ranks numbers each key's rows in the order they come.
type ranks map[string]int32

func (r ranks) next(key string) int32 {
	n := r[key]
	r[key] = n + 1
	return n
}
