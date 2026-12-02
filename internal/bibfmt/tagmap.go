package bibfmt

import "strings"

// Refer, Web of Science and CSV exports describe a record with fields
// RIS also has, under other names: Refer's %J is RIS's JF, Web of
// Science's DI is DO, a CSV's "Publication Title" column is JF again. So
// each is read by renaming its fields to RIS tags and handing them to the
// shared table (tagged.go), which already knows where each lands for
// each type. A tagMap does the renaming, both ways: a field the table
// keeps in Entry.Extra is named there as its own format names it
// ("refer:%+", "wos:C1", "csv:Cited by"), not by the tag it passed
// through, so a person sees the name their file used.

// privateTag marks a field with no RIS tag. The table has no case for
// it, so it keeps it in Extra; the prefix cannot clash with a RIS tag.
const privateTag = "~"

// tagMap renames one format's fields to RIS tags.
type tagMap struct {
	format string
	toRIS  map[string]string
	// own is each RIS tag's name in the format, the first that maps to
	// it, for naming the fields the table keeps.
	own map[string]string
}

// newTagMap is the map of a format from its (own name, RIS tag) pairs.
func newTagMap(format string, pairs [][2]string) *tagMap {
	m := &tagMap{format: format, toRIS: make(map[string]string, len(pairs)), own: make(map[string]string, len(pairs))}
	for _, p := range pairs {
		m.add(p[0], p[1])
	}
	return m
}

// add maps one field.
func (m *tagMap) add(own, ris string) {
	m.toRIS[own] = ris
	if _, ok := m.own[ris]; !ok {
		m.own[ris] = own
	}
}

// ris is the RIS tag of a field, or a private tag the table keeps as it
// is.
func (m *tagMap) ris(own string) string {
	if t, ok := m.toRIS[own]; ok {
		return t
	}
	return privateTag + own
}

// extraKey is the Entry.Extra key of a field the table kept: the
// format's own name for it.
func (m *tagMap) extraKey(tag string) string {
	if own, ok := strings.CutPrefix(tag, privateTag); ok {
		return m.format + ":" + own
	}
	if own, ok := m.own[tag]; ok {
		return m.format + ":" + own
	}
	return m.format + ":" + tag
}
