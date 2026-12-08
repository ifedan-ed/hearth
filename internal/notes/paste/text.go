package paste

import (
	"strings"
	"unicode/utf8"

	"hearth/internal/notes/doc"
)

// Plain text that is not Markdown but has a shape: rows of cells with
// tabs between them (what a table copied from a chat answer, a
// spreadsheet or a document is as plain text), and lines behind bullet
// signs (what a list is). Both are found here and nowhere else; the rest
// of the text goes to the Markdown reader.

// segment is a stretch of pasted text: a table's rows, or text.
type segment struct {
	rows [][]string
	text string
}

// segments splits lines into tab-separated tables and the text between
// them. Lines inside a Markdown code fence are never a table.
func segments(lines []string) []segment {
	var out []segment
	var loose []string
	flush := func() {
		if len(loose) > 0 {
			out = append(out, segment{text: strings.Join(loose, "\n")})
			loose = nil
		}
	}
	fence := ""
	for i := 0; i < len(lines); {
		l := strings.TrimLeft(lines[i], " ")
		if f := fenceOf(l); f != "" && (fence == "" || strings.HasPrefix(f, fence)) {
			if fence == "" {
				fence = f
			} else {
				fence = ""
			}
		} else if fence == "" {
			if rows, n := tableAt(lines[i:]); n > 0 {
				flush()
				out = append(out, segment{rows: rows})
				i += n
				continue
			}
		}
		loose = append(loose, lines[i])
		i++
	}
	flush()
	return out
}

// fenceOf is the run of three or more backticks or tildes a line starts
// with ("" when it starts with none).
func fenceOf(l string) string {
	for _, c := range []string{"`", "~"} {
		if strings.HasPrefix(l, c+c+c) {
			return l[:len(l)-len(strings.TrimLeft(l, c))]
		}
	}
	return ""
}

// maxCellLines is how many lines one row may run over: past it the
// lines are not a row whose cells hold line breaks.
const maxCellLines = 40

// tableAt reads a tab-separated table at the start of lines and answers
// its rows and how many lines they took (0: no table starts here).
//
// The first line is the heading row: two or more cells, none empty (a
// line that merely starts with a tab, as indented code and nested
// bullets do, is not one). It fixes the number of columns. At least one
// more row must follow.
func tableAt(lines []string) ([][]string, int) {
	head := strings.Split(lines[0], "\t")
	if len(head) < 2 {
		return nil, 0
	}
	for _, c := range head {
		if strings.TrimSpace(c) == "" {
			return nil, 0
		}
	}
	rows := [][]string{head}
	at := 1
	for at < len(lines) {
		row, n := rowAt(lines[at:], len(head))
		if n == 0 {
			break
		}
		rows = append(rows, row)
		at += n
	}
	if len(rows) < 2 {
		return nil, 0
	}
	return rows, at
}

// rowAt reads one row of cols cells and answers how many lines it took.
//
// A cell copied with a line break inside it puts the rest of the cell on
// the next line, so a row can run over several lines. The rule is one:
// a line's end before the row has its cells is a line break in the cell
// it falls in, and once the row has them, following lines with no tab in
// them are more lines of its last cell (a table's last column is often
// its longest text; its first is a short label, which is why such lines
// are not taken for the start of the next row). A line with a tab then
// starts the next row. A single line with fewer cells is a short row. A
// blank line, or lines that never make up a row, end the table.
func rowAt(lines []string, cols int) ([]string, int) {
	var cells []string
	for k, l := range lines {
		if k == maxCellLines || strings.TrimSpace(l) == "" {
			break
		}
		parts := strings.Split(l, "\t")
		if len(cells) == 0 {
			cells = parts
		} else {
			cells[len(cells)-1] += "\n" + parts[0]
			cells = append(cells, parts[1:]...)
		}
		if len(cells) > cols {
			break
		}
		if len(cells) < cols {
			continue
		}
		n := k + 1
		for n < len(lines) && n < maxCellLines && strings.TrimSpace(lines[n]) != "" && !strings.Contains(lines[n], "\t") {
			cells[cols-1] += "\n" + lines[n]
			n++
		}
		return cells, n
	}
	if first := strings.Split(lines[0], "\t"); len(first) > 1 && len(first) < cols {
		return first, 1
	}
	return nil, 0
}

