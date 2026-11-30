package bibfmt

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// BibTeX fields are LaTeX. Reading turns the LaTeX people actually put in
// bibliographies into Unicode: accents ({\"o}, \'{e}, \v{c}), letters
// (\ss, {\o}, \l), escaped specials (\&, \%), dashes (-- and ---), quotes
// (`` and ''), font commands (\emph{x} is x), simple math ($_{2}$, NF-
// $\kappa$B) and protecting braces, which go. It is a single pass over
// the text with bounded nesting, not a TeX engine: an unknown command
// keeps its argument, or its name when it has none (\LaTeX is "LaTeX").
// Writing escapes what LaTeX would read as markup.

// accents are the accent commands and the combining marks they add.
var accents = map[string]rune{
	"`": '̀', "'": '́', "^": '̂', "~": '̃', "=": '̄', "u": '̆', ".": '̇',
	"\"": '̈', "r": '̊', "H": '̋', "v": '̌', "d": '̣', "c": '̧', "k": '̨',
	"b": '̱', "t": '͡',
}

// symbols are argument-less commands that stand for one character.
var symbols = map[string]string{
	"ss": "ß", "SS": "SS", "o": "ø", "O": "Ø", "ae": "æ", "AE": "Æ", "oe": "œ", "OE": "Œ", "aa": "å", "AA": "Å",
	"l": "ł", "L": "Ł", "i": "ı", "j": "ȷ", "dh": "ð", "DH": "Ð", "th": "þ", "TH": "Þ", "ng": "ŋ", "NG": "Ŋ",
	"dj": "đ", "DJ": "Đ", "S": "§", "P": "¶", "dag": "†", "ddag": "‡", "copyright": "©", "textcopyright": "©",
	"pounds": "£", "textsterling": "£", "euro": "€", "texteuro": "€", "textendash": "–", "textemdash": "—",
	"textquotesingle": "'", "hyphen": "-", "textquotedbl": "\"", "textquoteleft": "‘", "textquoteright": "’", "textquotedblleft": "“", "textquotedblright": "”",
	"textbackslash": "\\", "textbar": "|", "textless": "<", "textgreater": ">", "textasciitilde": "~",
	"textasciicircum": "^", "textunderscore": "_", "textbraceleft": "{", "textbraceright": "}", "ldots": "…",
	"dots": "…", "textellipsis": "…", "textregistered": "®", "texttrademark": "™", "textdegree": "°", "textbullet": "•",
	"guillemotleft": "«", "guillemotright": "»", "guillemetleft": "«", "guillemetright": "»", "textperiodcentered": "·",
	"textexclamdown": "¡", "textquestiondown": "¿", "textsection": "§", "textparagraph": "¶", "textmu": "µ",
	"textordfeminine": "ª", "textordmasculine": "º", "textonehalf": "½", "textonequarter": "¼", "textthreequarters": "¾",
	"textdollar": "$", "textpercent": "%", "textampersand": "&", "textnumero": "№", "&": "&", "%": "%", "$": "$",
	"#": "#", "_": "_", "{": "{", "}": "}", " ": " ", ",": " ", ";": " ", "!": "", "\\": " ", "-": "", "/": "", "@": "",
	"slash": "/", "space": " ", "quad": " ", "qquad": " ", "textvisiblespace": "␣", "LaTeX": "LaTeX", "TeX": "TeX",
	"LaTeXe": "LaTeX2e", "BibTeX": "BibTeX",
	// Math, for the symbols titles use ($\alpha$-helix, NF-$\kappa$B).
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "varepsilon": "ε", "zeta": "ζ",
	"eta": "η", "theta": "θ", "vartheta": "ϑ", "iota": "ι", "kappa": "κ", "lambda": "λ", "mu": "μ", "nu": "ν",
	"xi": "ξ", "pi": "π", "rho": "ρ", "sigma": "σ", "tau": "τ", "upsilon": "υ", "phi": "φ", "varphi": "φ",
	"chi": "χ", "psi": "ψ", "omega": "ω", "Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ",
	"Pi": "Π", "Sigma": "Σ", "Upsilon": "Υ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω", "pm": "±", "mp": "∓",
	"times": "×", "div": "÷", "cdot": "·", "le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "neq": "≠", "ne": "≠",
	"approx": "≈", "sim": "∼", "infty": "∞", "degree": "°", "circ": "∘", "rightarrow": "→", "to": "→",
	"leftarrow": "←", "leftrightarrow": "↔", "Rightarrow": "⇒", "partial": "∂", "sqrt": "√", "sum": "∑",
	"prod": "∏", "int": "∫", "in": "∈", "ell": "ℓ", "hbar": "ℏ", "prime": "′",
}

