package references

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Row is a record as the library's list shows it: small, so a library of
// 10,000 records comes in one answer the screen can sort and filter
// without asking again.
type Row struct {
	ID        int64     `json:"id"`
	Key       string    `json:"key"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	Authors   string    `json:"authors"`
	Year      int       `json:"year,omitempty"`
	Container string    `json:"container,omitempty"`
	DOI       string    `json:"doi,omitempty"`
	PMID      string    `json:"pmid,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	Added     time.Time `json:"added"`
	HasFile   bool      `json:"hasFile,omitempty"`
	HasNote   bool      `json:"hasNote,omitempty"`
}

// Record is one reference in full.
type Record struct {
	ID       int64  `json:"id"`
	Library  int64  `json:"library"`
	Key      string `json:"key"`
	Existing bool   `json:"existing,omitempty" enum:"true" doc:"Only when adding a verified record returned one already in this library. The submitted fields were not saved."`
	// URI names the record in documents' citations (stable for its life).
	URI string   `json:"uri"`
	CSL csl.Item `json:"csl"`
	// Tags are the person's own labels.
	Tags []string `json:"tags"`
	// Extra: source fields with no CSL home (an import's leftovers,
	// PubMed's MeSH headings), kept and exported.
	Extra       map[string]string `json:"extra,omitempty"`
	Collections []int64           `json:"collections"`
	Notes       []Note            `json:"notes"`
	Files       []LinkedFile      `json:"files"`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
	Trashed     bool              `json:"trashed,omitempty"`
	// Check is how the record was checked at its source (check.go).
	Check Check `json:"check"`
}

// NewRecord is a record to add.
type NewRecord struct {
	CSL   csl.Item          `json:"csl"`
	Tags  []string          `json:"tags,omitempty" maxItems:"100"`
	Extra map[string]string `json:"extra,omitempty"`
	// Collection puts it in a collection of the same library (0: none).
	Collection int64 `json:"collection,omitempty"`
}

// Change edits a record; nil leaves a part as it is.
type Change struct {
	CSL  *csl.Item `json:"csl,omitempty"`
	Tags []string  `json:"tags,omitempty" maxItems:"100" doc:"Replaces the tags when given (an empty list removes them all)"`
	// SetTags says Tags was given (an empty list clears).
	SetTags bool `json:"setTags,omitempty"`
}

// ListQuery picks the list's rows: the library's, its trash's, its
// unfiled records', or those of some of its collections; all of them, or
// those matching words.
type ListQuery struct {
	// Collections keeps the records in any of these collections (none:
	// the whole library).
	Collections []int64
	// Deep takes in the collections under them too (Zotero's "show items
	// from subcollections").
	Deep bool
	// Unfiled keeps the records in no collection.
	Unfiled bool
	Trash   bool
	// Words searches the records (title, authors, journal, abstract,
	// tags, notes, identifiers), PubMed-style words or "quoted phrases".
	Words string
	// Quick looks for the words in titles, creators and years only
	// (Zotero's "Title, Creator, Year"), not journals, abstracts, tags or
	// notes.
	Quick bool
}

// URI is the item URI written into documents for a record of library uid
// (decisions.md, "References: citations in documents").
func (s *Service) URI(uid, key string) string {
	return s.origin + "/references/items/" + uid + "/" + key
}

