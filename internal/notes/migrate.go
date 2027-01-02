package notes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/order"
)

func nowUnix() int64 { return time.Now().Unix() }

// The migration of a person's notebooks to syntax v2 (`hearth notes
// migrate`; docs/notes-v2.md, B10). For each page it writes, in one write
// of the page file:
//
//  1. its links in the old form, [text](note:<id>), as [[Page|text]]
//     (only the blocks holding them are written anew; a link to a page
//     that is gone stays as it was, and is counted);
//  2. its place, from the database's position, as an order key, for every
//     page of a section where any page had a position (so the section
//     sorts exactly as before);
//  3. the other sections it was filed in, from the database, as also-in;
//
// then 4. moves each OneNote subpage (onenote-level 2 or 3) into the
// folder of the page above it, beside that page (Asthma.md and Asthma/).
// Per notebook, the colours and order the database held go into its
// settings file. Nothing else: a page that needs none of it is not
// written, and its bytes and etag stay.
//
// The rules it keeps: the dry run (the default) writes nothing and says
// what it would do; a run writes a ledger row per change with the etag
// before and after and the version that keeps the old content (labelled,
// so Files never thins it out); running it twice changes nothing (each
// step reads what the files already say); a run killed anywhere is
// finished by running it again; --undo puts back every file the ledger
// names that is still as the migration left it, and lists those edited
// since. The database's old columns are not cleared: the readers prefer
// the files and the dump of the deploy is the way back for the tables.
// Pages whose co-editing state holds edits no file has yet are left and
// listed (they are folded into their files at their next opening).

// MigrateOptions choose what a migration does.
type MigrateOptions struct {
	// Apply writes; without it the run is a dry run.
	Apply bool
	// Undo puts back the files of the runs in the ledger (Run: one run;
	// empty: all).
	Undo bool
	Run  string
}

// MigrateReport is what a migration did, or would do.
type MigrateReport struct {
	Run       string        `json:"run"`
	DryRun    bool          `json:"dryRun"`
	Notebooks int           `json:"notebooks"`
	Pages     int           `json:"pages"`
	Untouched int           `json:"untouched"`
	Written   int           `json:"written"`
	Moved     int           `json:"moved"`
	Settings  int           `json:"settings"`
	Links     int           `json:"links"`
	Broken    int           `json:"brokenLinks"`
	Orders    int           `json:"orders"`
	Placed    int           `json:"placements"`
	Waiting   []string      `json:"waiting,omitempty"`
	Left      []string      `json:"left,omitempty"`
	Changes   []PageMigrate `json:"changes,omitempty"`
	Undone    int           `json:"undone,omitempty"`
	Failed    []string      `json:"failed,omitempty"`
	// Refused are pages whose change the save could not write exactly
	// (doc.ErrNotExact): left as they are, listed for a look by hand.
	Refused []string `json:"refused,omitempty"`
}

// PageMigrate is one page's change.
type PageMigrate struct {
	Path   string   `json:"path"`
	MoveTo string   `json:"moveTo,omitempty"`
	What   []string `json:"what"`
}

// versionLabel names the version a migration keeps of a file.
func versionLabel(run string) string { return "Before the Notes migration " + run }

// Migrate migrates u's own notebooks (or undoes a migration).
func (s *Service) Migrate(ctx context.Context, u files.User, opt MigrateOptions) (*MigrateReport, error) {
	if opt.Undo {
		return s.undoMigration(ctx, u, opt.Run)
	}
	rep := &MigrateReport{Run: opt.Run, DryRun: !opt.Apply}
	if rep.Run == "" {
		rep.Run = "m" + strconv.FormatInt(nowUnix(), 36)
	}
	// Index first, from the files: the plan reads the index.
	if _, err := s.Reindex(ctx, u); err != nil {
		return rep, err
	}
	_, books, err := s.files.List(ctx, u, "/"+Root)
	if errors.Is(err, files.ErrNotFound) {
		return rep, nil
	}
	if err != nil {
		return rep, err
	}
	key := "home:" + itoa(u.ID)
	waiting := map[string]bool{}
	if rows, err := s.q().NotePagesWithUpdates(ctx, []string{key}); err == nil {
		for _, r := range rows {
			waiting[r.ID] = true
		}
	}
	var own []files.Node
	for _, nb := range subfolders(books) {
		if nb.Mount == "" {
			own = append(own, nb)
		}
	}
	if err := s.migrateNotebookOrder(ctx, u, own, rep, opt.Apply); err != nil {
		return rep, err
	}
	for _, nb := range own {
		rep.Notebooks++
		if err := s.migrateNotebook(ctx, u, nb, rep, opt.Apply, waiting); err != nil {
			rep.Failed = append(rep.Failed, nb.Path+": "+err.Error())
		}
	}
	return rep, nil
}

