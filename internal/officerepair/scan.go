package officerepair

import (
	"bytes"
	"regexp"
	"unicode/utf8"
)

// xmlDecl is the declaration the scanner accepts as it is; any other goes
// to the rewriter, which writes a plain one.
var xmlDecl = regexp.MustCompile(`^<\?xml\s+version\s*=\s*("1\.0"|'1\.0')(\s+encoding\s*=\s*("[A-Za-z][A-Za-z0-9._-]*"|'[A-Za-z][A-Za-z0-9._-]*'))?(\s+standalone\s*=\s*("(yes|no)"|'(yes|no)'))?\s*\?>$`)

// wellFormed says whether data is well-formed XML, for deciding which
// parts need the rewriter. Every XML part of every file is checked, so it
// is a byte scanner rather than encoding/xml (about ten times faster:
// docs/performance.md): one root element, every tag closed in order,
// attributes quoted, only the five named entities and character
// references, no DOCTYPE (office XML has none, and a DTD is refused, not
// read), and only characters XML allows.
//
// It is strict on purpose: anything it is unsure of counts as broken and
// goes to the rewriter, which keeps a well-formed part's content as it
// is. Check, the independent check of results, still uses encoding/xml,
// and TestScannerAgrees holds the two together: the scanner never passes
// what encoding/xml refuses.
func wellFormed(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	// A byte order mark may open an XML document (XML 1.0, appendix F);
	// Office's own files and Hearth's blank presentation carry one, and a
	// part is not damaged for it.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var stack [][]byte
	roots := 0
	i, n := 0, len(data)
	for i < n {
		c := data[i]
		if c != '<' {
			// Character data.
			switch {
			case c == '&':
				j, ok := entity(data, i)
				if !ok {
					return false
				}
				if len(stack) == 0 {
					return false
				}
				i = j
				continue
			case c < 0x20 && c != '\t' && c != '\n' && c != '\r':
				return false
			case c == ']' && bytes.HasPrefix(data[i:], []byte("]]>")):
				return false // only a CDATA section may end so
			case c >= 0x80:
				r, size := utf8.DecodeRune(data[i:])
				if r == 0xFFFE || r == 0xFFFF {
					return false
				}
				if len(stack) == 0 {
					return false
				}
				i += size
				continue
			case len(stack) == 0 && c != ' ' && c != '\t' && c != '\n' && c != '\r':
				return false // text outside the root
			}
			i++
			continue
		}
		// A tag of some kind.
		if i+1 >= n {
			return false
		}
		switch data[i+1] {
		case '?':
			end := bytes.Index(data[i+2:], []byte("?>"))
			if end < 0 || !legal(data[i+2:i+2+end]) {
				return false
			}
			// The target is a plain name, followed by a space or the end.
			t := i + 2
			for t < i+2+end && isNameByte(data[t]) && data[t] != ':' {
				t++
			}
			if !qName(data[i+2:t]) || t < i+2+end && !isSpace(data[t]) {
				return false
			}
			// "xml" is the declaration: only at the very start, and only
			// as XML 1.0 writes it.
			if bytes.EqualFold(data[i+2:t], []byte("xml")) && (i > 0 || !xmlDecl.Match(data[:2+end+2])) {
				return false
			}
			i += 2 + end + 2
		case '!':
			switch {
			case bytes.HasPrefix(data[i:], []byte("<!--")):
				end := bytes.Index(data[i+4:], []byte("-->"))
				if end < 0 || !legal(data[i+4:i+4+end]) || bytes.Contains(data[i+4:i+4+end], []byte("--")) {
					return false
				}
				i += 4 + end + 3
			case bytes.HasPrefix(data[i:], []byte("<![CDATA[")):
				if len(stack) == 0 {
					return false
				}
				end := bytes.Index(data[i+9:], []byte("]]>"))
				if end < 0 || !legal(data[i+9:i+9+end]) {
					return false
				}
				i += 9 + end + 3
			default:
				return false // DOCTYPE and other declarations
			}
		case '/':
			j := i + 2
			start := j
			for j < n && isNameByte(data[j]) {
				j++
			}
			if j == start || len(stack) == 0 || !bytes.Equal(stack[len(stack)-1], data[start:j]) {
				return false
			}
			for j < n && isSpace(data[j]) {
				j++
			}
			if j >= n || data[j] != '>' {
				return false
			}
			stack = stack[:len(stack)-1]
			i = j + 1
		default:
			j := i + 1
			start := j
			for j < n && isNameByte(data[j]) {
				j++
			}
			if !qName(data[start:j]) {
				return false
			}
			name := data[start:j]
			// Attributes.
			empty := false
			for {
				sp := j
				for j < n && isSpace(data[j]) {
					j++
				}
				if j >= n {
					return false
				}
				if data[j] == '>' {
					j++
					break
				}
				if data[j] == '/' {
					if j+1 >= n || data[j+1] != '>' {
						return false
					}
					empty = true
					j += 2
					break
				}
				if sp == j {
					return false // attributes need space between them
				}
				a := j
				for j < n && isNameByte(data[j]) {
					j++
				}
				if !qName(data[a:j]) {
					return false
				}
				for j < n && isSpace(data[j]) {
					j++
				}
				if j >= n || data[j] != '=' {
					return false
				}
				j++
				for j < n && isSpace(data[j]) {
					j++
				}
				if j >= n || (data[j] != '"' && data[j] != '\'') {
					return false
				}
				q := data[j]
				j++
				for j < n && data[j] != q {
					switch c := data[j]; {
					case c == '<':
						return false
					case c == '&':
						k, ok := entity(data, j)
						if !ok {
							return false
						}
						j = k
						continue
					case c < 0x20 && c != '\t' && c != '\n' && c != '\r':
						return false
					case c >= 0x80:
						r, size := utf8.DecodeRune(data[j:])
						if r == 0xFFFE || r == 0xFFFF {
							return false
						}
						j += size
						continue
					}
					j++
				}
				if j >= n {
					return false
				}
				j++
			}
			if len(stack) == 0 {
				roots++
				if roots > 1 {
					return false
				}
			}
			if !empty {
				stack = append(stack, name)
			}
			i = j
		}
	}
	return len(stack) == 0 && roots == 1
}

