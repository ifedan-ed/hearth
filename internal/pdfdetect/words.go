package pdfdetect

// Word is one word recognised on a scanned page.
type Word struct {
	Text string
	Rect Rect
}

// LinesFromWords puts recognised words together into lines (mergeLines:
// words sharing a baseline, a line ending where the gap to the next word
// is wider than about a letter). The engine's recognition answers in
// words; labels are read from lines.
func LinesFromWords(ws []Word) []Line {
	ls := make([]Line, 0, len(ws))
	for _, w := range ws {
		ls = append(ls, Line{Text: w.Text, Rect: w.Rect})
	}
	return mergeLines(ls)
}
