package typst

// Choosing the bundled fonts a compile needs.
//
// typst reads every font in its font folder before it compiles anything:
// it opens each file and works out its family and the characters it has.
// For the bundled set that is about 8 ms a compile, most of it the 33 MB
// Chinese, Japanese and Korean font. Hearth's own documents (the signing
// record and statement) know their text before they compile, so they can
// let typst see only the fonts that text could be set in: the jail lets
// the compile list the fonts folder and read only those files
// (confined.Dir.AllowRead), and typst skips the files it cannot open.
//
// The choice must never change the PDF. typst sets each piece of text in
// the first family of the document's list whose font has every character
// of it, and falls back to any font in its book only when none of the
// list has. So FontsFor keeps, for every character and every cluster of
// characters (a letter with its marks, an emoji sequence), each family up
// to and including the first that has all of it in every one of its
// files, and keeps the whole folder when some text has no such family in
// a list (typst would then search all fonts). A family is kept whole, so
// typst picks the same weight from it. What a font has is read from its
// own character map (cmap), the table typst reads too.

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
)

// fontFile is one bundled font: its file name, its family as typst names
// it (lower case, as typst matches) and the characters it has.
type fontFile struct {
	name   string
	family string
	has    runeSet
	// typstFamily is the family as typst writes it (case kept), and
	// mono and serif its flags: what typst's fallback compares
	// (docfonts.go). From families.json; empty without it.
	typstFamily string
	mono, serif bool
}

// runeSet is a set of characters as sorted, non-overlapping ranges.
type runeSet [][2]rune

func (s runeSet) contains(r rune) bool {
	i := sort.Search(len(s), func(i int) bool { return s[i][1] >= r })
	return i < len(s) && s[i][0] <= r
}

// fontExt are the files typst takes as fonts.
var fontExt = map[string]bool{".ttf": true, ".otf": true}

// loadFonts reads the family and character map of every font in dir. Only
// those two tables are read, not the glyphs (a few hundred KB of the CJK
// font's 16 MB).
//
// The fonts are kept in the order the directory lists them, unsorted:
// that is the order typst's own font search (fontdb) finds them in, and
// typst breaks a tie between two equally good faces (weight 500 asked
// for, 400 and 600 there) by that order. The preview builds its font
// book in the same order (FontOrder), or it would pick the other face.
func loadFonts(dir string) ([]fontFile, error) {
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	ents, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return nil, err
	}
	// typst's own family names (families.json, written by
	// web/scripts/typst-fonts.mjs with typst's reader): typst names some
	// fonts by rules and exceptions of its own, which the name table
	// alone does not give. Without the file, the name table's family.
	names := map[string]struct{ Family, Flags string }{}
	if data, err := os.ReadFile(filepath.Join(dir, "families.json")); err == nil {
		if err := json.Unmarshal(data, &names); err != nil {
			return nil, fmt.Errorf("typst: %s/families.json: %w", dir, err)
		}
	}
	var out []fontFile
	for _, e := range ents {
		if e.IsDir() || !fontExt[strings.ToLower(filepath.Ext(e.Name()))] {
			continue
		}
		f, err := readFont(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("typst: font %s: %w", e.Name(), err)
		}
		f.name = e.Name()
		if n, ok := names[e.Name()]; ok {
			f.family, f.typstFamily = strings.ToLower(n.Family), n.Family
			f.mono, f.serif = strings.Contains(n.Flags, "MONOSPACE"), strings.Contains(n.Flags, "SERIF")
		}
		out = append(out, f)
	}
	return out, nil
}

