package bibfmt

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"hearth/internal/csl"
)

// Names arrive as "Family, Given" (RIS, EndNote, MEDLINE's FAU) or in
// BibTeX's three forms ("First von Last", "von Last, First", "von Last,
// Jr, First"). Particles ("van der", "de la") go to CSL's
// non-dropping-particle so a style can sort and print them its own way;
// "Jr."-like suffixes go to Suffix; a name with no given part is an
// organisation (Literal), as Zotero reads RIS and BibTeX.

// suffixes are the generational suffixes recognised in a name's comma
// parts ("Smith, John, Jr.").
var suffixes = map[string]bool{"jr": true, "jr.": true, "sr": true, "sr.": true, "ii": true, "iii": true, "iv": true, "v": true, "2nd": true, "3rd": true}

func isSuffix(s string) bool { return suffixes[strings.ToLower(strings.TrimSpace(s))] }

// parseNameComma reads "Family, Given" or "Family, Given, Suffix" (also
// "Family, Suffix, Given"); a name without a comma is an organisation.
func parseNameComma(s string) csl.Name {
	s = oneLine(s)
	if s == "" {
		return csl.Name{}
	}
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if len(parts) == 1 || strings.Join(parts[1:], "") == "" {
		return csl.Name{Literal: strings.TrimSpace(parts[0])}
	}
	n := csl.Name{}
	n.NonDroppingParticle, n.Family = splitParticle(parts[0])
	rest := parts[1:]
	switch {
	case len(rest) >= 2 && isSuffix(rest[len(rest)-1]):
		n.Suffix = rest[len(rest)-1]
		rest = rest[:len(rest)-1]
	case len(rest) >= 2 && isSuffix(rest[0]):
		n.Suffix = rest[0]
		rest = rest[1:]
	}
	n.Given = strings.Join(rest, ", ")
	return n
}

// parseNameInitials reads the "Family Initials" form ("Smith JA",
// "van Maris AJA", "De Souza A.B."): MEDLINE's AU, Scopus's Authors and
// old Web of Science records write names so, with the initials last.
func parseNameInitials(s string) csl.Name {
	s = oneLine(s)
	i := strings.LastIndexByte(s, ' ')
	if i < 0 {
		return csl.Name{Literal: s}
	}
	return csl.Name{Family: s[:i], Given: s[i+1:]}
}

// commaNames says whether every line of a list of names, one a line,
// has a comma, so the list is in the "Family, Given" form the shared
// table reads (tagged.go) and needs no rewriting: the usual case, and
// checking is far cheaper than parsing each name twice.
func commaNames(val string) bool {
	for val != "" {
		line, rest, _ := strings.Cut(val, "\n")
		if strings.IndexByte(line, ',') < 0 && strings.TrimSpace(line) != "" {
			return false
		}
		val = rest
	}
	return true
}

// parseNameWritten reads a name as people write it, "Given Family" or
// "Given van der Family" (Refer files without a comma), or "Family,
// Given" when it has a comma. A single word is an organisation, as
// parseNameComma reads a name without a given part.
func parseNameWritten(s string) csl.Name {
	if strings.Contains(s, ",") {
		return parseNameComma(s)
	}
	words := strings.Fields(s)
	if len(words) < 2 {
		return csl.Name{Literal: strings.Join(words, " ")}
	}
	last := len(words) - 1
	first := last
	for first > 1 && startsLower(words[first-1]) {
		first--
	}
	return csl.Name{
		Given:               strings.Join(words[:first], " "),
		NonDroppingParticle: strings.Join(words[first:last], " "),
		Family:              words[last],
	}
}

// dropBracketed drops the bracketed part of a name, which exports use
// for what is not the name: Web of Science's e-mail addresses ("Smith,
// Ann (ann@x.org)"), Scopus's author ids ("Smith, Ann (5719...)").
func dropBracketed(s string) string {
	i := strings.IndexByte(s, '(')
	if i <= 0 {
		return s
	}
	j := strings.IndexByte(s[i:], ')')
	if j < 0 {
		return s
	}
	return strings.TrimSpace(s[:i] + s[i+j+1:])
}

// splitParticle splits leading lower-case words off a family name: "van
// der Berg" is ("van der", "Berg"). The last word always stays the
// family name.
func splitParticle(family string) (particle, rest string) {
	words := strings.Fields(family)
	i := 0
	for i < len(words)-1 && startsLower(words[i]) {
		i++
	}
	return strings.Join(words[:i], " "), strings.Join(words[i:], " ")
}

// startsLower says whether a word's first letter is lower case.
func startsLower(w string) bool {
	for _, r := range w {
		if unicode.IsLetter(r) {
			return unicode.IsLower(r)
		}
	}
	return false
}

// formatNameComma is n as "Family, Given[, Suffix]" (RIS, EndNote); an
// organisation as written.
func formatNameComma(n csl.Name) string {
	if n.Literal != "" {
		return n.Literal
	}
	fam := strings.TrimSpace(n.NonDroppingParticle + " " + n.Family)
	if n.Given == "" {
		return fam
	}
	s := fam + ", " + n.Given
	if n.Suffix != "" {
		s += ", " + n.Suffix
	}
	return s
}