// List is the library's rows (Row), newest first. Each shape has its
// own statement (queries/references.sql, RefList and after), so each
// uses its index: a collection is read from its members, words from the
// search index, never by scanning the library.
func (s *Service) List(ctx context.Context, g Grant, lq ListQuery) ([]Row, error) {
	words := strings.TrimSpace(lq.Words)
	colls, err := s.scope(ctx, g, lq.Collections, lq.Deep)
	if err != nil {
		return nil, err
	}
	var rows []store.RefListRow
	switch {
	case lq.Trash:
		if words == "" {
			rows, err = s.q.RefList(ctx, store.RefListParams{LibraryID: g.Library, Trash: true})
		} else {
			rows, err = convertRows(s.q.RefListSearch(ctx, store.RefListSearchParams{LibraryID: g.Library, Trash: true, Query: words, Quick: lq.Quick}))
		}
	case len(lq.Collections) > 0 && len(colls) == 0:
		rows = nil // collections of another library, or gone: nothing
	case colls != nil && words == "":
		rows, err = convertRows(s.q.RefListIn(ctx, store.RefListInParams{LibraryID: g.Library, Collections: colls}))
	case colls != nil:
		rows, err = convertRows(s.q.RefListSearchIn(ctx, store.RefListSearchInParams{LibraryID: g.Library, Collections: colls, Query: words, Quick: lq.Quick}))
	case lq.Unfiled && words == "":
		rows, err = convertRows(s.q.RefListUnfiled(ctx, g.Library))
	case lq.Unfiled:
		rows, err = convertRows(s.q.RefListSearchUnfiled(ctx, store.RefListSearchUnfiledParams{LibraryID: g.Library, Query: words, Quick: lq.Quick}))
	case words == "":
		rows, err = s.q.RefList(ctx, store.RefListParams{LibraryID: g.Library})
	default:
		rows, err = convertRows(s.q.RefListSearch(ctx, store.RefListSearchParams{LibraryID: g.Library, Query: words, Quick: lq.Quick}))
	}
	if err != nil {
		return nil, err
	}
	return rowsOf(rows), nil
}

// listRow is any of the list statements' rows: they select the same
// columns, so each converts to store.RefListRow.
type listRow interface {
	store.RefListInRow | store.RefListUnfiledRow | store.RefListSearchRow | store.RefListSearchInRow |
		store.RefListSearchUnfiledRow | store.RefRowsByIDsRow
}

// convertRows takes a list statement's answer as RefListRow.
func convertRows[T listRow](rows []T, err error) ([]store.RefListRow, error) {
	if err != nil {
		return nil, err
	}
	out := make([]store.RefListRow, len(rows))
	for i, r := range rows {
		out[i] = store.RefListRow(r)
	}
	return out, nil
}

// rowsOf is the list's rows as the API gives them.
func rowsOf(rows []store.RefListRow) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = Row{ID: r.ID, Key: r.Key, Type: r.Type, Title: r.Title, Authors: r.Authors, Container: r.Container,
			Tags: r.Tags, Added: r.CreatedAt, HasFile: r.HasFile, HasNote: r.HasNote, DOI: deref(r.Doi), PMID: deref(r.Pmid)}
		if r.Year != nil {
			out[i].Year = int(*r.Year)
		}
	}
	return out
}

// Rows are the list's rows of some records of the library, in no set
// order; records of another library or in the trash are left out (one
// statement, by id), so a caller learns which of the ids it was given
// the library really holds.
func (s *Service) Rows(ctx context.Context, g Grant, ids []int64) ([]Row, error) {
	rows, err := convertRows(s.q.RefRowsByIDs(ctx, store.RefRowsByIDsParams{Ids: ids, LibraryID: g.Library}))
	if err != nil {
		return nil, err
	}
	return rowsOf(rows), nil
}

// scope is the collections a list or a duplicate search is limited to:
// those given that are in the library, with those under them when deep.
// nil when none were given (the whole library); empty when none of them
// is in the library.
func (s *Service) scope(ctx context.Context, g Grant, colls []int64, deep bool) ([]int64, error) {
	if len(colls) == 0 {
		return nil, nil
	}
	if deep {
		ids, err := s.q.RefCollectionTrees(ctx, store.RefCollectionTreesParams{Ids: colls, LibraryID: g.Library})
		if ids == nil {
			ids = []int64{}
		}
		return ids, err
	}
	// Not deep: only the library's own collections count. A list of a
	// collection is the common case, so one lookup per collection given.
	out := make([]int64, 0, len(colls))
	for _, c := range colls {
		lib, err := s.q.RefCollectionLibrary(ctx, c)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if lib == g.Library {
			out = append(out, c)
		}
	}
	return out, nil
}

