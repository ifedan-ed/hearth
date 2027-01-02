package main

import (
	"regexp"
	"strings"
)

// statement is one SQL statement of a migration's Up section, as the lint
// reads it: Text is the statement with comments, string literals and
// dollar-quoted bodies blanked out (so a DROP inside a function body or a
// string never counts), upper-cased, quotes around identifiers and the
// "public." schema removed, whitespace collapsed. Comments are the comment
// lines written directly before it (where an exception marker goes), Line
// the line it starts on in the file, Quoted what Text blanks out, as
// written (two versions of one file are compared by it too).
type statement struct {
	Text     string
	Comments []string
	Line     int
	Quoted   []string
}

var (
	gooseUp   = regexp.MustCompile(`(?im)^\s*--\s*\+goose\s+up\b`)
	gooseDown = regexp.MustCompile(`(?im)^\s*--\s*\+goose\s+down\b`)
	dollarTag = regexp.MustCompile(`^\$[A-Za-z_0-9]*\$`)
)

// upSection is the Up part of a goose file and the line it starts on (a
// file without goose's markers is all Up).
func upSection(sql string) (string, int) {
	line := 1
	if m := gooseUp.FindStringIndex(sql); m != nil {
		line += strings.Count(sql[:m[1]], "\n")
		sql = sql[m[1]:]
	}
	if m := gooseDown.FindStringIndex(sql); m != nil {
		sql = sql[:m[0]]
	}
	return sql, line
}

// splitStatements reads sql (starting on line first) into statements. A
// comment counts as a statement's own when nothing but blank space stands
// between it and the statement's first word.
func splitStatements(sql string, first int) []statement {
	var (
		out      []statement
		buf      strings.Builder
		comments []string
		quoted   []string
		line     = first
		start    = 0 // line the current statement's first word is on
	)
	flush := func() {
		text := normalise(buf.String())
		if text != "" {
			out = append(out, statement{Text: text, Comments: comments, Line: start, Quoted: quoted})
		}
		buf.Reset()
		comments, quoted = nil, nil
		start = 0
	}
	// word marks the start of the statement's text.
	word := func() {
		if start == 0 {
			start = line
		}
	}
	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]
		switch {
		case strings.HasPrefix(sql[i:], "--"):
			j := strings.IndexByte(sql[i:], '\n')
			if j < 0 {
				j = n - i
			}
			if start == 0 {
				comments = append(comments, strings.TrimSpace(sql[i+2:i+j]))
			}
			i += j
		case strings.HasPrefix(sql[i:], "/*"):
			j := strings.Index(sql[i+2:], "*/")
			end := n
			if j >= 0 {
				end = i + 2 + j + 2
			}
			line += strings.Count(sql[i:end], "\n")
			buf.WriteByte(' ')
			i = end
		case c == '\'':
			word()
			j := i + 1
			for j < n {
				if sql[j] == '\'' {
					if j+1 < n && sql[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			line += strings.Count(sql[i:min(j+1, n)], "\n")
			quoted = append(quoted, sql[i:min(j+1, n)])
			buf.WriteString("''")
			i = j + 1
		case c == '$' && dollarTag.MatchString(sql[i:]):
			word()
			tag := dollarTag.FindString(sql[i:])
			j := strings.Index(sql[i+len(tag):], tag)
			end := n
			if j >= 0 {
				end = i + len(tag) + j + len(tag)
			}
			line += strings.Count(sql[i:end], "\n")
			quoted = append(quoted, sql[i:end])
			buf.WriteString("$$")
			i = end
		case c == ';':
			flush()
			i++
		default:
			if c == '\n' {
				line++
				// A blank line ends a comment block that belongs to no
				// statement (a file's header), so only the comments
				// right above a statement are its own.
				if start == 0 && i+1 < n && blankLineAt(sql, i+1) {
					comments = nil
				}
			} else if c != ' ' && c != '\t' && c != '\r' {
				word()
			}
			buf.WriteByte(c)
			i++
		}
	}
	flush()
	return out
}

// blankLineAt reports whether the line starting at i holds only spaces.
func blankLineAt(s string, i int) bool {
	for ; i < len(s) && s[i] != '\n'; i++ {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\r' {
			return false
		}
	}
	return true
}

var spaces = regexp.MustCompile(`\s+`)

// normalise upper-cases a statement, drops identifier quotes and the
// public schema, and collapses whitespace.
func normalise(s string) string {
	s = strings.ToUpper(strings.ReplaceAll(s, `"`, ""))
	s = strings.ReplaceAll(s, "PUBLIC.", "")
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// splitTop splits an ALTER TABLE's actions on the commas outside
// parentheses.
func splitTop(text string) []string {
	var parts []string
	depth, from := 0, 0
	for i, ch := range text {
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(text[from:i]))
				from = i + 1
			}
		}
	}
	return append(parts, strings.TrimSpace(text[from:]))
}