// readFont reads one font's family name and character map.
func readFont(path string) (fontFile, error) {
	fh, err := os.Open(path)
	if err != nil {
		return fontFile{}, err
	}
	defer fh.Close()
	var head [12]byte
	if _, err := io.ReadFull(fh, head[:]); err != nil {
		return fontFile{}, err
	}
	// A collection (.ttc, .otc): its first font, whose place follows the
	// number of fonts.
	if string(head[:4]) == "ttcf" {
		var at [4]byte
		if _, err := io.ReadFull(fh, at[:]); err != nil {
			return fontFile{}, err
		}
		if _, err := fh.Seek(int64(binary.BigEndian.Uint32(at[:])), io.SeekStart); err != nil {
			return fontFile{}, err
		}
		if _, err := io.ReadFull(fh, head[:]); err != nil {
			return fontFile{}, err
		}
	}
	n := int(binary.BigEndian.Uint16(head[4:6]))
	dirb := make([]byte, 16*n)
	if _, err := io.ReadFull(fh, dirb); err != nil {
		return fontFile{}, err
	}
	table := func(tag string) ([]byte, error) {
		for i := 0; i < n; i++ {
			rec := dirb[16*i:]
			if string(rec[:4]) == tag {
				off, ln := binary.BigEndian.Uint32(rec[8:12]), binary.BigEndian.Uint32(rec[12:16])
				if ln > 32<<20 {
					return nil, fmt.Errorf("%s table too large", tag)
				}
				b := make([]byte, ln)
				if _, err := fh.ReadAt(b, int64(off)); err != nil {
					return nil, err
				}
				return b, nil
			}
		}
		return nil, fmt.Errorf("no %s table", tag)
	}
	nameT, err := table("name")
	if err != nil {
		return fontFile{}, err
	}
	family := fontName(nameT, 16)
	if family == "" {
		family = fontName(nameT, 1)
	}
	if family == "" {
		return fontFile{}, errors.New("no family name")
	}
	cmapT, err := table("cmap")
	if err != nil {
		return fontFile{}, err
	}
	has, err := readCmap(cmapT)
	if err != nil {
		return fontFile{}, err
	}
	return fontFile{family: strings.ToLower(family), has: has}, nil
}

// fontName finds name id in the name table: a Unicode record (UTF-16),
// else a Macintosh Roman one (read as Latin-1, which family names are).
func fontName(t []byte, id uint16) string {
	if len(t) < 6 {
		return ""
	}
	count, strOff := int(binary.BigEndian.Uint16(t[2:4])), int(binary.BigEndian.Uint16(t[4:6]))
	mac := ""
	for i := 0; i < count && 6+12*i+12 <= len(t); i++ {
		r := t[6+12*i:]
		pid, eid, nid := binary.BigEndian.Uint16(r[0:2]), binary.BigEndian.Uint16(r[2:4]), binary.BigEndian.Uint16(r[6:8])
		ln, off := int(binary.BigEndian.Uint16(r[8:10])), int(binary.BigEndian.Uint16(r[10:12]))
		if nid != id || strOff+off+ln > len(t) {
			continue
		}
		b := t[strOff+off : strOff+off+ln]
		switch {
		case pid == 0 || (pid == 3 && (eid == 1 || eid == 10)):
			u := make([]uint16, len(b)/2)
			for j := range u {
				u[j] = binary.BigEndian.Uint16(b[2*j:])
			}
			return string(utf16.Decode(u))
		case pid == 1 && eid == 0 && mac == "":
			rs := make([]rune, len(b))
			for j, c := range b {
				rs[j] = rune(c)
			}
			mac = string(rs)
		}
	}
	return mac
}