// quoting commands wrap their argument in quotation marks.
var quoting = map[string][2]string{"enquote": {"“", "”"}, "mkbibquote": {"“", "”"}, "textquote": {"“", "”"}}

// maxLaTeXDepth bounds the nesting of accent and command arguments the
// decoder follows; deeper text is kept with its braces removed.
const maxLaTeXDepth = 32

// latexSpecial are the bytes after which a field may need decoding; a
// field with none of them (most) is returned as it is.
const latexSpecial = "\\{}$~-`'^_"

// decodeLaTeX turns a BibTeX field's LaTeX into plain Unicode text.
func decodeLaTeX(s string) string {
	if !strings.ContainsAny(s, latexSpecial) {
		return s
	}
	var d latexDecoder
	d.run(s, 0)
	return d.b.String()
}

type latexDecoder struct {
	b      strings.Builder
	inMath bool
}

func (d *latexDecoder) run(s string, depth int) {
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\':
			i = d.command(s, i+1, depth)
		case c == '{' || c == '}':
			i++
		case c == '$':
			d.inMath = !d.inMath
			i++
		case (c == '^' || c == '_') && d.inMath:
			i = d.script(s, i+1, c == '^', depth)
		case c == '~':
			d.b.WriteByte(' ')
			i++
		case c == '-' && strings.HasPrefix(s[i:], "---"):
			d.b.WriteString("—")
			i += 3
		case c == '-' && strings.HasPrefix(s[i:], "--"):
			d.b.WriteString("–")
			i += 2
		case c == '`' && strings.HasPrefix(s[i:], "``"):
			d.b.WriteString("“")
			i += 2
		case c == '\'' && strings.HasPrefix(s[i:], "''"):
			d.b.WriteString("”")
			i += 2
		default:
			d.b.WriteByte(c)
			i++
		}
	}
}

// scripts are the characters with a superscript and subscript form.
var (
	superscripts = strings.NewReplacer("0", "⁰", "1", "¹", "2", "²", "3", "³", "4", "⁴", "5", "⁵", "6", "⁶", "7", "⁷", "8", "⁸", "9", "⁹", "+", "⁺", "-", "⁻", "−", "⁻", "n", "ⁿ", "i", "ⁱ")
	subscripts   = strings.NewReplacer("0", "₀", "1", "₁", "2", "₂", "3", "₃", "4", "₄", "5", "₅", "6", "₆", "7", "₇", "8", "₈", "9", "₉", "+", "₊", "-", "₋", "−", "₋")
	scriptable   = "0123456789+-−ni"
)

// script decodes a math super- or subscript at s[i] (after ^ or _):
// digits and signs become their Unicode script forms (NF-κB, Σ⁰, H₂O),
// anything else is written as it is.
func (d *latexDecoder) script(s string, i int, sup bool, depth int) int {
	arg, end := argument(s, i)
	text := decodeArg(arg, depth+1)
	can := text != ""
	for _, r := range text {
		if !strings.ContainsRune(scriptable, r) || !sup && (r == 'n' || r == 'i') {
			can = false
		}
	}
	switch {
	case can && sup:
		text = superscripts.Replace(text)
	case can:
		text = subscripts.Replace(text)
	}
	d.b.WriteString(text)
	return end
}

// command decodes the command whose name starts at s[i] and returns the
// index after it and its argument.
func (d *latexDecoder) command(s string, i, depth int) int {
	if i >= len(s) {
		return i
	}
	name, j := "", i
	if isASCIILetter(s[i]) {
		for j < len(s) && isASCIILetter(s[j]) {
			j++
		}
		name = s[i:j]
		for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n') {
			j++
		}
	} else {
		_, size := utf8.DecodeRuneInString(s[i:])
		name, j = s[i:i+size], i+size
	}
	if mark, ok := accents[name]; ok {
		if arg, end := argument(s, j); arg != "" {
			d.b.WriteString(accent(decodeArg(arg, depth+1), mark))
			return end
		}
	}
	if sym, ok := symbols[name]; ok {
		if strings.HasPrefix(s[j:], "{}") {
			j += 2
		}
		d.b.WriteString(sym)
		return j
	}
	if q, ok := quoting[name]; ok {
		arg, end := argument(s, j)
		d.b.WriteString(q[0] + decodeArg(arg, depth+1) + q[1])
		return end
	}
	if name == "href" {
		// \href{address}{text}: the text.
		_, end := argument(s, j)
		arg, end := argument(s, end)
		d.b.WriteString(decodeArg(arg, depth+1))
		return end
	}
	if j < len(s) && s[j] == '{' {
		// A font or other command with an argument: the argument.
		arg, end := argument(s, j)
		if depth < maxLaTeXDepth {
			d.run(arg, depth+1)
		} else {
			d.b.WriteString(stripBraces(arg))
		}
		return end
	}
	// An unknown command without an argument: its name stands in.
	d.b.WriteString(name)
	return j
}