// Get reads one record in full (its notes, collections and the linked
// files the actor can see).
func (s *Service) Get(ctx context.Context, a Actor, g Grant, id int64) (Record, error) {
	r, err := s.stored(ctx, s.q, g, id)
	if err != nil {
		return Record{}, err
	}
	if r.Collections, err = s.q.RefCollectionsOfItem(ctx, id); err != nil {
		return Record{}, err
	}
	if r.Notes, err = s.itemNotes(ctx, id); err != nil {
		return Record{}, err
	}
	if r.Files, err = s.itemFiles(ctx, a, id); err != nil {
		return Record{}, err
	}
	return r, nil
}

// stored is a record of the library without what is linked to it (its
// collections, notes and files).
func (s *Service) stored(ctx context.Context, q *store.Queries, g Grant, id int64) (Record, error) {
	row, err := q.RefItem(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.LibraryID != g.Library {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	r, err := s.record(g.UID, row.ID, row.LibraryID, row.Key, row.Csl, row.Extra, row.Tags, row.CreatedAt, row.UpdatedAt, row.DeletedAt)
	r.Check = Check{State: row.CheckState, Source: row.CheckSource, Checked: row.CheckedAt}
	return r, err
}

// record builds a Record from its stored parts.
func (s *Service) record(uid string, id, lib int64, key string, cslJSON, extraJSON []byte, tags []string, created, updated time.Time, deleted *time.Time) (Record, error) {
	r := Record{ID: id, Library: lib, Key: key, URI: s.URI(uid, key), Tags: tags, Created: created, Updated: updated,
		Trashed: deleted != nil, Collections: []int64{}, Notes: []Note{}, Files: []LinkedFile{}}
	if err := json.Unmarshal(cslJSON, &r.CSL); err != nil {
		return Record{}, err
	}
	if len(extraJSON) > 2 {
		if err := json.Unmarshal(extraJSON, &r.Extra); err != nil {
			return Record{}, err
		}
	}
	if r.Tags == nil {
		r.Tags = []string{}
	}
	return r, nil
}

// Create adds a record. One with an identifier is checked at its source
// first (check.go): when the source agrees, its record is stored, and a
// paper the library holds already is not added again: that record is
// put into the collection and returned instead.
func (s *Service) Create(ctx context.Context, a Actor, g Grant, in NewRecord) (Record, error) {
	if err := checkItem(&in.CSL); err != nil {
		return Record{}, err
	}
	if err := s.checkCollection(ctx, g, in.Collection); err != nil {
		return Record{}, err
	}
	row := newRow{rec: in}
	chk, err := s.checker(ctx, a.ID, addBudget)
	if err != nil {
		return Record{}, err
	}
	// Only a record that names an identifier is looked up as it is
	// added; one without is looked for by title in the background.
	var c checked
	if id := identOf(in.CSL, in.Extra); chk != nil && id.kind != "" {
		c = chk.many(ctx, []csl.Item{in.CSL}, []map[string]string{in.Extra})[0]
	}
	if _, err := s.settle(&row, c); err != nil {
		return Record{}, err
	}
	var id int64
	var existing bool
	err = s.addTx(ctx, g.Library, func(q *store.Queries) error {
		if c.state == checkVerified {
			idx, err := addIndex(ctx, q, g.Library, 1, row.rec.CSL)
			if err != nil {
				return err
			}
			if id, _, _ = idx.find(keysOf(row.rec.CSL)); id != 0 {
				existing = true
				if in.Collection > 0 {
					return q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: in.Collection, Ids: []int64{id}, LibraryID: g.Library})
				}
				return nil
			}
		}
		ids, err := s.insertMany(ctx, q, g.Library, a.ID, []newRow{row})
		if err == nil {
			id = ids[0]
		}
		return err
	})
	if err != nil {
		return Record{}, err
	}
	saved, err := s.Get(ctx, a, g, id)
	if err != nil {
		return Record{}, err
	}
	saved.Existing = existing
	return saved, nil
}