// table makes a table block of rows of plain cells: the first row its
// headings, a cell's lines kept as line breaks. The cells are text as
// copied, never read as Markdown (a "~" or "*" in a copied cell is a
// character).
func table(rows [][]string) *doc.Node {
	out := &doc.Node{Type: "table"}
	for i, r := range rows {
		kind := "tableCell"
		if i == 0 {
			kind = "tableHeader"
		}
		row := &doc.Node{Type: "tableRow"}
		for len(r) < len(rows[0]) {
			r = append(r, "")
		}
		for _, c := range r {
			p := &doc.Node{Type: "paragraph"}
			for _, l := range strings.Split(strings.TrimSpace(c), "\n") {
				l = strings.TrimSpace(l)
				if l == "" {
					continue
				}
				if len(p.Content) > 0 {
					p.Content = append(p.Content, &doc.Node{Type: "hardBreak"})
				}
				p.Content = append(p.Content, &doc.Node{Type: "text", Text: l})
			}
			row.Content = append(row.Content, &doc.Node{Type: kind, Attrs: map[string]any{"colspan": 1, "rowspan": 1, "colwidth": nil}, Content: []*doc.Node{p}})
		}
		out.Content = append(out.Content, row)
	}
	return out
}

// bulletSigns are the characters programs put before a list item in
// plain text.
const bulletSigns = "•◦▪▫‣⁃∙●○■□◆◇➢➤·"

// bullets rewrites lines behind bullet signs ("• one", "\t◦ deeper") as
// a Markdown list, nested by how far each line is indented, or, where
// nothing is indented, by the sign (each new sign one level deeper), and
// reports whether it found any. Lines inside a code fence are left.
func bullets(text string) (string, bool) {
	if !strings.ContainsAny(text, bulletSigns) {
		return text, false
	}
	lines := strings.Split(text, "\n")
	type item struct {
		line, width int
		sign        rune
		rest        string
	}
	var run []item
	found := false
	// write turns a run of bullet lines into list lines.
	write := func() {
		if len(run) == 0 {
			return
		}
		found = true
		indented := false
		for _, it := range run {
			indented = indented || it.width != run[0].width
		}
		var widths []int // the indents open, shallowest first
		var signs []rune // or, with no indents, the signs in the order met
		for _, it := range run {
			level := 0
			if indented {
				for len(widths) > 0 && widths[len(widths)-1] > it.width {
					widths = widths[:len(widths)-1]
				}
				if len(widths) == 0 || widths[len(widths)-1] < it.width {
					widths = append(widths, it.width)
				}
				level = len(widths) - 1
			} else {
				level = -1
				for k, s := range signs {
					if s == it.sign {
						level = k
						signs = signs[:k+1]
					}
				}
				if level < 0 {
					signs = append(signs, it.sign)
					level = len(signs) - 1
				}
			}
			lines[it.line] = strings.Repeat("  ", level) + "- " + it.rest
		}
		run = nil
	}
	fence := ""
	for i, l := range lines {
		body := strings.TrimLeft(l, " \t")
		if f := fenceOf(body); f != "" && (fence == "" || strings.HasPrefix(f, fence)) {
			if fence == "" {
				fence = f
			} else {
				fence = ""
			}
			write()
			continue
		}
		sign, size := utf8.DecodeRuneInString(body)
		rest := strings.TrimLeft(body[size:], " \t")
		if fence != "" || size == 0 || !strings.ContainsRune(bulletSigns, sign) || rest == body[size:] || rest == "" {
			// Not a bullet line: a blank line stays inside the list, any
			// other line ends it.
			if strings.TrimSpace(l) != "" {
				write()
			}
			continue
		}
		width := 0
		for _, c := range l[:len(l)-len(body)] {
			if c == '\t' {
				width += 4
			} else {
				width++
			}
		}
		run = append(run, item{line: i, width: width, sign: sign, rest: rest})
	}
	write()
	return strings.Join(lines, "\n"), found
}