// parseNameBibTeX reads one BibTeX name from its source text (still in
// LaTeX). A name wholly in braces ({World Health Organization}) or of a
// single word is an organisation.
func parseNameBibTeX(src string) csl.Name {
	src = strings.TrimSpace(src)
	if src == "" {
		return csl.Name{}
	}
	if wholeBraced(src) {
		return csl.Name{Literal: oneLine(decodeLaTeX(src))}
	}
	parts := splitTopLevel(src, ',')
	dec := func(s string) string { return oneLine(decodeLaTeX(s)) }
	var n csl.Name
	switch {
	case len(parts) == 1:
		words := bibWords(parts[0])
		if len(words) == 0 {
			return csl.Name{} // only "~" or a stray brace
		}
		if len(words) == 1 {
			return csl.Name{Literal: dec(words[0])}
		}
		// "First von Last": von runs from the first lower-case word to
		// the last lower-case word before the final word.
		first, last := -1, -1
		for i, w := range words[:len(words)-1] {
			if bibLower(w) {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		if first < 0 || allLower(words) {
			n.Given, n.Family = dec(strings.Join(words[:len(words)-1], " ")), dec(words[len(words)-1])
		} else {
			n.Given = dec(strings.Join(words[:first], " "))
			n.NonDroppingParticle = dec(strings.Join(words[first:last+1], " "))
			n.Family = dec(strings.Join(words[last+1:], " "))
		}
	default:
		// "von Last, First" or "von Last, Jr, First".
		words := bibWords(parts[0])
		i := 0
		for i < len(words)-1 && bibLower(words[i]) {
			i++
		}
		n.NonDroppingParticle, n.Family = dec(strings.Join(words[:i], " ")), dec(strings.Join(words[i:], " "))
		n.Given = dec(parts[len(parts)-1])
		if len(parts) >= 3 {
			n.Suffix = dec(strings.Join(parts[1:len(parts)-1], ", "))
		}
	}
	if n.Given == "" && n.NonDroppingParticle == "" && n.Suffix == "" {
		return csl.Name{Literal: n.Family}
	}
	return n
}

// bibWords splits a name part into words at top-level white space; a
// braced group is part of its word.
func bibWords(s string) []string {
	var words []string
	depth, start := 0, -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			if start < 0 {
				start = i
			}
			i++
		case c == '{':
			depth++
			if start < 0 {
				start = i
			}
		case c == '}':
			depth--
		case (c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '~') && depth <= 0:
			if start >= 0 {
				words = append(words, s[start:i])
				start = -1
			}
		default:
			if start < 0 {
				start = i
			}
		}
	}
	if start >= 0 {
		words = append(words, s[start:])
	}
	return words
}

// bibLower is BibTeX's test for a "von" word: its first letter at brace
// level 0 is lower case. A word starting with a brace group counts as
// upper case unless the group is an accent command (BibTeX's "special
// character", {\'e}cole), which takes the case of its letter.
func bibLower(w string) bool {
	if strings.HasPrefix(w, "{\\") {
		return startsLower(decodeLaTeX(w))
	}
	if strings.HasPrefix(w, "{") {
		return false
	}
	r, _ := utf8.DecodeRuneInString(decodeLaTeX(w))
	return unicode.IsLower(r)
}

// allLower says whether every word of a name is lower case
// ("sudhin jacob"): then it is read as given and family name, as Zotero
// reads it, not as a name that is all "von".
func allLower(words []string) bool {
	for _, w := range words {
		if !bibLower(w) {
			return false
		}
	}
	return true
}

// formatNameBibTeX is n in BibTeX's "von Last, Jr, First" form, LaTeX-
// escaped; an organisation in braces so BibTeX keeps it whole.
func formatNameBibTeX(n csl.Name) string {
	if n.Literal != "" {
		return "{" + encodeLaTeX(n.Literal) + "}"
	}
	part := func(s string) string {
		s = encodeLaTeX(s)
		if strings.Contains(s, ",") {
			return "{" + s + "}"
		}
		return protectAnd(s)
	}
	last := part(n.Family)
	if n.NonDroppingParticle != "" {
		last = part(n.NonDroppingParticle) + " " + last
	}
	if n.Given == "" && n.Suffix == "" {
		return last
	}
	if n.Suffix != "" {
		return last + ", " + part(n.Suffix) + ", " + part(n.Given)
	}
	return last + ", " + part(n.Given)
}

// protectAnd braces the word "and" inside a name, which BibTeX would
// otherwise read as the separator between two names.
func protectAnd(s string) string {
	words := strings.Split(s, " ")
	for i, w := range words {
		if strings.EqualFold(w, "and") {
			words[i] = "{" + w + "}"
		}
	}
	return strings.Join(words, " ")
}

// wholeBraced says whether s is one brace group from its first to its
// last character.
func wholeBraced(s string) bool {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 && i != len(s)-1 {
				return false
			}
		}
	}
	return true
}

// splitTopLevel splits s at sep where sep is outside braces.
func splitTopLevel(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// splitBibNames splits an author list at the word "and" outside braces.
func splitBibNames(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
		default:
			if depth == 0 && isSpace(s[i]) && i+4 < len(s) && strings.EqualFold(s[i+1:i+4], "and") && isSpace(s[i+4]) {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 5
				i += 4
			}
		}
	}
	out = append(out, strings.TrimSpace(s[start:]))
	names := out[:0]
	for _, n := range out {
		if n != "" {
			names = append(names, n)
		}
	}
	return names
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
