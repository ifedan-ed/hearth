package notes

// Moving a section to another notebook, and putting two sections
// together. A section is a folder, so its files move as in Files, keeping
// their ids, versions and shares; what is Notes' own goes with them: the
// pictures its pages show, its colour, where other pages are filed in it,
// and the links by name, which are looked at again and written anew only
// where they would no longer find their page (relink).

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/order"
)

var (
	// ErrSectionElsewhere: links by name and versions stay within one
	// person's files, so a section does too.
	ErrSectionElsewhere = fault.Invalid("section_elsewhere", "A section can go only to a notebook of the same owner")
	// ErrIntoDiary: a diary is its days.
	ErrIntoDiary = fault.Invalid("into_diary", "A diary holds only its days")
	// ErrSameSection: a section merged with itself.
	ErrSameSection = fault.Invalid("same_section", "Choose another section")
)

// sectionAt is a section with its notebook, as one sees them.
type sectionAt struct {
	files.Node
	entry store.NoteEntryRow
	nb    files.Node
}

func (s *Service) sectionAt(ctx context.Context, u files.User, id int64) (sectionAt, error) {
	n, e, err := s.visibleDir(ctx, u, id, "section")
	if err != nil {
		return sectionAt{}, err
	}
	nb, err := s.files.Stat(ctx, u, path.Dir(n.Path))
	return sectionAt{Node: n, entry: e, nb: nb}, err
}

// notDiary refuses a notebook that is a diary.
func (s *Service) notDiary(ctx context.Context, ids ...int64) error {
	st, err := s.settingsOf(ctx, ids)
	for _, x := range st {
		if x.Kind == KindDiary {
			return ErrIntoDiary
		}
	}
	return err
}

// MoveSection moves a section to another notebook of the same owner,
// last among its sections, under a free name.
func (s *Service) MoveSection(ctx context.Context, u files.User, sectionID, notebookID int64) (NoteSection, error) {
	sec, err := s.sectionAt(ctx, u, sectionID)
	if err != nil {
		return NoteSection{}, err
	}
	nb, nbEntry, err := s.visibleDir(ctx, u, notebookID, "notebook")
	if err != nil {
		return NoteSection{}, err
	}
	if err := s.refuseDefault(ctx, u, sectionID); err != nil {
		return NoteSection{}, err
	}
	switch {
	case !nb.Perm.Has(files.PermCreate) || !sec.Perm.Has(files.PermUpdate|files.PermDelete):
		return NoteSection{}, files.ErrForbidden
	case sec.nb.ID == nb.ID:
		return NoteSection{ID: sec.ID, Name: sec.Name}, nil
	case sec.entry.StorageKey != nbEntry.StorageKey:
		return NoteSection{}, ErrSectionElsewhere
	}
	if err := s.notDiary(ctx, nb.ID, sec.nb.ID); err != nil {
		return NoteSection{}, err
	}
	pages, was, err := s.linksBefore(ctx, u, sec.Path)
	if err != nil {
		return NoteSection{}, err
	}
	if err := s.takeResources(ctx, u, pages, sec.nb.Path, nb.Path); err != nil {
		return NoteSection{}, err
	}
	_, there, err := s.files.List(ctx, u, nb.Path)
	if err != nil {
		return NoteSection{}, err
	}
	moved, _, err := s.files.Move(ctx, u, sec.Path, freeFolder(nb.Path, sec.Name, namesOf(there)), false, nil)
	if err != nil {
		return NoteSection{}, err
	}
	// From here on the section is moved: what follows is put right as far
	// as it can be, and what cannot is logged, not answered as a failure.
	ctx = context.WithoutCancel(ctx)
	s.carrySettings(ctx, u, sec, nb, moved.Name)
	s.refile(ctx, u, sec.entry, nbEntry.Path+"/"+moved.Name)
	s.relink(ctx, u, was)
	return NoteSection{ID: moved.ID, Name: moved.Name}, nil
}

