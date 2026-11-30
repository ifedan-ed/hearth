package notes

import (
	"context"
	"errors"
	"path"
	"strings"
	"sync"
	"time"

	"hearth/internal/files"
)

// Reindex builds one person's Notes index again from their files alone
// (`hearth notes reindex`; docs/notes-v2.md, B1: the index is a cache,
// the files are the truth). Every page file under /Notebooks is read and
// indexed whatever the index held, every notebook's settings file read,
// and the rows of files that are no longer pages dropped. The co-editing
// state is left: it is the one thing no file holds (a page whose file
// changed loses it, as on any outside change). Pages are read by a few
// workers at once; 10,000 pages are in well under the two minutes of B6.

// ReindexReport says what a reindex did.
type ReindexReport struct {
	Notebooks int           `json:"notebooks"`
	Pages     int           `json:"pages"`
	Dropped   int           `json:"dropped"`
	Failed    []string      `json:"failed,omitempty"`
	Took      time.Duration `json:"took"`
}

// reindexWorkers is how many pages are read and indexed at once.
const reindexWorkers = 8

// Reindex is the reindex of u's own notebooks.
func (s *Service) Reindex(ctx context.Context, u files.User) (ReindexReport, error) {
	t0 := time.Now()
	var rep ReindexReport
	_, books, err := s.files.List(ctx, u, "/"+Root)
	if errors.Is(err, files.ErrNotFound) {
		return rep, s.dropMissing(ctx, u, nil, &rep)
	}
	if err != nil {
		return rep, err
	}
	var pages []files.Node
	for _, nb := range subfolders(books) {
		if nb.Mount != "" {
			continue // a share: its owner's index
		}
		rep.Notebooks++
		if err := s.walkPages(ctx, u, nb.Path, 0, &pages); err != nil {
			return rep, err
		}
		if b, sn, err := s.readPage(ctx, u, path.Join(nb.Path, SettingsFile)); err == nil {
			if err := s.indexNotebook(ctx, nb.ID, sn.ID, sn.ETag, b); err != nil {
				return rep, err
			}
		} else if !errors.Is(err, files.ErrNotFound) {
			rep.Failed = append(rep.Failed, path.Join(nb.Path, SettingsFile)+": "+err.Error())
		}
	}
	jobs := make(chan files.Node)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range reindexWorkers {
		wg.Go(func() {
			for n := range jobs {
				_, err := s.indexNode(ctx, u, n)
				mu.Lock()
				if err != nil {
					rep.Failed = append(rep.Failed, n.Path+": "+err.Error())
				} else {
					rep.Pages++
				}
				mu.Unlock()
			}
		})
	}
	for _, n := range pages {
		jobs <- n
	}
	close(jobs)
	wg.Wait()
	if err := s.dropMissing(ctx, u, pages, &rep); err != nil {
		return rep, err
	}
	rep.Took = time.Since(t0)
	return rep, ctx.Err()
}

// walkPages collects the page files of a notebook: every .md file under
// its sections, at any depth, but not in _resources or hidden folders.
func (s *Service) walkPages(ctx context.Context, u files.User, dir string, depth int, out *[]files.Node) error {
	_, children, err := s.files.List(ctx, u, dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		if strings.HasPrefix(c.Name, ".") || c.Name == resourceDir {
			continue
		}
		switch {
		case c.IsDir && depth < 16:
			if err := s.walkPages(ctx, u, c.Path, depth+1, out); err != nil {
				return err
			}
		case !c.IsDir && depth >= 1 && strings.HasSuffix(strings.ToLower(c.Name), ".md"):
			*out = append(*out, c)
		}
	}
	return nil
}

// dropMissing removes the index rows of u's files that are not pages any
// more (seen: the pages found).
func (s *Service) dropMissing(ctx context.Context, u files.User, seen []files.Node, rep *ReindexReport) error {
	keep := map[int64]bool{}
	for _, n := range seen {
		keep[n.ID] = true
	}
	key := "home:" + itoa(u.ID)
	rows, err := s.q().NotePageFilesIn(ctx, []string{key})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if !keep[r.FileID] {
			if err := s.q().DeleteNotePage(ctx, r.ID); err != nil {
				return err
			}
			rep.Dropped++
		}
	}
	return nil
}