// newRow is a record about to be added, with the notes that go with it
// (their words go into the record's search at once) and how it was
// checked at its source (zero: not checked, pending).
type newRow struct {
	rec   NewRecord
	notes []string
	check mark
}

// insertBatch is how many records go to Postgres in one round trip.
const insertBatch = 1000

// insertMany adds records inside a transaction and returns their ids in
// order. Keys are drawn clear of the library's existing ones first (a
// unique violation would abort the whole transaction), and the rows go in
// batches: an import of 10,000 records is ten round trips, not 20,000.
func (s *Service) insertMany(ctx context.Context, q *store.Queries, lib, by int64, rows []newRow) ([]int64, error) {
	if len(rows) == 0 {
		return []int64{}, nil
	}
	taken := map[string]bool{}
	keys, err := q.RefKeysOfLibrary(ctx, lib)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		taken[k] = true
	}
	params := make([]store.RefInsertItemParams, len(rows))
	for i, r := range rows {
		key := newKey()
		for taken[key] {
			key = newKey()
		}
		taken[key] = true
		tags := cleanTags(r.rec.Tags)
		extra, err := json.Marshal(cleanExtra(r.rec.Extra))
		if err != nil {
			return nil, err
		}
		r.rec.CSL.ID = key
		body, err := json.Marshal(r.rec.CSL)
		if err != nil {
			return nil, err
		}
		d := derive(r.rec.CSL, tags, r.notes)
		state := r.check.state
		if state == "" {
			state = checkPending
		}
		params[i] = store.RefInsertItemParams{LibraryID: lib, Key: key, Csl: body, Extra: extra, Tags: tags, Type: d.Type,
			Title: d.Title, Authors: d.Authors, Year: d.Year, Container: d.Container, Doi: d.DOI, Pmid: d.PMID, Pmcid: d.PMCID,
			Isbn: nonNil(d.ISBN), TitleKey: d.TitleKey, FirstAuthor: d.FirstAuthor, WA: d.WA, WB: d.WB, WC: d.WC, WD: d.WD,
			CheckState: state, CheckSource: r.check.source, CheckFill: r.check.fill, CheckAfter: r.check.after}
		if by > 0 {
			params[i].CreatedBy = &by
		}
	}
	ids := make([]int64, len(rows))
	for start := 0; start < len(params); start += insertBatch {
		chunk := params[start:min(start+insertBatch, len(params))]
		var batchErr error
		res := q.RefInsertItem(ctx, chunk)
		res.QueryRow(func(i int, row store.RefInsertItemRow, err error) {
			if err != nil && batchErr == nil {
				batchErr = err
			}
			ids[start+i] = row.ID
		})
		if err := res.Close(); err != nil && batchErr == nil {
			batchErr = err
		}
		if batchErr != nil {
			return nil, batchErr
		}
	}
	// Collections, one statement per collection; notes, one per note.
	byColl := map[int64][]int64{}
	for i, r := range rows {
		if r.rec.Collection > 0 {
			byColl[r.rec.Collection] = append(byColl[r.rec.Collection], ids[i])
		}
		for _, n := range r.notes {
			id := ids[i]
			if _, err := q.RefCreateNote(ctx, store.RefCreateNoteParams{LibraryID: lib, ItemID: &id, Body: n, CreatedBy: params[i].CreatedBy}); err != nil {
				return nil, err
			}
		}
	}
	for c, list := range byColl {
		if err := q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: c, Ids: list, LibraryID: lib}); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// Update changes a record's citation data and tags.