// migrateNotebookOrder writes the notebooks' places, where the database
// gave any, as order keys in their settings files.
func (s *Service) migrateNotebookOrder(ctx context.Context, u files.User, books []files.Node, rep *MigrateReport, apply bool) error {
	ids := make([]int64, len(books))
	for i, b := range books {
		ids[i] = b.ID
	}
	legacy, err := s.q().NoteFolders(ctx, ids)
	if err != nil {
		return err
	}
	pos := map[int64]float64{}
	any := false
	for _, f := range legacy {
		pos[f.FileID] = f.Position
		any = any || f.Position != 0
	}
	if !any {
		return nil
	}
	sorted := append([]files.Node(nil), books...)
	sort.SliceStable(sorted, func(a, b int) bool {
		return lessOrdered(orderedItem{position: pos[sorted[a].ID], name: sorted[a].Name}, orderedItem{position: pos[sorted[b].ID], name: sorted[b].Name})
	})
	for i, nb := range sorted {
		k := rankKey(i + 1)
		if err := s.migrateSettings(ctx, u, nb, rep, apply, func(raw map[string]json.RawMessage) {
			var cur string
			_ = json.Unmarshal(raw["order"], &cur)
			if cur == "" {
				setKey(raw, "order", k)
			}
		}); err != nil {
			return err
		}
	}
	return nil
}

// migrateSettings changes a notebook's settings file (when the change
// changes it), with its ledger row; a dry run only counts it.
func (s *Service) migrateSettings(ctx context.Context, u files.User, nb files.Node, rep *MigrateReport, apply bool, change func(map[string]json.RawMessage)) error {
	p := path.Join(nb.Path, SettingsFile)
	before := ""
	if _, n, err := s.readPage(ctx, u, p); err == nil {
		before = n.ETag
	}
	changed := false
	probe := func(raw map[string]json.RawMessage) error {
		b0, _ := json.Marshal(raw)
		change(raw)
		b1, _ := json.Marshal(raw)
		changed = string(b0) != string(b1)
		if !apply {
			return errDryRun
		}
		return nil
	}
	err := s.changeSettings(ctx, u, nb, probe)
	if errors.Is(err, errDryRun) {
		err = nil
	}
	if err != nil || !changed {
		return err
	}
	rep.Settings++
	if !apply {
		return nil
	}
	n, err := s.files.Stat(ctx, u, p)
	if err != nil {
		return err
	}
	vid := s.labelPrevious(ctx, u, p, before, rep.Run)
	wrote, _, err := s.readPage(ctx, u, p)
	if err != nil {
		return err
	}
	return s.q().AddNoteMigration(ctx, store.AddNoteMigrationParams{Run: rep.Run, OwnerID: u.ID, FileID: n.ID, Kind: "notebook",
		PathBefore: p, PathAfter: p, EtagBefore: before, EtagAfter: n.ETag, VersionID: vid, Detail: contentDetail(wrote)})
}

// errDryRun stops a settings change before it is written.
var errDryRun = errors.New("dry run")