// readCmap reads the characters of every Unicode subtable (Unicode
// platform, or Windows BMP and full repertoire), as typst's font library
// looks a character up in each of them. Formats 4, 12 and 13 are read;
// 14 (variation sequences) maps no characters of its own. Any other
// format in a Unicode subtable is refused, so a font this cannot read is
// found when the server starts, never guessed at.
func readCmap(t []byte) (runeSet, error) {
	if len(t) < 4 {
		return nil, errors.New("short cmap")
	}
	var ranges [][2]rune
	n := int(binary.BigEndian.Uint16(t[2:4]))
	for i := 0; i < n && 4+8*i+8 <= len(t); i++ {
		r := t[4+8*i:]
		pid, eid, off := binary.BigEndian.Uint16(r[0:2]), binary.BigEndian.Uint16(r[2:4]), int(binary.BigEndian.Uint32(r[4:8]))
		if !(pid == 0 || (pid == 3 && (eid == 1 || eid == 10))) || off+2 > len(t) {
			continue
		}
		s := t[off:]
		switch format := binary.BigEndian.Uint16(s[0:2]); format {
		case 4:
			if len(s) < 14 {
				return nil, errors.New("short cmap format 4")
			}
			segs := int(binary.BigEndian.Uint16(s[6:8])) / 2
			if len(s) < 16+8*segs {
				return nil, errors.New("short cmap format 4")
			}
			ends, starts := s[14:], s[16+2*segs:]
			deltas, rangeOffs := s[16+4*segs:], s[16+6*segs:]
			for k := 0; k < segs; k++ {
				end, start := rune(binary.BigEndian.Uint16(ends[2*k:])), rune(binary.BigEndian.Uint16(starts[2*k:]))
				delta, ro := binary.BigEndian.Uint16(deltas[2*k:]), int(binary.BigEndian.Uint16(rangeOffs[2*k:]))
				if start > end || start == 0xFFFF {
					continue
				}
				if ro == 0 {
					// Every character in the segment maps to (c+delta):
					// glyph 0 (none) for at most one of them.
					for c := start; c <= end; c++ {
						if uint16(c)+delta != 0 {
							ranges = append(ranges, [2]rune{c, c})
						}
					}
					continue
				}
				for c := start; c <= end; c++ {
					// The glyph index array entry, addressed from the
					// idRangeOffset word itself (the format's own rule).
					p := 16 + 6*segs + 2*k + ro + 2*int(c-start)
					if p+2 <= len(s) && binary.BigEndian.Uint16(s[p:]) != 0 {
						ranges = append(ranges, [2]rune{c, c})
					}
				}
			}
		case 12, 13:
			if len(s) < 16 {
				return nil, fmt.Errorf("short cmap format %d", format)
			}
			groups := int(binary.BigEndian.Uint32(s[12:16]))
			if len(s) < 16+12*groups {
				return nil, fmt.Errorf("short cmap format %d", format)
			}
			for k := 0; k < groups; k++ {
				g := s[16+12*k:]
				start, end, gid := rune(binary.BigEndian.Uint32(g[0:4])), rune(binary.BigEndian.Uint32(g[4:8])), binary.BigEndian.Uint32(g[8:12])
				if start > end || end > unicode.MaxRune {
					continue
				}
				if format == 12 && gid == 0 {
					// Glyph 0 is the missing glyph: the first character
					// has none, the rest have the following glyphs.
					start++
				}
				if format == 13 && gid == 0 {
					continue
				}
				if start <= end {
					ranges = append(ranges, [2]rune{start, end})
				}
			}
		case 14:
		default:
			return nil, fmt.Errorf("cmap format %d is not read", format)
		}
	}
	return merge(ranges), nil
}

// merge sorts ranges and joins the ones that touch or overlap.
func merge(rs [][2]rune) runeSet {
	sort.Slice(rs, func(i, j int) bool { return rs[i][0] < rs[j][0] })
	var out runeSet
	for _, r := range rs {
		if k := len(out) - 1; k >= 0 && r[0] <= out[k][1]+1 {
			out[k][1] = max(out[k][1], r[1])
			continue
		}
		out = append(out, r)
	}
	return out
}

// familyHas says whether every file of a family has every character in
// unit (all: typst sets unit in it, whichever weight it picks), and
// whether some file has all of unit (some: it may, in that weight).
func familyHas(files []fontFile, unit []rune) (all, some bool) {
	all = true
	for _, f := range files {
		has := true
		for _, r := range unit {
			if !f.has.contains(r) {
				has = false
				break
			}
		}
		all, some = all && has, some || has
	}
	return all, some
}

// FontUse is text and the font list it is set in, as the document's
// text(font: ...) gives it (families in fallback order).
type FontUse struct {
	Families []string
	Texts    []string
}

