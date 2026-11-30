package reader

import (
	"context"
	"path"
	"strings"

	"hearth/internal/files"
)

// Contents is a file's title and, for an EPUB, its chapters and table of
// contents: what Open gives, without putting the file at the top of the
// person's Library. The Copilot's book tools read a book's contents this
// way, so asking about a book is not taken for reading it.
func (s *Service) Contents(ctx context.Context, u files.User, id int64) (Opened, error) {
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return Opened{}, err
	}
	out := Opened{File: n, Kind: kind, Title: strings.TrimSuffix(n.Name, path.Ext(n.Name)), Marks: []Mark{}}
	if kind != KindEPUB {
		return out, nil
	}
	b, err := s.book(ctx, u, n)
	if err != nil {
		return Opened{}, err
	}
	if b.Title != "" {
		out.Title = b.Title
	}
	out.Author, out.Language, out.Chapters, out.TOC = b.Author, b.Language, b.Chapters, b.TOC
	return out, nil
}