// MergeSection puts a section's pages after another's, of the same owner,
// and takes the empty section away. A page whose name the other has gets
// a number behind it.
func (s *Service) MergeSection(ctx context.Context, u files.User, fromID, intoID int64) (NoteSection, error) {
	if fromID == intoID {
		return NoteSection{}, ErrSameSection
	}
	from, err := s.sectionAt(ctx, u, fromID)
	if err != nil {
		return NoteSection{}, err
	}
	into, err := s.sectionAt(ctx, u, intoID)
	if err != nil {
		return NoteSection{}, err
	}
	if err := s.refuseDefault(ctx, u, fromID); err != nil {
		return NoteSection{}, err
	}
	switch {
	case from.entry.StorageKey != into.entry.StorageKey:
		return NoteSection{}, ErrSectionElsewhere
	case !into.Perm.Has(files.PermCreate) || !from.Perm.Has(files.PermUpdate|files.PermDelete):
		return NoteSection{}, files.ErrForbidden
	}
	if err := s.notDiary(ctx, from.nb.ID, into.nb.ID); err != nil {
		return NoteSection{}, err
	}
	if s.files.EndToEnd(ctx, u, from.Path+"/x") || s.files.EndToEnd(ctx, u, into.Path+"/x") {
		// Sealed pages: Hearth can neither read nor name them.
		return NoteSection{}, files.ErrCryptBoundary
	}
	// The merged list's order: the pages there, then these.
	first, err := s.Pages(ctx, u, intoID)
	if err != nil {
		return NoteSection{}, err
	}
	then, err := s.Pages(ctx, u, fromID)
	if err != nil {
		return NoteSection{}, err
	}
	pages, was, err := s.linksBefore(ctx, u, from.Path)
	if err != nil {
		return NoteSection{}, err
	}
	if from.nb.ID != into.nb.ID {
		if err := s.takeResources(ctx, u, pages, from.nb.Path, into.nb.Path); err != nil {
			return NoteSection{}, err
		}
	}
	if err := s.moveInto(ctx, u, from.Path, into.Path); err != nil {
		return NoteSection{}, err
	}
	// From here on the sections are merged, as in MoveSection.
	ctx = context.WithoutCancel(ctx)
	s.putAfter(ctx, u, first, then)
	s.refile(ctx, u, from.entry, into.entry.Path)
	s.relink(ctx, u, was)
	s.dropSettings(ctx, u, from.nb, from.Name)
	s.dropEmpty(ctx, u, from.Path)
	return NoteSection{ID: into.ID, Name: into.Name}, nil
}

// namesOf are the names in a folder, lower case.
func namesOf(children []files.Node) map[string]bool {
	out := map[string]bool{}
	for _, c := range children {
		out[strings.ToLower(c.Name)] = true
	}
	return out
}

// freeFolder is a free path for a folder of this name in dir.
func freeFolder(dir, name string, taken map[string]bool) string {
	// freePath takes what follows the last dot for an ending: a folder's
	// name has none.
	p := freePath(dir, name+".md", func(n string) bool { return taken[strings.TrimSuffix(n, ".md")] })
	return strings.TrimSuffix(p, ".md")
}

