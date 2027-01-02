package typstlive

import "strings"

// Merge3 merges two texts that both changed from base, line by line, as
// a person would by hand: what only one side changed is taken from that
// side; where both changed the same lines differently, both are kept,
// the live text's first and the other's after it, so nothing anyone
// wrote is lost (the file's earlier content is a version in Files
// besides). Used when a .typ file being edited live is changed outside
// the editor (a sync client, WebDAV, a restored version).
func Merge3(base, ours, theirs string) string {
	b, o, t := split(base), split(ours), split(theirs)
	mo, mt := matches(b, o), matches(b, t)
	var out []string
	bi, oi, ti := 0, 0, 0
	for {
		// The next base line both sides kept unchanged.
		next := -1
		for k := bi; k < len(b); k++ {
			if mo[k] >= oi && mt[k] >= ti {
				next = k
				break
			}
		}
		oEnd, tEnd, bEnd := len(o), len(t), len(b)
		if next >= 0 {
			oEnd, tEnd, bEnd = mo[next], mt[next], next
		}
		bs, os, ts := b[bi:bEnd], o[oi:oEnd], t[ti:tEnd]
		switch {
		case eq(os, bs):
			out = append(out, ts...)
		case eq(ts, bs), eq(os, ts):
			out = append(out, os...)
		default:
			out = append(out, os...)
			if n := len(os); n > 0 && len(ts) > 0 && os[n-1] != "" && !strings.HasSuffix(os[n-1], "\n") {
				out = append(out, "\n") // ours ends the text, with no newline
			}
			out = append(out, ts...)
		}
		if next < 0 {
			break
		}
		out = append(out, b[next])
		bi, oi, ti = next+1, mo[next]+1, mt[next]+1
	}
	return strings.Join(out, "")
}

// split cuts text into lines, each with its newline.
func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.SplitAfter(s, "\n")
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// matches pairs each line of a with the line of b it stays as in a
// longest common subsequence of lines (-1: changed or gone).
func matches(a, b []string) []int {
	m := make([]int, len(a))
	for i := range m {
		m[i] = -1
	}
	// Common start and end first: most edits are small, and the table
	// below is then built over the changed middle only.
	s := 0
	for s < len(a) && s < len(b) && a[s] == b[s] {
		m[s] = s
		s++
	}
	e := 0
	for e < len(a)-s && e < len(b)-s && a[len(a)-1-e] == b[len(b)-1-e] {
		m[len(a)-1-e] = len(b) - 1 - e
		e++
	}
	am, bm := a[s:len(a)-e], b[s:len(b)-e]
	if len(am) == 0 || len(bm) == 0 {
		return m
	}
	// A changed middle too large for the table: no line kept in it (the
	// merge then keeps both sides' middles, losing nothing).
	if len(am)*len(bm) > 4_000_000 {
		return m
	}
	l := make([][]int32, len(am)+1)
	for i := range l {
		l[i] = make([]int32, len(bm)+1)
	}
	for i := len(am) - 1; i >= 0; i-- {
		for j := len(bm) - 1; j >= 0; j-- {
			if am[i] == bm[j] {
				l[i][j] = l[i+1][j+1] + 1
			} else {
				l[i][j] = max(l[i+1][j], l[i][j+1])
			}
		}
	}
	for i, j := 0, 0; i < len(am) && j < len(bm); {
		switch {
		case am[i] == bm[j]:
			m[s+i] = s + j
			i++
			j++
		case l[i+1][j] >= l[i][j+1]:
			i++
		default:
			j++
		}
	}
	return m
}