// migrateNotebook migrates one notebook: its sections' colours and order,
// then every page of every section.
func (s *Service) migrateNotebook(ctx context.Context, u files.User, nb files.Node, rep *MigrateReport, apply bool, waiting map[string]bool) error {
	_, children, err := s.files.List(ctx, u, nb.Path)
	if err != nil {
		return err
	}
	secs := subfolders(children)
	ids := []int64{nb.ID}
	for _, sc := range secs {
		ids = append(ids, sc.ID)
	}
	legacy, err := s.q().NoteFolders(ctx, ids)
	if err != nil {
		return err
	}
	old := map[int64]store.NoteFolder{}
	anyPos := false
	for _, f := range legacy {
		old[f.FileID] = f
		if f.FileID != nb.ID && f.Position != 0 {
			anyPos = true
		}
	}
	sorted := append([]files.Node(nil), secs...)
	sort.SliceStable(sorted, func(a, b int) bool {
		return lessOrdered(orderedItem{position: old[sorted[a].ID].Position, name: sorted[a].Name}, orderedItem{position: old[sorted[b].ID].Position, name: sorted[b].Name})
	})
	if err := s.migrateSettings(ctx, u, nb, rep, apply, func(raw map[string]json.RawMessage) {
		var cur string
		_ = json.Unmarshal(raw["color"], &cur)
		if c := old[nb.ID].Color; c != "" && cur == "" {
			setKey(raw, "color", c)
		}
		ss := sectionsOf(raw)
		for i, sc := range sorted {
			m := ss[sc.Name]
			if m == nil {
				m = map[string]json.RawMessage{}
			}
			var color, ord string
			_ = json.Unmarshal(m["color"], &color)
			_ = json.Unmarshal(m["order"], &ord)
			if c := old[sc.ID].Color; c != "" && color == "" {
				setKey(m, "color", c)
			}
			if anyPos && ord == "" {
				setKey(m, "order", rankKey(i+1))
			}
			ss[sc.Name] = m
		}
		putSections(raw, ss)
	}); err != nil {
		return err
	}
	for _, sc := range secs {
		if err := s.migrateSection(ctx, u, sc, rep, apply, waiting); err != nil {
			rep.Failed = append(rep.Failed, sc.Path+": "+err.Error())
		}
	}
	return nil
}

// migratePage is one page of a section as the migration sees it.
type migratePage struct {
	node  files.Node
	row   store.NotePageRow
	level int // onenote-level
}

// migrateSection migrates a section's pages (steps 1 to 4).
func (s *Service) migrateSection(ctx context.Context, u files.User, sec files.Node, rep *MigrateReport, apply bool, waiting map[string]bool) error {
	var found []listed
	if err := s.sectionFiles(ctx, u, sec.Path, "", 0, &found); err != nil {
		return err
	}
	var pages []migratePage
	anyPos := false
	for _, f := range found {
		ref, err := s.q().NotePageByFile(ctx, f.node.ID)
		if err != nil {
			continue
		}
		row, err := s.q().NotePage(ctx, ref.ID)
		if err != nil {
			continue
		}
		mf, _, err := s.readFile(ctx, u, f.node)
		if err != nil {
			rep.Failed = append(rep.Failed, f.node.Path+": "+err.Error())
			continue
		}
		pages = append(pages, migratePage{node: f.node, row: row, level: mf.Meta.Level})
		anyPos = anyPos || row.Position != 0
	}
	// The order before: position, then when made (as Notes listed them).
	sort.SliceStable(pages, func(a, b int) bool {
		x, y := pages[a].row, pages[b].row
		if x.Position != y.Position {
			return x.Position < y.Position
		}
		return x.CreatedAt.Before(y.CreatedAt)
	})
	// Subpages: each level-2 or -3 page goes under the nearest page above
	// it of the level above.
	parent := make([]int, len(pages))
	lastAt := map[int]int{}
	for i, p := range pages {
		parent[i] = -1
		if p.level >= 2 {
			if j, ok := lastAt[p.level-1]; ok {
				parent[i] = j
			}
		}
		if p.level >= 1 {
			lastAt[p.level] = i
			for l := p.level + 1; l <= 3; l++ {
				delete(lastAt, l)
			}
		}
	}
	for i, p := range pages {
		rep.Pages++
		if waiting[p.row.ID] {
			rep.Waiting = append(rep.Waiting, p.node.Path)
			continue
		}
		mc := doc.MetaChange{}
		var what []string
		if anyPos {
			k := rankKey(i + 1)
			// An order set since, by hand, stays (as for the sections).
			if p.row.OrderKey == "" {
				mc.Order = &k
				what = append(what, "order "+k)
				rep.Orders++
			}
		}
		places, err := s.allPlaces(ctx, p.row)
		if err != nil {
			return err
		}
		if len(places) > len(p.row.AlsoIn) {
			mc.AlsoIn = &places
			what = append(what, "also in "+strings.Join(places, ", "))
			rep.Placed += len(places) - len(p.row.AlsoIn)
		}
		f, n, err := s.readFile(ctx, u, p.node)
		if err != nil {
			return err
		}
		e, err := s.fileEntry(ctx, n)
		if err != nil {
			return err
		}
		rw := s.linkWriter(ctx, u, e)
		links, broken := 0, 0
		for _, id := range doc.NoteIDs(f.Doc) {
			if strings.HasPrefix(rw(doc.NoteScheme+id), doc.WikiScheme) {
				links++
			} else {
				broken++
			}
		}
		if links > 0 {
			what = append(what, fmt.Sprintf("%d links by name", links))
		}
		rep.Links += links
		rep.Broken += broken
		d := doc.MapLinks(f.Doc, rw)
		moveTo := ""
		if j := parent[i]; j >= 0 {
			pp := pages[j].node
			dir := path.Join(path.Dir(pp.Path), titleOf(pp.Name))
			if path.Dir(p.node.Path) != dir {
				moveTo = path.Join(dir, p.node.Name)
			}
		}
		if len(what) == 0 && moveTo == "" {
			rep.Untouched++
			continue
		}
		rep.Changes = append(rep.Changes, PageMigrate{Path: p.node.Path, MoveTo: moveTo, What: what})
		if len(what) > 0 {
			saved := f.Save(d, doc.SaveOptions{Meta: mc, Rewrite: rw})
			if saved.Refused != nil {
				rep.Refused = append(rep.Refused, p.node.Path)
			} else if saved.Changed {
				rep.Written++
				if apply {
					if err := s.migrateWrite(ctx, u, p, n, f, d, mc, rep.Run); err != nil {
						return err
					}
				}
			}
		}
		if moveTo != "" {
			rep.Moved++
			if apply {
				if err := s.migrateMove(ctx, u, p.row.ID, moveTo, rep.Run); err != nil {
					return err
				}
				pages[i].node.Path = moveTo
			}
		}
	}
	return nil
}

