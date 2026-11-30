package run

import (
	"net/url"
	"path"
	"strings"

	"hearth/scripts/copilot-eval/corpus"
)

// Source is a numbered source as the Copilot streams it.
type Source struct {
	N      int    `json:"n"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Link   string `json:"link"`
	Detail string `json:"detail,omitempty"`
}

// matcher finds the corpus document a source is: a file by its place in
// Ada's tree (where its link opens), anything else by its kind and title
// (titles are unique within a kind in the corpus; a file that is not
// where Ada's tree would have it, such as one of Ben's, by its name).
type matcher struct {
	byPath  map[string]string
	byTitle map[string]map[string][]string
}

func newMatcher(c *corpus.Corpus) *matcher {
	m := &matcher{byPath: map[string]string{}, byTitle: map[string]map[string][]string{}}
	for _, d := range c.Docs {
		kind := d.Kind
		switch {
		case d.Kind == "note":
			// Notes are Markdown files under /Notebooks.
			m.byPath["/Notebooks/"+d.Path+".md"] = d.ID
			kind = "file"
		case d.Kind == "file" && d.Owner == corpus.Ada:
			m.byPath[d.Path] = d.ID
		case d.Kind == "file" && d.Owner == corpus.TeamFinance:
			m.byPath["/Finance/"+d.Path] = d.ID
		case d.Kind == "file" && d.Owner == corpus.TeamExecutive:
			m.byPath["/Executive/"+d.Path] = d.ID
		}
		title := d.Title
		if d.Kind == "note" {
			title += ".md"
		}
		if m.byTitle[kind] == nil {
			m.byTitle[kind] = map[string][]string{}
		}
		m.byTitle[kind][title] = append(m.byTitle[kind][title], d.ID)
	}
	return m
}

// doc is the corpus document of a source ("" when it is none, such as a
// folder or something the corpus did not put there).
func (m *matcher) doc(s Source) string {
	if s.Kind == "file" {
		if p, ok := strings.CutPrefix(s.Link, "/files/all"); ok {
			if un, err := url.PathUnescape(p); err == nil {
				if id, ok := m.byPath[path.Clean("/"+un)]; ok {
					return id
				}
			}
		}
	}
	if ids := m.byTitle[s.Kind][s.Title]; len(ids) == 1 {
		return ids[0]
	}
	return ""
}