// moveInto moves everything in one section's folder into another's, or
// nothing: when one thing cannot be moved (a locked file, a disk that
// refuses), those already moved go back, and the caller has changed
// nothing else yet. A page and the folder of its subpages keep one name.
func (s *Service) moveInto(ctx context.Context, u files.User, from, to string) (err error) {
	_, children, err := s.files.List(ctx, u, from)
	if err != nil {
		return err
	}
	_, there, err := s.files.List(ctx, u, to)
	if err != nil {
		return err
	}
	// Taken and named go by the name without a page's ending.
	base := func(n files.Node) string {
		if !n.IsDir && strings.EqualFold(path.Ext(n.Name), ".md") {
			return titleOf(n.Name)
		}
		return n.Name
	}
	taken := map[string]bool{}
	for _, c := range slices.Concat(there, children) {
		// Also what comes along: a number behind a name must not take the
		// name of another page on its way.
		taken[strings.ToLower(base(c))] = true
	}
	held := map[string]bool{}
	for _, c := range there {
		held[strings.ToLower(base(c))] = true
	}
	var done [][2]string
	defer func() {
		if err == nil {
			return
		}
		// The request may have ended: what moved goes back all the same.
		back := context.WithoutCancel(ctx)
		for _, m := range slices.Backward(done) {
			if _, _, e := s.files.Move(back, u, m[1], m[0], false, nil); e != nil {
				s.log.ErrorContext(ctx, "notes: a page of a merge that failed stayed where it went", "page", m[1], "err", e)
			}
		}
	}()
	move := func(a, b string) error {
		if _, _, err := s.files.Move(ctx, u, a, b, false, nil); err != nil {
			return err
		}
		done = append(done, [2]string{a, b})
		return nil
	}
	named := map[string]string{}
	for _, c := range children {
		b := base(c)
		k := strings.ToLower(b)
		if c.IsDir && c.Name == resourceDir && held[resourceDir] {
			// Pictures of subpages, kept by the section itself: named
			// apart (resourceName), they go side by side.
			_, pics, err := s.files.List(ctx, u, c.Path)
			if err != nil {
				return err
			}
			for _, p := range pics {
				if err := move(p.Path, to+"/"+resourceDir+"/"+p.Name); err != nil && !errors.Is(err, files.ErrExists) {
					return err
				}
			}
			continue
		}
		name, ok := named[k]
		if !ok {
			if name = b; held[k] {
				name = path.Base(freeFolder(to, b, taken))
				taken[strings.ToLower(name)] = true
			}
			named[k] = name
		}
		if err := move(c.Path, to+"/"+name+strings.TrimPrefix(c.Name, b)); err != nil {
			return err
		}
	}
	return nil
}

// dropEmpty takes a merged section's folder away, unless something came
// into it meanwhile (a page made on another device): then it stays.
func (s *Service) dropEmpty(ctx context.Context, u files.User, dir string) {
	_, left, err := s.files.List(ctx, u, dir)
	if err == nil {
		if slices.ContainsFunc(left, func(n files.Node) bool { return n.Name != resourceDir }) {
			s.log.InfoContext(ctx, "notes: a merged section is kept: it is not empty", "path", dir)
			return
		}
		err = s.files.Delete(ctx, u, dir, nil)
	}
	if err != nil {
		s.log.WarnContext(ctx, "notes: a merged section's empty folder stays", "path", dir, "err", err)
	}
}

// putAfter gives keys to the pages put into a section, and before them to
// those there that have none, so the list reads the pages there and then
// the others. A page whose key sorts so already is not written, and none
// is where no page has a key and the order of making says the same.
func (s *Service) putAfter(ctx context.Context, u files.User, there, put []NotePageInfo) {
	own := func(p NotePageInfo) bool { return p.Level == 0 && !p.Placed }
	all := slices.Concat(there, put)
	keyless := !slices.ContainsFunc(all, func(p NotePageInfo) bool { return own(p) && p.Order != "" })
	if keyless && slices.IsSortedFunc(slices.DeleteFunc(slices.Clone(all), func(p NotePageInfo) bool { return !own(p) }),
		func(a, b NotePageInfo) int { return a.Created.Compare(b.Created) }) {
		return
	}
	last := ""
	for _, p := range all {
		switch {
		case !own(p):
		case p.Order > last:
			last = p.Order
		default:
			key := order.Between(last, "")
			if err := s.setMeta(ctx, u, p.ID, doc.MetaChange{Order: &key}); err != nil {
				s.log.WarnContext(ctx, "notes: a merged page keeps its place", "page", p.ID, "err", err)
				continue
			}
			last = key
		}
	}
}