// migrateWrite writes one page's migrated content, with its ledger row
// and the old content kept as a labelled version.
func (s *Service) migrateWrite(ctx context.Context, u files.User, p migratePage, n files.Node, f *doc.File, d *doc.Node, mc doc.MetaChange, run string) error {
	saved, err := s.write(ctx, u, p.row.ID, n, f, d, mc)
	if err != nil {
		return err
	}
	if !saved.Written {
		return nil
	}
	vid := s.labelPrevious(ctx, u, n.Path, n.ETag, run)
	wrote, _, err := s.readPage(ctx, u, n.Path)
	if err != nil {
		return err
	}
	return s.q().AddNoteMigration(ctx, store.AddNoteMigrationParams{Run: run, OwnerID: u.ID, FileID: n.ID, Kind: "page",
		PathBefore: n.Path, PathAfter: n.Path, EtagBefore: n.ETag, EtagAfter: saved.ETag, VersionID: vid, Detail: contentDetail(wrote)})
}

// labelPrevious names the newest version of a file (the content a write
// just replaced) so it is kept; nil when there is none.
func (s *Service) labelPrevious(ctx context.Context, u files.User, p, etagBefore, run string) *int64 {
	if etagBefore == "" {
		return nil
	}
	vs, err := s.files.Versions(ctx, u, p)
	if err != nil || len(vs) == 0 {
		return nil
	}
	id := vs[0].ID
	if err := s.files.LabelVersion(ctx, u, p, id, versionLabel(run)); err != nil {
		s.log.WarnContext(ctx, "notes: migration version not labelled", "path", p, "err", err)
	}
	return &id
}

// migrateMove moves a subpage under its page, with the files it shows and
// its ledger row.
func (s *Service) migrateMove(ctx context.Context, u files.User, id, to, run string) error {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	if _, err := s.files.Mkdir(ctx, u, path.Dir(to)); err != nil && !errors.Is(err, files.ErrExists) {
		return err
	}
	if err := s.takePageResources(ctx, u, n, path.Dir(to)); err != nil {
		return err
	}
	moved, _, err := s.files.Move(ctx, u, n.Path, to, false, nil)
	if err != nil {
		return err
	}
	return s.q().AddNoteMigration(ctx, store.AddNoteMigrationParams{Run: run, OwnerID: u.ID, FileID: n.ID, Kind: "move",
		PathBefore: n.Path, PathAfter: moved.Path, EtagBefore: n.ETag, EtagAfter: moved.ETag, Detail: []byte("{}")})
}

