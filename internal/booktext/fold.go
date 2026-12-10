package booktext

import (
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Folding: a page's text as it is matched. Letters and digits are kept,
// lower case, with accents taken off and ligatures and other
// compatibility forms spelled out (NFKD: "ﬁ" is "fi", "é" is "e", "²" is
// "2"); every run of anything else is one space. Hyphens that join a word
// are taken out so its parts run together, with the place each later
// part starts marked (soft), so the whole and its parts are both found:
//
//   - \x02 (PDFium's mark for a hyphen it took off at a line's end:
//     "for\x02tified", "iron\x02fortified") and the soft hyphen U+00AD;
//   - a hyphen between letters ("iron-fortified");
//   - a hyphen after a letter ending a line, when the next line goes on
//     in lower case ("for-\ntified", from a PDF whose hyphen PDFium kept).
//
// A search's words are folded the same way (foldString), so "Iron-
// Fortified" finds every one of those.

// folder folds text into out.
type folder struct {
	out []byte
	// soft are the places in out where a word may start although no
	// space comes before them (after a joined hyphen).
	soft []int
	// at, when not nil, gets the place in the text each byte of out came
	// from (a passage's place in its page: Book.around).
	at []int32
	// joined: a hyphen was just taken out after a letter; the next
	// letter goes on the word, at a soft place.
	joined bool
	// letter: the last thing written is a letter (not a digit or a
	// space); a hyphen after a digit ("0-6") parts words.
	letter bool
	// cache holds the folding of the non-ASCII characters met.
	cache map[rune]string
}

// page folds one page and ends it with '\n'.
func (f *folder) page(text string) {
	f.add(text)
	if n := len(f.out); n > 0 && f.out[n-1] == ' ' {
		f.out = f.out[:n-1]
		if f.at != nil {
			f.at = f.at[:n-1]
		}
	}
	f.put('\n', len(text))
	f.joined, f.letter = false, false
}

// put writes one byte of folded text that came from text's byte from.
func (f *folder) put(c byte, from int) {
	f.out = append(f.out, c)
	if f.at != nil {
		f.at = append(f.at, int32(from))
	}
}

// space writes the one space between words (none at the start, none
// twice).
func (f *folder) space(from int) {
	f.joined, f.letter = false, false
	if n := len(f.out); n > 0 && f.out[n-1] != ' ' && f.out[n-1] != '\n' {
		f.put(' ', from)
	}
}

// add folds text onto out.
func (f *folder) add(text string) {
	for i := 0; i < len(text); {
		r, size := rune(text[i]), 1
		if r >= utf8.RuneSelf {
			r, size = utf8.DecodeRuneInString(text[i:])
		}
		switch {
		case r == 0x02 || r == 0xAD:
			// A hyphen taken off at a line's end, or one that may be.
			if f.letter {
				f.joined = true
			}
		case isHyphen(r):
			j := i + size
			// White space after the hyphen, and whether it ends a line.
			k, line := j, false
			for k < len(text) {
				c, n := utf8.DecodeRuneInString(text[k:])
				if !unicode.IsSpace(c) {
					break
				}
				line = line || c == '\n' || c == '\r'
				k += n
			}
			next, _ := utf8.DecodeRuneInString(text[min(k, len(text)):])
			switch {
			case f.letter && k == j && k < len(text) && unicode.IsLetter(next):
				f.joined = true // iron-fortified
			case f.letter && line && k < len(text) && unicode.IsLower(next):
				f.joined = true // for-\ntified
				size = k - i
			default:
				f.space(i)
			}
		case r < utf8.RuneSelf:
			c := byte(r)
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
				f.word(c|0x20, i, true)
			case c >= '0' && c <= '9':
				f.word(c, i, false)
			default:
				f.space(i)
			}
		case unicode.Is(unicode.Mn, r):
			// A combining accent written apart: dropped, as NFKD drops
			// a composed letter's.
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			s, ok := f.cache[r]
			if !ok {
				s = foldRune(r)
				if f.cache == nil {
					f.cache = map[rune]string{}
				}
				f.cache[r] = s
			}
			if s == "" {
				f.space(i)
			}
			for j := 0; j < len(s); j++ {
				c := s[j]
				if c == ' ' {
					f.space(i)
					continue
				}
				f.word(c, i, c >= utf8.RuneSelf || c > '9')
			}
		default:
			f.space(i)
		}
		i += size
	}
}

// word writes one byte of a word; a word going on after a joined hyphen
// marks its place as soft.
func (f *folder) word(c byte, from int, letter bool) {
	if f.joined {
		f.soft = append(f.soft, len(f.out))
		f.joined = false
	}
	f.put(c, from)
	f.letter = letter
}

// foldRune is one non-ASCII letter or number folded: its NFKD form's
// letters and digits, lower case, without combining marks; anything
// else in it is a space.
func foldRune(r rune) string {
	var out []byte
	for _, d := range norm.NFKD.String(string(r)) {
		switch {
		case unicode.Is(unicode.Mn, d):
		case unicode.IsLetter(d) || unicode.IsDigit(d):
			out = utf8.AppendRune(out, unicode.ToLower(d))
		case unicode.IsNumber(d):
			// A number with no digit of its own ("½" is "1⁄2"; "Ⅳ" is a
			// letter, kept above): its value is not read, it parts words.
			out = append(out, ' ')
		default:
			out = append(out, ' ')
		}
	}
	return string(out)
}

// isHyphen: the hyphens a word may be joined by (not dashes, which part
// words: "0–6", "pages 3—4").
func isHyphen(r rune) bool { return r == '-' || r == 0x2010 || r == 0x2011 }