func (s *Service) Update(ctx context.Context, a Actor, g Grant, id int64, ch Change) (Record, error) {
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.LockRefItem(ctx, id); err != nil {
			return err
		}
		row, err := q.RefItem(ctx, id)
		if err != nil || row.LibraryID != g.Library {
			return ErrNotFound
		}
		var it csl.Item
		if err := json.Unmarshal(row.Csl, &it); err != nil {
			return err
		}
		tags := row.Tags
		var extra map[string]string
		if len(row.Extra) > 2 {
			if err := json.Unmarshal(row.Extra, &extra); err != nil {
				return err
			}
		}
		// A person's edit stands: the background pass no longer replaces
		// the record with its source's, and checks it again when the
		// identifier it is checked by changed.
		edited, reset := ch.CSL != nil, false
		if edited {
			if err := checkItem(ch.CSL); err != nil {
				return err
			}
			reset = identOf(it, extra) != identOf(*ch.CSL, extra)
			it = *ch.CSL
		}
		it.ID = row.Key
		if ch.SetTags {
			tags = cleanTags(ch.Tags)
		}
		if err := s.rewrite(ctx, q, id, it, row.Extra, tags); err != nil {
			return err
		}
		if edited {
			return q.RefCheckEdited(ctx, store.RefCheckEditedParams{ID: id, Reset: reset})
		}
		return nil
	})
	if err != nil {
		return Record{}, err
	}
	return s.Get(ctx, a, g, id)
}

// rewrite stores a record's data again with everything derived from it
// (and from its notes, which feed the search).
func (s *Service) rewrite(ctx context.Context, q *store.Queries, id int64, it csl.Item, extra []byte, tags []string) error {
	notes, err := q.RefNoteTexts(ctx, &id)
	if err != nil {
		return err
	}
	body, err := json.Marshal(it)
	if err != nil {
		return err
	}
	if len(extra) == 0 {
		extra = []byte("{}")
	}
	d := derive(it, tags, notes)
	return q.RefUpdateItem(ctx, store.RefUpdateItemParams{ID: id, Csl: body, Extra: extra, Tags: tags, Type: d.Type,
		Title: d.Title, Authors: d.Authors, Year: d.Year, Container: d.Container, Doi: d.DOI, Pmid: d.PMID, Pmcid: d.PMCID,
		Isbn: nonNil(d.ISBN), TitleKey: d.TitleKey, FirstAuthor: d.FirstAuthor, WA: d.WA, WB: d.WB, WC: d.WC, WD: d.WD})
}

// reindex derives a record's search text again (its notes changed).
func (s *Service) reindex(ctx context.Context, q *store.Queries, id int64) error {
	if err := q.LockRefItem(ctx, id); err != nil {
		return err
	}
	row, err := q.RefItem(ctx, id)
	if err != nil {
		return err
	}
	var it csl.Item
	if err := json.Unmarshal(row.Csl, &it); err != nil {
		return err
	}
	return s.rewrite(ctx, q, id, it, row.Extra, row.Tags)
}

// Batch is one change to many records of a library at once.
type Batch struct {
	IDs []int64 `json:"ids" minItems:"1" maxItems:"20000"`
	// AddTo and RemoveFrom: collections of the same library.
	AddTo      int64    `json:"addTo,omitempty"`
	RemoveFrom int64    `json:"removeFrom,omitempty"`
	AddTags    []string `json:"addTags,omitempty" maxItems:"20"`
	RemoveTags []string `json:"removeTags,omitempty" maxItems:"20"`
}