// entity reads a reference at data[i] ('&'): one of the five named ones
// or a character reference to a character XML allows. It returns the
// index after the ';'.
func entity(data []byte, i int) (int, bool) {
	end := bytes.IndexByte(data[i:min(len(data), i+12)], ';')
	if end < 0 {
		return 0, false
	}
	ref := data[i+1 : i+end]
	switch string(ref) {
	case "amp", "lt", "gt", "quot", "apos":
		return i + end + 1, true
	}
	if len(ref) < 2 || ref[0] != '#' {
		return 0, false
	}
	v, base, digits := 0, 10, ref[1:]
	if digits[0] == 'x' {
		base, digits = 16, digits[1:]
	}
	if len(digits) == 0 {
		return 0, false
	}
	for _, d := range digits {
		var x int
		switch {
		case d >= '0' && d <= '9':
			x = int(d - '0')
		case base == 16 && d >= 'a' && d <= 'f':
			x = int(d-'a') + 10
		case base == 16 && d >= 'A' && d <= 'F':
			x = int(d-'A') + 10
		default:
			return 0, false
		}
		v = v*base + x
		if v > 0x10FFFF {
			return 0, false
		}
	}
	if !(v == 0x9 || v == 0xA || v == 0xD || v >= 0x20 && v <= 0xD7FF || v >= 0xE000 && v <= 0xFFFD || v >= 0x10000) {
		return 0, false
	}
	return i + end + 1, true
}

// legal says whether every character of b is one XML allows.
func legal(b []byte) bool {
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
				return false
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == 0xFFFE || r == 0xFFFF {
			return false
		}
		i += size
	}
	return true
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// isNameByte: a byte that may be part of a name: ASCII letters, digits,
// "-", ".", "_" and ":". Office XML names are all ASCII; a name with any
// other character is left to the rewriter rather than judged here.
func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == ':'
}

// qName: a name with at most one colon, which neither starts nor ends
// it, and whose parts do not begin with a digit, "-" or ".".
func qName(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	start := func(c byte) bool { return !(c >= '0' && c <= '9' || c == '-' || c == '.' || c == ':') }
	c := bytes.IndexByte(b, ':')
	if c < 0 {
		return start(b[0])
	}
	return c > 0 && c < len(b)-1 && bytes.IndexByte(b[c+1:], ':') < 0 && start(b[0]) && start(b[c+1])
}