// argument is a command's argument at s[i]: a brace group's content, or
// the next character (or control word, for \'\i).
func argument(s string, i int) (string, int) {
	if i >= len(s) || s[i] == '}' {
		return "", i
	}
	if s[i] == '{' {
		depth := 0
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '\\':
				j++
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[i+1 : j], j + 1
				}
			}
		}
		return s[i+1:], len(s)
	}
	if s[i] == '\\' && i+1 < len(s) && isASCIILetter(s[i+1]) {
		j := i + 1
		for j < len(s) && isASCIILetter(s[j]) {
			j++
		}
		return s[i:j], j
	}
	_, size := utf8.DecodeRuneInString(s[i:])
	return s[i : i+size], i + size
}

func decodeArg(arg string, depth int) string {
	if depth >= maxLaTeXDepth {
		return stripBraces(arg)
	}
	var d latexDecoder
	d.run(arg, depth)
	return d.b.String()
}

// accent puts mark on the first letter of base and composes the result
// (e + U+0301 is é).
func accent(base string, mark rune) string {
	if base == "" {
		return string(mark)
	}
	r, size := utf8.DecodeRuneInString(base)
	switch r {
	case 'ı':
		base = "i" + base[size:]
		size = 1
	case 'ȷ':
		base = "j" + base[size:]
		size = 1
	}
	return norm.NFC.String(base[:size] + string(mark) + base[size:])
}

func stripBraces(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '{' || r == '}' || r == '\\' {
			return -1
		}
		return r
	}, s)
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// latexEscapes are the characters LaTeX reads as markup, as BibTeX
// writes them (Zotero's BibTeX translator's table, with \{ and \}).
var latexEscapes = map[rune]string{
	'&': `\&`, '%': `\%`, '$': `\$`, '#': `\#`, '_': `\_`, '{': `\{`, '}': `\}`, '\\': `\textbackslash{}`,
	'~': `\textasciitilde{}`, '^': `\textasciicircum{}`, '<': `\textless{}`, '>': `\textgreater{}`, '|': `\textbar{}`,
}

// encodeLaTeX escapes s for a BibTeX field. Non-ASCII text stays UTF-8,
// which BibLaTeX (biber) and modern BibTeX read; "--" is split so it is
// not read back as a dash.
func encodeLaTeX(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range s {
		if e, ok := latexEscapes[r]; ok {
			b.WriteString(e)
			continue
		}
		b.WriteRune(r)
		if (r == '-' && strings.HasPrefix(s[i+1:], "-")) || (r == '`' && strings.HasPrefix(s[i+1:], "`")) || (r == '\'' && strings.HasPrefix(s[i+1:], "'")) {
			b.WriteString("{}")
		}
	}
	return b.String()
}

// protectCaps braces the words of a title that hold capitals, as Zotero
// writes titles, so a style that lower-cases titles keeps "DNA" and
// "Parkinson": every such word except a first word capitalised only in
// its first letter. s is already escaped (encodeLaTeX); command names
// after a backslash are left alone.
func protectCaps(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) {
			b.WriteString(s[i : i+size])
			i += size
			continue
		}
		j := i
		upper, upperAfterFirst := false, false
		for j < len(s) {
			r2, sz := utf8.DecodeRuneInString(s[j:])
			if !isWordRune(r2) {
				break
			}
			if unicode.IsUpper(r2) {
				upper = true
				if j > i {
					upperAfterFirst = true
				}
			}
			j += sz
		}
		word := s[i:j]
		command := i > 0 && s[i-1] == '\\'
		if !command && upper && (i > 0 || upperAfterFirst) {
			word = "{" + word + "}"
		}
		b.WriteString(word)
		i = j
	}
	return b.String()
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