// Apply carries a batch out.
func (s *Service) Apply(ctx context.Context, g Grant, b Batch) error {
	for _, c := range []int64{b.AddTo, b.RemoveFrom} {
		if err := s.checkCollection(ctx, g, c); err != nil {
			return err
		}
	}
	return s.tx(ctx, func(q *store.Queries) error {
		if len(b.AddTags)+len(b.RemoveTags) > 0 {
			// Held before their tags are read: a tag someone adds to one
			// of them meanwhile stays.
			if err := q.LockRefItems(ctx, store.LockRefItemsParams{Ids: b.IDs, LibraryID: g.Library}); err != nil {
				return err
			}
		}
		if b.AddTo > 0 {
			if err := q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: b.AddTo, Ids: b.IDs, LibraryID: g.Library}); err != nil {
				return err
			}
		}
		if b.RemoveFrom > 0 {
			if err := q.RefRemoveFromCollection(ctx, store.RefRemoveFromCollectionParams{CollectionID: b.RemoveFrom, Ids: b.IDs}); err != nil {
				return err
			}
		}
		if len(b.AddTags) == 0 && len(b.RemoveTags) == 0 {
			return nil
		}
		rows, err := q.RefItemsByIDs(ctx, b.IDs)
		if err != nil {
			return err
		}
		drop := map[string]bool{}
		for _, t := range b.RemoveTags {
			drop[strings.ToLower(strings.TrimSpace(t))] = true
		}
		for _, r := range rows {
			if r.LibraryID != g.Library {
				continue
			}
			var tags []string
			for _, t := range r.Tags {
				if !drop[strings.ToLower(t)] {
					tags = append(tags, t)
				}
			}
			tags = cleanTags(append(tags, b.AddTags...))
			if err := q.RefSetTags(ctx, store.RefSetTagsParams{ID: r.ID, Tags: tags}); err != nil {
				return err
			}
			if err := s.reindex(ctx, q, r.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// Trash moves records to the library's trash.
func (s *Service) Trash(ctx context.Context, g Grant, ids []int64) error {
	return s.q.RefTrashItems(ctx, store.RefTrashItemsParams{Ids: ids, LibraryID: g.Library})
}

// Restore takes records out of the trash.
func (s *Service) Restore(ctx context.Context, g Grant, ids []int64) error {
	return s.q.RefRestoreItems(ctx, store.RefRestoreItemsParams{Ids: ids, LibraryID: g.Library})
}

// EmptyTrash deletes the trash's records for good (their notes and file
// links with them; the files themselves stay in Files).
func (s *Service) EmptyTrash(ctx context.Context, g Grant) (int64, error) {
	return s.q.RefEmptyTrash(ctx, g.Library)
}

// Tag is a tag and how many records carry it.
type Tag struct {
	Name  string `json:"name"`
	Items int64  `json:"items"`
}

// Tags lists a library's tags.
func (s *Service) Tags(ctx context.Context, g Grant) ([]Tag, error) {
	rows, err := s.q.RefLibraryTags(ctx, g.Library)
	if err != nil {
		return nil, err
	}
	out := make([]Tag, len(rows))
	for i, r := range rows {
		out[i] = Tag{Name: r.Tag, Items: r.Items}
	}
	return out, nil
}

// The bounds of one record.
const (
	maxTitle  = 2000
	maxRecord = 256 << 10
)

// checkItem checks a record a person or an import sends: a known type
// (an unknown one becomes "document"), a title or something to cite it
// by, and a sane size.
func checkItem(it *csl.Item) error {
	if !csl.IsType(it.Type) {
		it.Type = "document"
	}
	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" && it.DOI == "" && it.PMID == "" && len(it.Author) == 0 {
		return fault.Invalid("references_empty", "A reference needs at least a title")
	}
	if len([]rune(it.Title)) > maxTitle {
		return fault.Invalid("references_title", "The title is too long")
	}
	b, err := json.Marshal(it)
	if err != nil {
		return err
	}
	if len(b) > maxRecord {
		return fault.Invalid("references_too_large", "The reference is too large")
	}
	return nil
}

// cleanExtra keeps at most 100 extra fields of at most 10,000 characters.
func cleanExtra(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "" || v == "" || len(k) > 100 || len(out) == 100 {
			continue
		}
		if len(v) > 10000 {
			v = v[:10000]
		}
		out[k] = v
	}
	return out
}

// addTx serializes additions to one library, across instances. Resolve
// sources before this call. Read duplicate keys through q only after the
// wait. READ COMMITTED gives that statement a fresh snapshot even on
// servers configured to keep one snapshot for the whole transaction.
func (s *Service) addTx(ctx context.Context, lib int64, fn func(*store.Queries) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.RefLockAdds(ctx, lib); err != nil {
			return err
		}
		return fn(q)
	})
}

// tx runs fn in a transaction.
func (s *Service) tx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(s.q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// nonNil is a list that is never nil (Postgres's text[] NOT NULL).
func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
