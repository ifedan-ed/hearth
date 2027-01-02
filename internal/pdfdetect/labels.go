package pdfdetect

// The words that name a place to sign or fill, and the parties a place
// can belong to.
//
// Languages: English in full; German, French, Spanish and Portuguese for
// the few words that matter most (signature, date, name, initials),
// because they are single, unambiguous words in those languages and cost
// nothing to match. Other languages are not covered (docs/decisions.md).

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// label is a match of a place word in a line.
type label struct {
	kind string
	// start and end are where the matched words begin and end, as
	// indexes of the line's characters (the place starts after them on
	// the same line).
	start, end int
	// strong: a word that is nearly always a label ("Signature",
	// "Print name", "Initials"), not one also common in running text
	// ("signed", "date").
	strong bool
}

// pattern is one word or phrase to look for.
type pattern struct {
	kind   string
	re     *regexp.Regexp
	strong bool
}

// patterns, most specific first: where two match the same words, the
// earlier wins.
// Every pattern is matched against the line in lower case with runs of
// spaces made one.
var patterns = func() []pattern {
	// word wraps alternatives so they match whole words in any script
	// (regexp's \b knows only ASCII letters, and "signé" ends in one it
	// does not).
	word := func(expr string) string { return `(?:^|[^\p{L}\p{N}])(?:` + expr + `)(?:[^\p{L}\p{N}]|$)` }
	p := func(kind string, strong bool, expr string) pattern {
		return pattern{kind: kind, strong: strong, re: regexp.MustCompile(expr)}
	}
	return []pattern{
		p(KindInitials, true, word(`initials?( here)?|initiales|paraphe|iniciales|rubrica`)),
		p(KindName, true, word(`title and name|name and title|print(ed)? name|print or type name|name \(print(ed)?\)|full name|your name|name in (block )?capitals|nom et prénom|nombre y apellidos|name, vorname`)),
		p(KindSignature, true, word(`signature|sign here|unterschrift|firma|assinatura|signé`)),
		p(KindSignature, false, `^(signed|sign)\b`),
		p(KindDate, false, word(`date|dated|datum|fecha|ort,? datum|fait le`)),
		// French "Fait à ____, le ____": the place, then the date.
		p(KindText, false, `^fait à`),
		p(KindDate, false, `,\s*le(?:[^\p{L}]|$)`),
		p(KindName, false, `^(name|nom|nombre|nome)(?:[^\p{L}]|$)`),
	}
}()

// notALabel are phrases that contain a place word but name no place.
// A question about one's name ("Does your name match the name on your
// social security card?", the W-4's) asks for a tick, not a name: read
// from a scan its line is cut short and looked like a label.
var notALabel = regexp.MustCompile(`\b(section|middle initial|first initial|(does|do|did|is|has) your name|electronic signature|digital signature|signature card|signature authority|signature requirements?|date of (issue|expiry)|due date|effective date|expiration date|update(d)? date|revised|rev\.|catalog|cat\. no|omb no|form \S+ \(rev)\b`)

// signingDate says whether a date label is the date of signing, from
// the words before and after it in its label: "Date", "Date signed",
// "Signature and date", "Date (mm/dd/yyyy)" are; "Requested Lease Start
// Date", "Date of birth" and a table's "Date Rented" are answers of
// their own, which a person fills in from what they know (and which
// must not default to today), so they are left alone.
func signingDate(before, after string) bool {
	for _, w := range strings.Fields(before) {
		if !dateLead.MatchString(w) {
			return false
		}
	}
	if f := strings.Fields(after); len(f) > 0 && !dateTail.MatchString(f[0]) {
		return false
	}
	return true
}

var (
	// dateLead: what may come before "date" in a signing date's label
	// (numbering, "signature and", "today's"), and the dot left of a
	// leader of an odd number of dots ("Signature: ..... Date:", whose
	// leader normalise takes in pairs).
	dateLead = regexp.MustCompile(`^(\(?[0-9a-z]{1,3}[.)]|signature|signed|and|&|/|today'?s|today’s|ort,?|et|y|e|und|-|–|[.:]+)$`)
	// dateTail: what may follow it ("signed", a format in brackets,
	// punctuation).
	dateTail = regexp.MustCompile(`^(signed|of signature|[(:/.,\-–].*|\d.*)$`)
)

// maxLabelWords is the longest line read as a label: labels are short;
// a sentence that mentions a signature is not a place to sign.
const maxLabelWords = 8

// maxLabelLine is the longest line looked at for labels, in bytes, its dot
// leaders and the spaces between two labels included. The search costs the
// square of a line's labels, and a made-up PDF can have one line of
// megabytes.
const maxLabelLine = 4000

// normalise lowers a line, makes runs of spaces one, and drops the
// underscores and dot leaders a label may be followed by.
func normalise(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if r == '_' || r == '…' || unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		b.WriteRune(r)
		space = false
	}
	out := strings.TrimSpace(b.String())
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", "")
	}
	return strings.TrimSpace(out)
}