// FontsFor names the bundled font files a document needs, given each
// font list it sets text in and the text set in it. nil means all of
// them: some text has no family in its list that draws it, so typst
// would search every font; or a listed family is not one this reader
// knows by that name, so it cannot tell. See the top of this file for
// why the choice is exact.
func (e *Engine) FontsFor(uses ...FontUse) []string {
	if e == nil {
		return nil
	}
	keep := map[string]bool{}
	for _, u := range uses {
		fams := make([]string, len(u.Families))
		for i, f := range u.Families {
			fams[i] = strings.ToLower(f)
			if len(e.families[fams[i]]) == 0 {
				return nil
			}
		}
		if len(fams) == 0 {
			return nil
		}
		// The first family sets what no character decides (an empty
		// line's height), so it is always there.
		keep[fams[0]] = true
		var seen unitSeen
		for _, t := range u.Texts {
			if !forUnits(t, &seen, func(unit []rune) bool { return e.keepFor(fams, unit, keep) }) {
				return nil
			}
		}
	}
	var out []string
	for _, f := range e.fonts {
		if keep[f.family] {
			out = append(out, f.name)
		}
	}
	return out
}

// keepFor marks in keep the families of fams that unit needs, and says
// whether one of them has all of it.
//
// The first family that has all of it in every weight is where typst
// sets it at the latest. One before it that has it in some weights may
// set it in those, so it is kept too; one that has none of it gives
// typst nothing for it.
func (e *Engine) keepFor(fams []string, unit []rune, keep map[string]bool) bool {
	for _, fam := range fams {
		all, some := familyHas(e.families[fam], unit)
		if some {
			keep[fam] = true
		}
		if all {
			return true
		}
	}
	return false
}

// unitSeen remembers the pieces already decided, so a long record's
// thousands of repeated letters cost a lookup each.
type unitSeen struct {
	ascii [128]bool
	runes map[rune]bool
	multi map[string]bool
}

// forUnits calls fn with each piece of s a font is chosen for, once
// each (seen): every character on its own, and every cluster of more
// than one (a character with the marks, joiners, variation selectors
// and emoji modifiers that follow it), as typst's shaping may treat
// either. Line breaks and tabs are never drawn. It stops, false, when fn
// does.
func forUnits(s string, seen *unitSeen, fn func([]rune) bool) bool {
	if seen.runes == nil {
		seen.runes, seen.multi = map[rune]bool{}, map[string]bool{}
	}
	single := func(r rune) bool {
		if r < 128 {
			if seen.ascii[r] {
				return true
			}
			seen.ascii[r] = true
		} else {
			if seen.runes[r] {
				return true
			}
			seen.runes[r] = true
		}
		return fn([]rune{r})
	}
	start, n := 0, 0 // the cluster being read: its first byte and its characters
	cluster := func(end int) bool {
		if n > 1 && !seen.multi[s[start:end]] {
			seen.multi[s[start:end]] = true
			return fn([]rune(s[start:end]))
		}
		return true
	}
	joined := false
	for i, r := range s {
		if r == '\n' || r == '\t' || r == '\r' {
			if !cluster(i) {
				return false
			}
			n, joined = 0, false
			continue
		}
		if !single(r) {
			return false
		}
		if n > 0 && (joined || extends(r)) {
			n++
		} else {
			if !cluster(i) {
				return false
			}
			start, n = i, 1
		}
		joined = r == 0x200D
	}
	return cluster(len(s))
}

// extends says whether r belongs to the cluster before it.
func extends(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) || r == 0x200D || r == 0x200C ||
		(r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF) || (r >= 0x1F3FB && r <= 0x1F3FF) ||
		(r >= 0xE0020 && r <= 0xE007F)
}

// timeless are what differs between two compiles of the same document:
// the times typst writes, and the document and instance identifiers it
// makes from them.
var timeless = regexp.MustCompile(`D:\d{14}[^)]*|\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[^<"]*|(?:instanceID|documentID|InstanceID|DocumentID)>[^<]*|/ID \[[^\]]*\]`)

// Timeless is pdf without them, for tests that two compiles made the
// same PDF.
func Timeless(pdf []byte) []byte { return timeless.ReplaceAll(pdf, nil) }