// takeResources copies the files the pages show from one notebook's
// _resources to another's (the originals stay: other pages may show
// them). Their addresses in the pages are relative and stay as they are.
func (s *Service) takeResources(ctx context.Context, u files.User, pages []listed, fromNB, toNB string) error {
	from, to := fromNB+"/"+resourceDir+"/", toNB+"/"+resourceDir+"/"
	done := map[string]bool{}
	for _, p := range pages {
		f, _, err := s.readFile(ctx, u, p.node)
		if err != nil {
			return err
		}
		for _, src := range doc.Resources(f.Doc) {
			rel, ok := strings.CutPrefix(path.Join(path.Dir(p.node.Path), src), from)
			if !ok || done[rel] {
				continue
			}
			if len(done) == 0 {
				if _, err := s.mkdirOnce(ctx, u, strings.TrimSuffix(to, "/")); err != nil {
					return err
				}
			}
			done[rel] = true
			if dir := path.Dir(rel); dir != "." {
				if _, err := s.mkdirOnce(ctx, u, to+dir); err != nil {
					return err
				}
			}
			if _, _, err := s.files.Copy(ctx, u, from+rel, to+rel, false, nil); err != nil && !errors.Is(err, files.ErrExists) && !errors.Is(err, files.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// carrySettings takes a moved section's colour to its new notebook's
// settings, last in the order when the sections there have one.
func (s *Service) carrySettings(ctx context.Context, u files.User, sec sectionAt, nb files.Node, name string) {
	st, err := s.settingsOf(ctx, []int64{sec.nb.ID, nb.ID})
	if err == nil {
		color, last := st[sec.nb.ID].Sections[sec.Name].Color, ""
		for _, x := range st[nb.ID].Sections {
			last = max(last, x.Order)
		}
		if color != "" || last != "" {
			err = s.changeSettings(ctx, u, nb, func(raw map[string]json.RawMessage) error {
				secs := sectionsOf(raw)
				m := map[string]json.RawMessage{}
				setKey(m, "color", color)
				if last != "" {
					setKey(m, "order", order.Between(last, ""))
				}
				secs[name] = m
				putSections(raw, secs)
				return nil
			})
		}
	}
	if err != nil {
		s.log.WarnContext(ctx, "notes: a moved section lost its colour", "section", sec.ID, "err", err)
	}
	s.dropSettings(ctx, u, sec.nb, sec.Name)
}

// dropSettings forgets a section that left a notebook.
func (s *Service) dropSettings(ctx context.Context, u files.User, nb files.Node, name string) {
	st, err := s.settingsOf(ctx, []int64{nb.ID})
	if _, has := st[nb.ID].Sections[name]; err == nil && !has {
		return
	}
	err = s.changeSettings(ctx, u, nb, func(raw map[string]json.RawMessage) error {
		secs := sectionsOf(raw)
		delete(secs, name)
		putSections(raw, secs)
		return nil
	})
	if err != nil {
		s.log.WarnContext(ctx, "notes: a section that left stays in the settings", "notebook", nb.ID, "err", err)
	}
}

// refile has the pages filed in a section, or in any section of a
// notebook, from elsewhere filed where it is now: e is the folder as it
// was, to its storage path now. One that lives there itself is no longer
// filed.
func (s *Service) refile(ctx context.Context, u files.User, e store.NoteEntryRow, to string) {
	was := strings.TrimPrefix(e.Path, Root+"/")
	to = strings.TrimPrefix(to, Root+"/")
	rows, err := s.q().NotePagesAlsoInUnder(ctx, store.NotePagesAlsoInUnderParams{StorageKey: e.StorageKey, Place: was})
	if err != nil {
		s.log.WarnContext(ctx, "notes: pages filed in a folder not found", "folder", e.ID, "err", err)
		return
	}
	for _, r := range rows {
		err := func() error {
			row, _, err := s.pageAt(ctx, u, r.ID)
			if err != nil {
				return err
			}
			places := []string{}
			for _, p := range row.AlsoIn {
				if p == was {
					p = to
				} else if rest, ok := strings.CutPrefix(p, was+"/"); ok {
					p = to + "/" + rest
				}
				if !slices.Contains(places, p) && !strings.HasPrefix(row.Path, Root+"/"+p+"/") {
					places = append(places, p)
				}
			}
			if slices.Equal(places, row.AlsoIn) {
				return nil
			}
			return s.setMeta(ctx, u, r.ID, doc.MetaChange{AlsoIn: &places})
		}()
		if err != nil {
			s.log.WarnContext(ctx, "notes: a page is filed where a section was", "page", r.ID, "err", err)
		}
	}
}

// linksBefore are a section folder's page files, and the links by name
// that moving them may lead astray, as they are now.
func (s *Service) linksBefore(ctx context.Context, u files.User, dir string) ([]listed, []store.NoteLinksAroundRow, error) {
	var found []listed
	if err := s.sectionFiles(ctx, u, dir, "", 0, &found); err != nil {
		return nil, nil, err
	}
	rows, _, err := s.rowsOf(ctx, u, found)
	if err != nil {
		return nil, nil, err
	}
	p := store.NoteLinksAroundParams{Ids: []string{}, Titles: []string{}}
	for _, r := range rows {
		p.Ids = append(p.Ids, r.ID)
		p.Titles = append(p.Titles, strings.ToLower(r.Title))
	}
	links, err := s.q().NoteLinksAround(ctx, p)
	return found, links, err
}

// relink looks at links again after their pages moved. One that still
// finds its page stays as written; another is written anew by the page's
// new name, in the file. Where that cannot be (a page one may not edit, or
// a link to one they may not see), the index goes on knowing the page, and the link opens it.
func (s *Service) relink(ctx context.Context, u files.User, was []store.NoteLinksAroundRow) {
	for len(was) > 0 {
		n := slices.IndexFunc(was, func(l store.NoteLinksAroundRow) bool { return l.FromID != was[0].FromID })
		if n < 0 {
			n = len(was)
		}
		if err := s.relinkPage(ctx, u, was[:n]); err != nil {
			s.log.WarnContext(ctx, "notes: links not written anew after a move", "page", was[0].FromID, "err", err)
		}
		was = was[n:]
	}
}

// relinkPage is relink for the links of one page.
func (s *Service) relinkPage(ctx context.Context, u files.User, links []store.NoteLinksAroundRow) error {
	q := s.q()
	id := links[0].FromID
	row, err := q.NotePage(ctx, id)
	if err != nil {
		return err
	}
	from := entryOf{id: row.FileID, key: row.StorageKey, path: row.Path}
	to := map[string]string{}
	var lost []store.NoteLinksAroundRow
	for _, l := range links {
		if s.resolve(ctx, q, from.key, from.path, l.Target) == l.ToID {
			continue
		}
		lost = append(lost, l)
		if name := s.nameFor(ctx, u, from, l.ToID); name != "" {
			to[l.Target] = name
		}
	}
	if len(lost) == 0 {
		return nil
	}
	write := func() error {
		_, n, err := s.pageAt(ctx, u, id)
		if err != nil {
			return err
		}
		if !canEdit(n) {
			return ErrReadOnly
		}
		f, n, err := s.readFile(ctx, u, n)
		if err != nil {
			return err
		}
		d, changed := doc.MapTargets(f.Doc, func(l doc.PageLink) string { return to[l.Target] })
		if !changed {
			return nil
		}
		if _, err := s.write(ctx, u, id, n, f, d, doc.MetaChange{}); err != nil {
			return err
		}
		s.reindexed(ctx, id)
		return nil
	}
	err = write()
	if errors.Is(err, ErrChanged) {
		err = write()
	}
	if err == nil {
		lost = slices.DeleteFunc(lost, func(l store.NoteLinksAroundRow) bool { return to[l.Target] != "" })
	}
	for _, l := range lost {
		if err := q.SetNoteLinkTarget(ctx, store.SetNoteLinkTargetParams{FromID: l.FromID, Seq: l.Seq, ToID: l.ToID}); err != nil {
			return err
		}
	}
	if errors.Is(err, ErrReadOnly) || errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
