package dict

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// MaxWords and MaxKey bound what is looked up as a word or a set phrase
// ("look up", "ice cream"); a longer selection is a phrase to translate.
const (
	MaxWords = 4
	MaxKey   = 64
)

// Key is the form a word is stored and looked up under: NFC, lower case,
// typographic apostrophes as ', the punctuation around it gone (a word
// selected with its comma or quotes) and one space between words. The
// importers and Lookup both use it, so the two always agree.
func Key(s string) string {
	s = norm.NFC.String(s)
	s = strings.NewReplacer("’", "'", "‘", "'", "ʼ", "'", " ", " ").Replace(s)
	s = strings.Join(strings.Fields(strings.ToLower(s)), " ")
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) })
}

// words counts a key's words.
func words(key string) int {
	if key == "" {
		return 0
	}
	return strings.Count(key, " ") + 1
}

// rule is one of WordNet's detachment rules (its morphy): a suffix and
// what replaces it.
type rule struct{ suffix, with string }

// englishRules are WordNet's own, for nouns, verbs and adjectives
// together: "dogs" to "dog", "boxes" to "box", "tried" to "try",
// "biggest" to "big". Irregular forms ("ran", "geese") and doubled
// consonants ("running") come from the forms table instead.
var englishRules = []rule{
	{"s", ""}, {"ses", "s"}, {"xes", "x"}, {"zes", "z"}, {"ches", "ch"}, {"shes", "sh"}, {"men", "man"}, {"ies", "y"},
	{"es", "e"}, {"es", ""}, {"ed", "e"}, {"ed", ""}, {"ing", "e"}, {"ing", ""},
	{"er", ""}, {"est", ""}, {"er", "e"}, {"est", "e"},
}

// guesses are the headwords an English key may be a form of, by the
// rules above, applied to its last word ("looks up" is not "look up";
// "running shoes" is "running shoe"). Only keys that are in the
// dictionary find anything, so a wrong guess costs nothing but an index
// probe. A possessive ("dog's", "dogs'") is its word.
func guesses(key string) []string {
	out := []string{}
	add := func(s string) {
		if s != "" && s != key && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	base := key
	if b, ok := strings.CutSuffix(key, "'s"); ok {
		base = b
		add(b)
	} else if b, ok := strings.CutSuffix(key, "s'"); ok {
		base = b + "s"
		add(base)
	}
	head, last := "", base
	if i := strings.LastIndexByte(base, ' '); i >= 0 {
		head, last = base[:i+1], base[i+1:]
	}
	for _, r := range englishRules {
		if stem, ok := strings.CutSuffix(last, r.suffix); ok && len(stem) >= 2 {
			add(head + stem + r.with)
		}
	}
	return out
}