// undoMigration puts back the files of a run (or of every run), newest
// change first, where they are still as the migration left them.
func (s *Service) undoMigration(ctx context.Context, u files.User, run string) (*MigrateReport, error) {
	rep := &MigrateReport{Run: run}
	rows, err := s.q().NoteMigrations(ctx, store.NoteMigrationsParams{OwnerID: u.ID, Run: run})
	if err != nil {
		return rep, err
	}
	movedBack := map[int64]string{}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if r.UndoneAt != nil {
			continue
		}
		// Where the file is now: a later move of it was undone first.
		at := r.PathAfter
		if p, ok := movedBack[r.FileID]; ok {
			at = p
		}
		n, err := s.files.Stat(ctx, u, at)
		if err != nil || n.ID != r.FileID {
			rep.Left = append(rep.Left, at+" (gone or replaced)")
			continue
		}
		r.PathAfter = at
		switch r.Kind {
		case "move":
			if _, _, err := s.files.Move(ctx, u, r.PathAfter, r.PathBefore, false, nil); err != nil {
				rep.Failed = append(rep.Failed, r.PathAfter+": "+err.Error())
				continue
			}
			s.dropEmptyFolder(ctx, u, path.Dir(r.PathAfter))
			movedBack[r.FileID] = r.PathBefore
		default:
			// Still what the migration wrote (by content: a move since
			// gives a file a new etag, not new bytes).
			now, _, err := s.readPage(ctx, u, r.PathAfter)
			if err != nil || digestOf(contentDetail(now)) != digestOf(r.Detail) {
				rep.Left = append(rep.Left, r.PathAfter+" (changed since the migration)")
				continue
			}
			if r.VersionID == nil {
				// The file did not exist before (a new settings file).
				if err := s.files.Delete(ctx, u, r.PathAfter, nil); err != nil {
					rep.Failed = append(rep.Failed, r.PathAfter+": "+err.Error())
					continue
				}
			} else if _, err := s.files.RestoreVersion(ctx, u, r.PathAfter, *r.VersionID); err != nil {
				rep.Failed = append(rep.Failed, r.PathAfter+": "+err.Error())
				continue
			}
		}
		if err := s.q().UndoNoteMigration(ctx, r.ID); err != nil {
			return rep, err
		}
		rep.Undone++
	}
	_, err = s.Reindex(ctx, u)
	return rep, err
}

// dropEmptyFolder removes a subpage folder the migration made, when the
// undo left it empty.
func (s *Service) dropEmptyFolder(ctx context.Context, u files.User, dir string) {
	if _, kids, err := s.files.List(ctx, u, dir); err == nil && len(kids) == 0 {
		_ = s.files.Delete(ctx, u, dir, nil)
	}
}

// upgradeLinks writes a page's links in the old form by name (step 1
// alone): what an import does once all its pages are written.
func (s *Service) upgradeLinks(ctx context.Context, u files.User, id string) (bool, error) {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return false, err
	}
	f, n, err := s.readFile(ctx, u, n)
	if err != nil {
		return false, err
	}
	if len(doc.NoteIDs(f.Doc)) == 0 {
		return false, nil
	}
	e, err := s.fileEntry(ctx, n)
	if err != nil {
		return false, err
	}
	saved, err := s.write(ctx, u, id, n, f, doc.MapLinks(f.Doc, s.linkWriter(ctx, u, e)), doc.MetaChange{})
	return saved.Written, err
}

// rankKey is the order key of the n-th place (from 1) of a list given
// its order at once (a migration, an import): evenly apart, so pages
// can be put between any two without a longer key.
func rankKey(n int) string { return order.Rank(n) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// contentDetail is the ledger's note of what a change wrote: its digest.
func contentDetail(b []byte) []byte {
	sum := sha256.Sum256(b)
	out, _ := json.Marshal(map[string]string{"sha256": hex.EncodeToString(sum[:])})
	return out
}

// digestOf reads the digest back from a ledger note (the database keeps
// JSON in its own layout, so the bytes are not compared).
func digestOf(detail []byte) string {
	var d map[string]string
	_ = json.Unmarshal(detail, &d)
	return d["sha256"]
}
