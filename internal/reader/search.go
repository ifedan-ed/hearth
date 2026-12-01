package reader

import (
	"context"
	"strconv"
	"strings"

	"hearth/internal/files"
	"hearth/internal/index"
)

// Searching the words of every book and PDF one can read, for Library's
// search (the titles, authors and shelves are matched in the browser,
// from the Library's own list): the content index's word finder alone,
// narrowed to PDFs and EPUBs, so an answer is one indexed query, never a
// scan of files and never a call to an embedding model. Each place found
// is a page of a PDF (or a book's chapter, once books are indexed) with
// the words around it, and opens the reader there.

// MaxLibraryHits is the most files a Library search lists.
const MaxLibraryHits = 20

// bookMimes are the kinds of file the reader opens.
var bookMimes = []string{"application/pdf", "application/epub+zip"}

// LibraryHit is a book or PDF whose words matched, with its best places.
type LibraryHit struct {
	File  int64  `json:"file"`
	Kind  string `json:"kind" enum:"pdf,epub"`
	Title string `json:"title"`
	Path  string `json:"path"`
	// Places are where the words are, best first, at most three.
	Places []Found `json:"places"`
}

// LibrarySearch is what a Library search found in the text of books.
type LibrarySearch struct {
	Hits []LibraryHit `json:"hits"`
	// State: "ready", or "off" when the server has no content index.
	State string `json:"state" enum:"ready,off"`
}

// SearchLibrary finds words in the text of the person's books and PDFs.
func (s *Service) SearchLibrary(ctx context.Context, u files.User, text string) (LibrarySearch, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return LibrarySearch{}, index.ErrEmptyQuery
	}
	if s.content == nil {
		return LibrarySearch{Hits: []LibraryHit{}, State: "off"}, nil
	}
	res, err := s.content.Search(ctx, index.Viewer{ID: u.ID, Files: u}, index.Query{
		Text: text, Kinds: []string{"file"}, Mimes: bookMimes, Match: index.MatchWords, Limit: MaxLibraryHits,
	})
	if err != nil {
		return LibrarySearch{}, err
	}
	out := LibrarySearch{Hits: make([]LibraryHit, 0, len(res.Hits)), State: "ready"}
	for _, h := range res.Hits {
		id, err := strconv.ParseInt(h.Ref, 10, 64)
		if err != nil {
			continue
		}
		hit := LibraryHit{File: id, Kind: KindPDF, Title: h.Title, Path: h.Path, Places: []Found{}}
		if h.Mime == "application/epub+zip" {
			hit.Kind = KindEPUB
		}
		for _, p := range h.Passages {
			if len(hit.Places) == 3 {
				break
			}
			if hit.Kind == KindPDF {
				hit.Places = append(hit.Places, pdfPlace(p))
				continue
			}
			hit.Places = append(hit.Places, bookPlace(p))
		}
		out.Hits = append(out.Hits, hit)
	}
	return out, nil
}

// chapterOf is the chapter a book's passage is under: the index's text
// of a book heads each chapter "--- Chapter N ---" (1-based); -1 when it
// has no such heading.
func chapterOf(heading string) int {
	if n, ok := strings.CutPrefix(heading, "Chapter "); ok {
		if v, err := strconv.Atoi(n); err == nil && v >= 1 {
			return v - 1
		}
	}
	return -1
}