// findLabels finds the labels in a line: usually one, sometimes two
// ("Signature: ______ Date: ______" read as one line), in order.
func findLabels(text string) []label {
	if len(text) > maxLabelLine {
		return nil
	}
	s := normalise(text)
	if s == "" || notALabel.MatchString(s) {
		return nil
	}
	words := len(strings.Fields(s))
	type match struct {
		p          pattern
		start, end int
	}
	var ms []match
	for _, p := range patterns {
		for _, loc := range p.re.FindAllStringIndex(s, -1) {
			overlaps := false
			for _, m := range ms {
				if loc[0] < m.end && m.start < loc[1] {
					overlaps = true
					break
				}
			}
			if !overlaps {
				ms = append(ms, match{p, loc[0], loc[1]})
			}
		}
	}
	if len(ms) == 0 || words > maxLabelWords+3*(len(ms)-1) {
		return nil
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].start < ms[j].start })
	var out []label
	for i, m := range ms {
		// A weak word counts only in a short label: its part of the line
		// (up to the next label) is a few words at most.
		next := len(s)
		if i+1 < len(ms) {
			next = ms[i+1].start
		}
		if !m.p.strong && words > 4 && (len(ms) == 1 || len(strings.Fields(s[m.start:next])) > 4) {
			continue
		}
		from := 0
		if i > 0 {
			from = ms[i-1].end
		}
		if m.p.kind == KindDate && !signingDate(s[from:m.start], s[m.end:next]) {
			continue
		}
		out = append(out, label{kind: m.p.kind, strong: m.p.strong, start: runeStart(text, s[:m.start]), end: runeAt(text, s[:m.end])})
	}
	return out
}

// skipped are the characters normalise drops or that carry no letter,
// left out when matching positions between a line and its normalised
// form.
func skipped(r rune) bool { return unicode.IsSpace(r) || r == '_' || r == '.' || r == '…' }

// runeAt is the index in the original line just after the part that
// matched (a prefix of the normalised line): the place starts after it.
func runeAt(orig, matched string) int {
	want := 0
	for _, r := range matched {
		if !skipped(r) {
			want++
		}
	}
	if want == 0 {
		return 0
	}
	seen := 0
	for i, r := range []rune(orig) {
		if skipped(r) {
			continue
		}
		seen++
		if seen >= want {
			return i + 1
		}
	}
	return len([]rune(orig))
}

// runeStart is the index in the original line of the first character
// after a prefix of the normalised line (where a label begins): past the
// underscores and spaces before it, which the normalised line dropped.
func runeStart(orig, prefix string) int {
	want := 0
	for _, r := range prefix {
		if !skipped(r) {
			want++
		}
	}
	seen := 0
	for i, r := range []rune(orig) {
		if skipped(r) {
			continue
		}
		if seen == want {
			return i
		}
		seen++
	}
	return len([]rune(orig))
}

// widthShare is how far into the line (as a share of its width) the
// character at index i starts: characters weighed roughly by their usual
// width, since an ellipsis is as wide as three dots and a space narrow.
func widthShare(text string, i int) float64 {
	rs := []rune(strings.TrimRight(text, " "))
	w := func(r rune) float64 {
		switch {
		case r == '…':
			return 2.5
		case r == ' ' || r == '.' || r == ',' || r == ':' || r == 'i' || r == 'l':
			return 0.5
		}
		return 1
	}
	total, before := 0.0, 0.0
	for k, r := range rs {
		total += w(r)
		if k < i {
			before += w(r)
		}
	}
	if total == 0 {
		return 1
	}
	return before / total
}

// roles are the parties a signature block is commonly labelled with, by
// the word in lower case.
var roles = func() map[string]string {
	m := map[string]string{}
	for _, r := range []string{"Tenant", "Landlord", "Lessor", "Lessee", "Buyer", "Seller", "Purchaser", "Vendor",
		"Borrower", "Lender", "Guarantor", "Co-borrower", "Employer", "Employee", "Contractor", "Client", "Customer",
		"Licensor", "Licensee", "Owner", "Agent", "Witness", "Applicant", "Co-applicant", "Spouse", "Parent", "Guardian",
		"Patient", "Representative", "Seller", "Mieter", "Vermieter", "Locataire", "Bailleur", "Arrendatario", "Arrendador"} {
		m[strings.ToLower(r)] = r
	}
	return m
}()

// numbered are roles written with a number or letter: "Signer 1",
// "Party A", "Tenant 2".
var numbered = regexp.MustCompile(`\b(signer|party|signatory|tenant|landlord|buyer|seller|borrower|witness|applicant)\s*(\d|[ab])\b`)

// phrases are roles of more than one word.
var phrases = map[string]string{"ancien propriétaire": "Ancien propriétaire", "nouveau propriétaire": "Nouveau propriétaire",
	"paid preparer": "Preparer", "head of household": "Head of household", "household head": "Head of household", "contracting officer": "Contracting officer", "certificate provider": "Certificate provider"}

// roleIn finds the party a line names, or "".
func roleIn(text string) string {
	s := normalise(text)
	for p, r := range phrases {
		if strings.Contains(s, p) {
			return r
		}
	}
	if m := numbered.FindStringSubmatch(s); m != nil {
		return title(m[1]) + " " + strings.ToUpper(m[2])
	}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' && r != '\'' }) {
		w = strings.TrimSuffix(strings.TrimSuffix(w, "'s"), "’s")
		w = strings.TrimSuffix(w, "s'")
		if r, ok := roles[w]; ok {
			return r
		}
		if r, ok := roles[strings.TrimSuffix(w, "s")]; ok && len(w) > 4 {
			return r
		}
	}
	return ""
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
