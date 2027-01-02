package dict

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/testenv"
)

func TestKey(t *testing.T) {
	for in, want := range map[string]string{
		"Dog":       "dog",
		"  dog,  ":  "dog",
		"“Palace”":  "palace",
		"dog’s":     "dog's",
		"look  Up!": "look up",
		"(quick)":   "quick",
		"Café":     "café",
		"—":         "",
	} {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGuesses(t *testing.T) {
	for in, want := range map[string]string{
		"dogs":          "dog",
		"boxes":         "box",
		"difficulties":  "difficulty",
		"jumped":        "jump",
		"hoping":        "hope",
		"quickest":      "quick",
		"dog's":         "dog",
		"dogs'":         "dogs",
		"running shoes": "running shoe",
	} {
		if g := guesses(in); !slices.Contains(g, want) {
			t.Errorf("guesses(%q) = %q, want it to hold %q", in, g, want)
		}
	}
	if g := guesses("a"); len(g) != 0 {
		t.Errorf("guesses of a one-letter word: %q", g)
	}
}

// load imports the test dictionaries (testdata: made-up definitions in
// WordNet's and kaikki's layouts), the English extract gzipped as
// published.
func load(t testing.TB, s *Service) {
	t.Helper()
	ctx := context.Background()
	for _, f := range []struct{ source, file string }{
		{SourceWordNet, "wordnet.xml"}, {SourceWiktionaryEN, "kaikki-en.jsonl"}, {SourceWiktionaryES, "kaikki-es.jsonl"}, {SourceWiktionaryFR, "kaikki-fr.jsonl"},
	} {
		b, err := os.ReadFile("testdata/" + f.file)
		if err != nil {
			t.Fatal(err)
		}
		if f.source == SourceWiktionaryEN {
			var z bytes.Buffer
			w := gzip.NewWriter(&z)
			_, _ = w.Write(b)
			_ = w.Close()
			b = z.Bytes()
		}
		if _, err := s.Import(ctx, f.source, "2026-test", bytes.NewReader(b)); err != nil {
			t.Fatalf("%s: %v", f.source, err)
		}
	}
}

// defs are a result's senses as "lemma pos: definition".
func defs(r WordLookup) []string {
	var out []string
	for _, s := range r.Senses {
		out = append(out, s.Lemma+" "+s.POS+": "+s.Definition)
	}
	return out
}

// tr are a result's translations, each one's words joined.
func tr(r WordLookup) []string {
	var out []string
	for _, t := range r.Translations {
		out = append(out, strings.Join(t.Words, ","))
	}
	return out
}

// TestImportAndLookup: the four imports, then lookups of headwords,
// inflected forms (WordNet's irregular forms, Wiktionary's form-of
// entries and tables, the guessed regular ones), set phrases, words in a
// book's own language, and phrases too long to be words.
func TestImportAndLookup(t *testing.T) {
	s := New(testenv.Postgres(t))
	ctx := context.Background()
	load(t, s)

	srcs, err := s.Sources(ctx)
	if err != nil || len(srcs) != 4 {
		t.Fatalf("sources %v %v", srcs, err)
	}
	if srcs[0].Source != SourceWiktionaryEN || srcs[3].Source != SourceWordNet || srcs[3].Version != "test-1" || len(srcs[3].SHA256) != 64 {
		t.Errorf("sources %+v", srcs)
	}

	r, err := s.Lookup(ctx, "Dog,", "", "es")
	if err != nil {
		t.Fatal(err)
	}
	if r.Phrase || r.Word != "dog" {
		t.Errorf("dog: %+v", r)
	}
	if got := defs(r); len(got) != 3 || !strings.HasPrefix(got[0], "dog noun: a domesticated") || !strings.HasPrefix(got[2], "dog verb:") {
		t.Errorf("dog's senses: %q", got)
	}
	if !slices.Contains(r.Senses[0].Synonyms, "domestic dog") || len(r.Senses[0].Examples) != 2 {
		t.Errorf("dog's first sense: %+v", r.Senses[0])
	}
	if got := tr(r); !slices.Equal(got, []string{"perro,can", "perseguir"}) {
		t.Errorf("dog in Spanish: %q", got)
	}
	if r.Translations[0].Sense != "animal" || r.Translations[0].POS != "noun" {
		t.Errorf("dog's first translation: %+v", r.Translations[0])
	}

	for _, c := range []struct{ q, from, to, def, word string }{
		{"ran", "", "fr", "run verb: to move on foot", "courir"},     // WordNet's and Wiktionary's forms
		{"running", "", "es", "run verb: to move on foot", "correr"}, // WordNet's form
		{"geese", "", "es", "goose noun:", ""},                       // WordNet's form only
		{"jumps", "", "fr", "jump verb:", "sauter"},                  // guessed, and Wiktionary's table
		{"difficulties", "", "es", "difficulty noun:", ""},           // guessed
		{"dogs'", "", "fr", "dog noun:", "chien"},                    // a possessive
		{"Look up", "", "es", "look up verb:", ""},                   // a set phrase
		{"rome", "", "es", "Rome noun:", ""},                         // a capital in the headword
		{"perros", "es", "en", "", "dog"},                            // a Spanish book
		{"corriendo", "es", "en", "", "to run"},                      // a Spanish form-of entry
		{"casas", "", "en", "", "house"},                             // a PDF: Spanish or French into English
		{"mangé", "fr", "en", "", "to eat"},                          // French
		{"chiens", "", "en", "", "dog"},                              // French in a PDF
	} {
		r, err := s.Lookup(ctx, c.q, c.from, c.to)
		if err != nil {
			t.Fatalf("%s: %v", c.q, err)
		}
		d := defs(r)
		if (c.def == "") != (len(d) == 0) || (c.def != "" && !strings.HasPrefix(d[0], c.def)) {
			t.Errorf("%s: senses %q, want %q first", c.q, d, c.def)
		}
		w := tr(r)
		if (c.word == "") != (len(w) == 0) || (c.word != "" && w[0] != c.word) {
			t.Errorf("%s into %s: %q, want %q first", c.q, c.to, w, c.word)
		}
	}

	// The note in brackets is apart from the words.
	r, _ = s.Lookup(ctx, "perro", "es", "en")
	if len(r.Translations) != 2 || r.Translations[0].Sense != "a domesticated animal kept as a pet or for work" || r.Translations[1].Words[0] != "lazy person" {
		t.Errorf("perro: %+v", r.Translations)
	}
	// An English word into English needs no translation; a Spanish word
	// has no English definitions.
	if r, _ := s.Lookup(ctx, "dog", "en", "en"); len(r.Translations) != 0 || len(r.Senses) == 0 {
		t.Errorf("dog into English: %+v", r)
	}
	// A variant spelling is not a form; Hund (German) was not kept.
	for _, q := range []string{"dawg", "hund"} {
		if r, _ := s.Lookup(ctx, q, "", "es"); len(r.Senses)+len(r.Translations) != 0 {
			t.Errorf("%s: %+v", q, r)
		}
	}
	// Longer than a set phrase: a phrase to translate, nothing looked up.
	r, err = s.Lookup(ctx, "the quick brown fox jumps over the lazy dog", "", "es")
	if err != nil || !r.Phrase || len(r.Senses) != 0 {
		t.Errorf("a sentence: %+v %v", r, err)
	}
	if _, err := s.Lookup(ctx, "dog", "de", "es"); err == nil {
		t.Error("German was taken")
	}
}

// TestImportReplaces: importing a source again replaces its rows alone,
// and an import that fails leaves the dictionary as it was.
func TestImportReplaces(t *testing.T) {
	s := New(testenv.Postgres(t))
	ctx := context.Background()
	load(t, s)
	small := `{"word": "casa", "pos": "noun", "lang_code": "es", "senses": [{"glosses": ["dwelling"]}]}` + "\n"
	st, err := s.Import(ctx, SourceWiktionaryES, "2026-second", strings.NewReader(small))
	if err != nil || st.Translations != 1 || st.Forms != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if r, _ := s.Lookup(ctx, "casa", "es", "en"); !slices.Equal(tr(r), []string{"dwelling"}) {
		t.Errorf("casa after: %q", tr(r))
	}
	if r, _ := s.Lookup(ctx, "perros", "es", "en"); len(r.Translations) != 0 {
		t.Errorf("the old Spanish rows stayed: %+v", r)
	}
	// French and English untouched.
	if r, _ := s.Lookup(ctx, "mangé", "fr", "en"); !slices.Equal(tr(r), []string{"to eat"}) {
		t.Errorf("French after: %q", tr(r))
	}
	if r, _ := s.Lookup(ctx, "ran", "", "es"); len(r.Senses) == 0 || len(r.Translations) == 0 {
		t.Errorf("English after: %+v", r)
	}
	// A broken file: refused, the second edition kept.
	if _, err := s.Import(ctx, SourceWiktionaryES, "2026-third", strings.NewReader(small+"{broken\n")); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("a broken file: %v", err)
	}
	if r, _ := s.Lookup(ctx, "casa", "es", "en"); !slices.Equal(tr(r), []string{"dwelling"}) {
		t.Errorf("casa after a failed import: %q", tr(r))
	}
	// Another language's file: refused, the second edition kept.
	if _, err := s.Import(ctx, SourceWiktionaryES, "2026-third", strings.NewReader(strings.ReplaceAll(small, `"es"`, `"fr"`))); err == nil {
		t.Fatal("the French file taken for Spanish")
	}
	if r, _ := s.Lookup(ctx, "casa", "es", "en"); !slices.Equal(tr(r), []string{"dwelling"}) {
		t.Errorf("casa after another language's file: %q", tr(r))
	}
	srcs, _ := s.Sources(ctx)
	if i := slices.IndexFunc(srcs, func(x Dictionary) bool { return x.Source == SourceWiktionaryES }); srcs[i].Version != "2026-second" {
		t.Errorf("version after a failed import: %+v", srcs[i])
	}
	// A Wiktionary extract needs its edition named; an unknown source is refused.
	if _, err := s.Import(ctx, SourceWiktionaryFR, "", strings.NewReader(small)); err == nil {
		t.Error("no version taken")
	}
	if _, err := s.Import(ctx, "wiktionary-de", "x", strings.NewReader(small)); err == nil {
		t.Error("an unknown source taken")
	}
}

// TestLookupBudget holds a lookup to its budget, p95 under 20 ms on the
// server, on tables the size of the real dictionaries (2025 WordNet and
// the 2026 Wiktionary extracts: 185,000 senses, 470,000 translations,
// 2,000,000 forms), made up here. The words looked up are a mix of
// headwords, forms, misses and set phrases, each a fresh key.
func TestLookupBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	pool := testenv.Postgres(t)
	s := New(pool)
	ctx := context.Background()
	const senses, trans, forms = 185_000, 470_000, 2_000_000
	word := func(i int) string { return fmt.Sprintf("w%07d", i) }
	copyRows := func(table string, cols []string, n int, row func(i int) []any) {
		i := -1
		if _, err := pool.CopyFrom(ctx, pgx.Identifier{table}, cols, pgx.CopyFromFunc(func() ([]any, error) {
			if i++; i >= n {
				return nil, nil
			}
			return row(i), nil
		})); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	copyRows("dict_senses", []string{"word", "rank", "lemma", "pos", "definition", "examples", "synonyms"}, senses, func(i int) []any {
		return []any{word(i / 2), int32(i % 2), word(i / 2), "noun", "a made-up definition of some length to weigh the row as a real one does", []string{"an example of it in use"}, []string{"syn"}}
	})
	copyRows("dict_translations", []string{"src", "dst", "word", "rank", "lemma", "pos", "sense", "words"}, trans, func(i int) []any {
		src, dst := "en", []string{"es", "fr"}[i%2]
		if i%3 == 0 {
			src, dst = []string{"es", "fr"}[i%2], "en"
		}
		return []any{src, dst, word(i / 4), int32(i), word(i / 4), "noun", "a sense", []string{"palabra", "otra"}}
	})
	copyRows("dict_forms", []string{"lang", "form", "lemma", "source"}, forms, func(i int) []any {
		return []any{[]string{"en", "es", "fr"}[i%3], fmt.Sprintf("f%07d", i), word(i % 100_000), "wiktionary-en"}
	})
	if _, err := pool.Exec(ctx, "ANALYZE dict_senses, dict_translations, dict_forms"); err != nil {
		t.Fatal(err)
	}
	t.Logf("tables made in %s", time.Since(start).Round(time.Millisecond))

	const n = 600
	took := make([]time.Duration, 0, n)
	for i := range n {
		var q string
		switch i % 4 {
		case 0:
			q = word(i * 97 % 90_000) // a headword with senses and translations
		case 1:
			q = fmt.Sprintf("f%07d", i*3301%forms) // a form
		case 2:
			q = word(i*89%90_000) + "s" // a guess of the rules
		default:
			q = "no such words here" // a miss of four words
		}
		t0 := time.Now()
		if _, err := s.Lookup(ctx, q, "", []string{"es", "fr", "en"}[i%3]); err != nil {
			t.Fatal(err)
		}
		took = append(took, time.Since(t0))
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	p50, p95 := took[n/2], took[n*95/100]
	t.Logf("lookup p50 %s, p95 %s over %d", p50, p95, n)
	if p95 > 20*time.Millisecond {
		t.Errorf("lookup p95 %s, budget 20 ms", p95)
	}
}
