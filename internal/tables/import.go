package tables

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/sheets"
	"hearth/internal/tables/cols"
)

// Import (phase 8a, step T3): a CSV, TSV or Excel file into a new table,
// or appended to one, in three steps.
//
//  1. Stage: the file is read once, as it is uploaded (internal/sheets
//     streams it), into staged rows (tbl_import_rows), while each column's
//     kind is guessed from every value. The answer is the preview: the
//     guesses and the first rows.
//  2. Start: the person's plan (each column's name and kind, or the
//     table's column it goes into, or skipped) is checked and the run is
//     queued in the "tables-import" lane, so it is the jobs process's work
//     and the page stays free.
//  3. Run: the staged rows are read back by key a batch at a time, each
//     cell read as its column's value and checked as any row is, and the
//     rows written in one transaction. Progress (rows done of the total)
//     goes to the person's tabs on the event stream; Cancel is seen
//     between batches and undoes everything (the transaction is never
//     committed). A row with a cell that does not fit is left out and
//     keeps its reason, for the report and the "rows left out" file.
//
// Imports go a day after they were made (SweepJob).

const (
	// ImportLane is the import's job lane: two runs at once across
	// instances, so one person's 200,000 rows do not hold up another's 50.
	ImportLane = "tables-import"
	// ImportKind is the run's job kind; ImportSweepKind the daily clean-up.
	ImportKind      = "tables.import"
	ImportSweepKind = "tables.import_sweep"
	// ImportEvent is the event a run's progress goes to the tabs as
	// (data: ImportState without its problems).
	ImportEvent = "tables.import"

	importBatch   = 1000 // rows read, checked and written at a time
	stageBatch    = 2000 // staged rows copied in at a time
	importSample  = 10   // rows of the preview after the first
	problemsShown = 100  // left-out rows the report lists
	maxChoices    = 200  // a choice column made by an import
	// progressEvery is how often progress goes to the tabs at most.
	progressEvery = 250 * time.Millisecond
)

// Queue is what the import asks of the jobs runner (*jobs.Runner).
type Queue interface {
	EnqueueAt(ctx context.Context, kind, key string, payload any, runAt time.Time, priority int) (int64, error)
	Cancel(ctx context.Context, kind, key string) (bool, error)
}

// Publisher tells a person's tabs (*events.Hub).
type Publisher interface {
	Publish(ctx context.Context, users []int64, sessions []string, typ string, data any) error
}

// SetBackground gives the engine the jobs runner its imports run in and
// the event stream their progress goes to.
func (s *Service) SetBackground(q Queue, p Publisher) { s.queue, s.events = q, p }

// ImportPreview is a staged file as the dialog shows it.
type ImportPreview struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Rows are the file's rows, its first too.
	Rows int `json:"rows"`
	// Header: the first row looks like the columns' names (it does not fit
	// the kinds the rest are).
	Header  bool                  `json:"header"`
	Columns []ImportColumnPreview `json:"columns"`
	// Sample is the first rows as text, the first too.
	Sample [][]string `json:"sample"`
}

// ImportColumnPreview is one column of a staged file.
type ImportColumnPreview struct {
	Index int `json:"index"`
	// Title is the first row's text, made fit for a column's name.
	Title string `json:"title"`
	Guess Guess  `json:"guess"`
	// Match is, for a file going into a table, the key of the table's
	// column of the same name that can take it.
	Match string `json:"match,omitempty"`
}

// ImportRun is the person's plan for a staged file.
type ImportRun struct {
	// TableID appends to that table; none makes a new one named Title.
	TableID int64  `json:"tableId,omitempty"`
	Title   string `json:"title,omitempty" maxLength:"100"`
	// Header: the first row holds names, not values.
	Header bool `json:"header"`
	// TZ is the zone of times written without one (the browser's).
	TZ      string         `json:"tz,omitempty" maxLength:"64"`
	Columns []ImportColumn `json:"columns" maxItems:"500"`
}

// ImportColumn is what becomes of one of the file's columns.
type ImportColumn struct {
	Index int  `json:"index" minimum:"0"`
	Skip  bool `json:"skip,omitempty"`
	// A new table: the column's name and kind.
	Title string `json:"title,omitempty" maxLength:"100"`
	Kind  string `json:"kind,omitempty" enum:"text,note,number,currency,boolean,date,datetime,choice,multichoice,url,email,phone,rating,"`
	// An existing table: the key of its column the values go into.
	Key string `json:"key,omitempty" maxLength:"60"`
	// MonthFirst: numeric dates are month first (03/04 is 4 March).
	MonthFirst bool `json:"monthFirst,omitempty"`
}

// ImportState is where an import is.
type ImportState struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state" enum:"staging,staged,queued,running,cancelling,cancelled,done,failed"`
	// Rows are the rows to import (the first row is not one when it holds
	// names); Done of them are read so far.
	Rows     int    `json:"rows"`
	Done     int    `json:"done"`
	Imported int    `json:"imported"`
	Skipped  int    `json:"skipped"`
	TableID  int64  `json:"tableId,omitempty"`
	Error    string `json:"error,omitempty"`
	// Problems are the first rows left out, with why (when done).
	Problems []ImportProblem `json:"problems,omitempty"`
}

// ImportProblem is a row left out: its number in the file and why.
type ImportProblem struct {
	Row     int    `json:"row"`
	Problem string `json:"problem"`
}

// importJob is the run's payload: the import and who runs it.
type importJob struct {
	ID    int64 `json:"id"`
	Actor Actor `json:"actor"`
}

// ---------------------------------------------------------------- stage --

// Stage reads a file (r, its rows) into a new import of actor's and
// answers its preview. into, when given, is the table the rows will go
// into: one must be able to edit it, and the file's columns are matched
// to its columns by name. decimalComma is how the file writes numbers.
func (s *Service) Stage(ctx context.Context, actor Actor, name string, r sheets.Reader, decimalComma bool, into Open) (ImportPreview, error) {
	var match map[string]string
	if into != nil {
		q := store.New(s.pool)
		t, a, err := into(ctx, q)
		if err != nil {
			return ImportPreview{}, err
		}
		if err := acl.Need(a.Level, acl.Edit); err != nil {
			return ImportPreview{}, err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return ImportPreview{}, err
		}
		match = map[string]string{}
		for _, c := range have {
			if importable(c.Kind) {
				match[strings.ToLower(c.Title)] = c.Key
			}
		}
	} else if actor.Guest {
		return ImportPreview{}, fault.Forbidden
	}
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > 255 {
		name = string(r[:255])
	}
	q := store.New(s.pool)
	id, err := q.CreateTableImport(ctx, store.CreateTableImportParams{UserID: actor.ID, Name: name, DecimalComma: decimalComma})
	if err != nil {
		return ImportPreview{}, err
	}
	staged := false
	defer func() {
		if !staged {
			_ = q.DeleteTableImport(context.WithoutCancel(ctx), id)
		}
	}()
	var (
		gs     []*guesser
		sample [][]sheets.Cell
		batch  = make([]store.StageTableImportRowsParams, 0, stageBatch)
		i      int32
		width  int
	)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		_, err := q.StageTableImportRows(ctx, batch)
		batch = batch[:0]
		return err
	}
	for {
		row, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ImportPreview{}, readFault(err)
		}
		if blank(row.Cells) {
			continue // a file's empty lines (a CSV's last ones) are no rows
		}
		width = max(width, len(row.Cells))
		for len(gs) < width {
			gs = append(gs, &guesser{})
		}
		if i > 0 {
			for c, cell := range row.Cells {
				gs[c].add(cell, decimalComma)
			}
		}
		if i <= importSample {
			sample = append(sample, row.Cells)
		}
		batch = append(batch, store.StageTableImportRowsParams{ImportID: id, I: i, N: int32(row.N), Cells: encodeCells(row.Cells)})
		if i++; len(batch) == stageBatch {
			if err := flush(); err != nil {
				return ImportPreview{}, err
			}
		}
	}
	if err := flush(); err != nil {
		return ImportPreview{}, err
	}
	if i == 0 {
		return ImportPreview{}, fault.Invalid("import_empty", "The file has no rows")
	}
	out := ImportPreview{ID: id, Name: name, Rows: int(i), Header: true, Columns: make([]ImportColumnPreview, width)}
	guesses := make([]Guess, width)
	typed, fitting := false, true
	used := map[string]bool{}
	for c := range width {
		guesses[c] = gs[c].guess()
		var first sheets.Cell
		if c < len(sample[0]) {
			first = sample[0][c]
		}
		switch guesses[c].Kind {
		case "text", "note", "choice":
		default:
			typed = true
			if !fits(first, guesses[c], decimalComma) {
				fitting = false
			}
		}
		title := freeTitle(cellString(first), c, used)
		out.Columns[c] = ImportColumnPreview{Index: c, Title: title, Guess: guesses[c], Match: match[strings.ToLower(title)]}
	}
	// A first row that fits every typed column's kind is a row of values.
	out.Header = !(typed && fitting) || i == 1
	for _, row := range sample {
		line := make([]string, width)
		for c := range min(len(row), width) {
			line[c] = cellString(row[c])
		}
		out.Sample = append(out.Sample, line)
	}
	raw, _ := json.Marshal(guesses)
	if err := q.StagedTableImport(ctx, store.StagedTableImportParams{ID: id, Width: int32(width), Total: i, Guesses: raw}); err != nil {
		return ImportPreview{}, err
	}
	staged = true
	return out, nil
}

// readFault is a reader's refusal in the person's words.
func readFault(err error) error {
	switch {
	case errors.Is(err, sheets.ErrTooBig):
		return fault.Invalid("import_too_big", "The file has more than 200,000 rows, 500 columns or a cell of over 32,767 characters")
	case errors.Is(err, sheets.ErrNotSheet):
		return fault.Invalid("import_format", "Not a CSV, TSV or Excel (.xlsx) file")
	}
	var le *sheets.LineError
	if errors.As(err, &le) {
		return fault.Invalid("import_format", "The file cannot be read from line "+strconv.Itoa(le.Line)+": "+le.Err.Error())
	}
	return err
}

// blank says whether every cell of a row is empty.
func blank(cells []sheets.Cell) bool {
	for _, c := range cells {
		if c.Kind != sheets.Text || strings.TrimSpace(c.Text) != "" {
			return false
		}
	}
	return true
}

// freeTitle is a header's text made fit for a column's name (one line,
// at most 100 characters, none of the names already used: "Name 2"), or
// "Column 3" for an empty one.
func freeTitle(s string, c int, used map[string]bool) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 90 {
		s = strings.TrimSpace(string(r[:90]))
	}
	if s == "" {
		s = "Column " + strconv.Itoa(c+1)
	}
	base := s
	for n := 2; used[strings.ToLower(s)]; n++ {
		s = base + " " + strconv.Itoa(n)
	}
	used[strings.ToLower(s)] = true
	return s
}

// importable says whether a column of kind takes values from a file.
func importable(kind string) bool {
	for _, k := range ImportKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// encodeCells is a row's cells as staged: each its kind's letter and its
// value (s text, n number, b yes/no, d date, t date and time), an empty
// cell "", trailing empty cells left off.
func encodeCells(cells []sheets.Cell) []string {
	n := len(cells)
	for n > 0 && cells[n-1].Kind == sheets.Text && cells[n-1].Text == "" {
		n--
	}
	out := make([]string, n)
	for i, c := range cells[:n] {
		switch c.Kind {
		case sheets.Number:
			out[i] = "n" + strconv.FormatFloat(c.Num, 'g', -1, 64)
		case sheets.Bool:
			out[i] = "b0"
			if c.Bool {
				out[i] = "b1"
			}
		case sheets.Date:
			out[i] = "d" + c.Time.Format("2006-01-02")
		case sheets.DateTime:
			out[i] = "t" + c.Time.Format("2006-01-02T15:04:05.999")
		default:
			if c.Text != "" {
				out[i] = "s" + c.Text
			}
		}
	}
	return out
}

// decodeCell is a staged cell back as it was read.
func decodeCell(v string) sheets.Cell {
	if v == "" {
		return sheets.Cell{}
	}
	body := v[1:]
	switch v[0] {
	case 'n':
		f, _ := strconv.ParseFloat(body, 64)
		return sheets.Cell{Kind: sheets.Number, Num: f}
	case 'b':
		return sheets.Cell{Kind: sheets.Bool, Bool: body == "1"}
	case 'd':
		t, _ := time.Parse("2006-01-02", body)
		return sheets.Cell{Kind: sheets.Date, Time: t}
	case 't':
		t, _ := time.Parse("2006-01-02T15:04:05.999", body)
		return sheets.Cell{Kind: sheets.DateTime, Time: t}
	}
	return sheets.Cell{Text: body}
}

// ---------------------------------------------------------------- start --

// StartImport checks the person's plan for a staged import and queues
// its run.
func (s *Service) StartImport(ctx context.Context, actor Actor, id int64, run ImportRun) (ImportState, error) {
	q := store.New(s.pool)
	im, err := q.GetTableImport(ctx, store.GetTableImportParams{ID: id, UserID: actor.ID})
	if db.NotFound(err) {
		return ImportState{}, fault.NotFound
	}
	if err != nil {
		return ImportState{}, err
	}
	switch im.State {
	case "staged", "cancelled", "failed":
	default:
		return ImportState{}, fault.Conflict("import_started", "This import has started")
	}
	var guesses []Guess
	_ = json.Unmarshal(im.Guesses, &guesses)
	if err := run.clean(len(guesses)); err != nil {
		return ImportState{}, err
	}
	if run.TableID != 0 {
		t, a, err := s.Open(actor, run.TableID)(ctx, q)
		if err != nil {
			return ImportState{}, err
		}
		if err := acl.Need(a.Level, acl.Edit); err != nil {
			return ImportState{}, err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return ImportState{}, err
		}
		if _, err := run.into(have); err != nil {
			return ImportState{}, err
		}
	} else {
		if actor.Guest {
			return ImportState{}, fault.Forbidden
		}
		if taken, err := q.OwnTableTitleTaken(ctx, store.OwnTableTitleTakenParams{OwnerID: &actor.ID, Column2: run.Title}); err != nil {
			return ImportState{}, err
		} else if taken {
			return ImportState{}, errTaken
		}
	}
	plan, _ := json.Marshal(run)
	im, err = q.QueueTableImport(ctx, store.QueueTableImportParams{ID: id, UserID: actor.ID, Plan: plan})
	if db.NotFound(err) {
		return ImportState{}, fault.Conflict("import_started", "This import has started")
	}
	if err != nil {
		return ImportState{}, err
	}
	if s.queue == nil {
		return ImportState{}, errors.New("tables: no jobs runner for imports")
	}
	if _, err := s.queue.EnqueueAt(ctx, ImportKind, importKey(id), importJob{ID: id, Actor: actor}, time.Now(), jobs.PriorityNormal); err != nil {
		return ImportState{}, err
	}
	st := stateOf(im, run)
	s.tell(ctx, actor.ID, st)
	return st, nil
}

func importKey(id int64) string { return "import-" + strconv.FormatInt(id, 10) }

// clean checks a plan's shape against a file of width columns: each of
// the file's columns named once at most, something kept, a new table's
// name, columns' names (different) and kinds.
func (run *ImportRun) clean(width int) error {
	if _, err := time.LoadLocation(run.TZ); err != nil {
		return fault.Invalid("import_tz", "Unknown time zone")
	}
	seen := map[int]bool{}
	titles := map[string]bool{}
	kept := 0
	for i := range run.Columns {
		c := &run.Columns[i]
		if c.Index < 0 || c.Index >= width || seen[c.Index] {
			return fault.Invalid("import_columns", "Each of the file's columns once")
		}
		seen[c.Index] = true
		if c.Skip {
			continue
		}
		kept++
		if run.TableID != 0 {
			continue
		}
		title, err := cols.Title("column_title", c.Title)
		if err != nil {
			return err
		}
		if titles[strings.ToLower(title)] {
			return fault.Conflict("column_taken", "Two columns are named "+title)
		}
		titles[strings.ToLower(title)] = true
		c.Title = title
		if !importable(c.Kind) {
			return fault.Invalid("column_kind", title+": pick a kind")
		}
	}
	if kept == 0 {
		return fault.Invalid("import_columns", "Keep at least one column")
	}
	if run.TableID == 0 {
		title, err := cols.Title("list_title", run.Title)
		if err != nil {
			return err
		}
		run.Title = title
	}
	return nil
}

// target is one kept column of a run: the file's column, the table's
// column it goes into, and how its cells are read.
type target struct {
	index int
	col   cols.Column
	opts  readOpts
}

// into matches a plan's kept columns to a table's columns (have): each to
// one that takes values from a file, none twice, and every required
// column given.
func (run *ImportRun) into(have []cols.Column) ([]target, error) {
	byKey := map[string]cols.Column{}
	for _, c := range have {
		byKey[c.Key] = c
	}
	var out []target
	used := map[string]bool{}
	for _, c := range run.Columns {
		if c.Skip {
			continue
		}
		col, ok := byKey[c.Key]
		if !ok || !importable(col.Kind) {
			return nil, fault.Invalid("import_columns", "Pick a column for each one kept")
		}
		if used[c.Key] {
			return nil, fault.Invalid("import_columns", "Two of the file's columns go into "+col.Title)
		}
		used[c.Key] = true
		out = append(out, target{index: c.Index, col: col, opts: readOpts{monthFirst: c.MonthFirst}})
	}
	for _, c := range have {
		if c.Required && !used[c.Key] {
			return nil, fault.Invalid("import_required", c.Title+" is required: give it one of the file's columns")
		}
	}
	return out, nil
}

// ------------------------------------------------------------------ run --

// errCancelled ends a run the person cancelled (its transaction is rolled
// back).
var errCancelled = errors.New("tables: import cancelled")

// ImportJob is the run's job kind, for the app to register with its
// lane: a long import has 30 minutes, and a run cut short by a restart
// starts again from its first row (its writes were never committed).
func (s *Service) ImportJob() jobs.Kind {
	return jobs.Kind{Name: ImportKind, Lane: ImportLane, Timeout: 30 * time.Minute, MaxAttempts: 3, Handler: s.runImport,
		OnFail: func(ctx context.Context, raw json.RawMessage, err error) {
			// Out of attempts on an error of the server's (refusals end the
			// run themselves, with their reason): the person is told so.
			var p importJob
			if json.Unmarshal(raw, &p) == nil {
				s.end(ctx, p, "failed", "The import stopped; try again")
			}
		}}
}

// SweepJob deletes imports a day old (their staged rows with them),
// hourly.
func (s *Service) SweepJob() jobs.Kind {
	return jobs.Kind{Name: ImportSweepKind, Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := store.New(s.pool).SweepTableImports(ctx)
		return err
	}}
}

// runImport runs one import (the job's handler).
func (s *Service) runImport(ctx context.Context, raw json.RawMessage) error {
	var p importJob
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	q := store.New(s.pool)
	state, err := q.StartTableImport(ctx, p.ID)
	if db.NotFound(err) {
		return nil // gone, or no longer queued (cancelled while it waited)
	}
	if err != nil {
		return err
	}
	if state == "cancelling" {
		s.end(ctx, p, "cancelled", "")
		return nil
	}
	im, err := q.TableImportByID(ctx, p.ID)
	if err != nil {
		return err
	}
	var run ImportRun
	if err := json.Unmarshal(im.Plan, &run); err != nil {
		return jobs.Permanent(err)
	}
	var afters []func()
	var table int64
	err = db.InTx(ctx, s.pool, func(tq *store.Queries) error {
		var err error
		table, afters, err = s.importRows(ctx, tq, p, im, run)
		return err
	})
	switch {
	case err == nil:
		// What the table's home asked for once the rows are in (Spaces'
		// notifications), now that they are; the content index hears of
		// the table as a whole (one note for 50,000 rows, not 50,000).
		for _, f := range afters {
			f()
		}
		s.changed(ctx, Change{Table: table})
		st, _ := s.importState(ctx, q, p.ID, p.Actor.ID, false)
		s.tell(ctx, p.Actor.ID, st)
		return nil
	case errors.Is(err, errCancelled):
		s.end(ctx, p, "cancelled", "")
		return nil
	case ctx.Err() != nil:
		return err // a restart: the run starts again elsewhere
	}
	// A refusal (a name taken meanwhile, the table gone or no longer the
	// person's to change) ends the run with its reason; it is done, not
	// retried.
	if errors.Is(err, fault.NotFound) || errors.Is(err, fault.Forbidden) {
		s.end(ctx, p, "failed", "The table is gone or can no longer be changed")
		return nil
	}
	if f, ok := fault.As(err); ok {
		s.end(ctx, p, "failed", f.Message)
		return nil
	}
	return err
}

// importRows writes the staged rows in tq's transaction: makes the new
// table or opens the one appended to, reads every staged row by key, and
// writes those that fit, a batch at a time. It answers the table and
// what its home's hooks ask to run after the transaction.
func (s *Service) importRows(ctx context.Context, tq *store.Queries, p importJob, im store.TblImport, run ImportRun) (int64, []func(), error) {
	loc, err := time.LoadLocation(run.TZ)
	if err != nil {
		loc = time.UTC
	}
	var guesses []Guess
	_ = json.Unmarshal(im.Guesses, &guesses)
	from := int32(0)
	if run.Header {
		from = 1
	}
	if err := tq.ClearTableImportProblems(ctx, im.ID); err != nil {
		return 0, nil, err
	}
	// The rows' two GIN indexes (values, search trigrams) take new rows
	// into their pending lists and merge them in bulk: a larger list for
	// this transaction alone merges an import in a few big steps.
	if err := tq.SetLocalGinPendingList(ctx); err != nil {
		return 0, nil, err
	}
	var (
		t       store.TblTable
		a       Access
		have    []cols.Column
		targets []target
	)
	if run.TableID != 0 {
		if t, a, err = s.Open(p.Actor, run.TableID)(ctx, tq); err != nil {
			return 0, nil, err
		}
		if err := acl.Need(a.Level, acl.Edit); err != nil {
			return 0, nil, err
		}
		if err := LockForRows(ctx, tq, t.ID); err != nil {
			return 0, nil, err
		}
		if have, err = Columns(ctx, tq, t.ID); err != nil {
			return 0, nil, err
		}
		if targets, err = run.into(have); err != nil {
			return 0, nil, err
		}
	} else {
		if t, err = s.createIn(ctx, tq, p.Actor, TableEdit{Title: run.Title}); err != nil {
			return 0, nil, err
		}
		a = Access{Actor: p.Actor, Level: acl.Full}
		if have, err = Columns(ctx, tq, t.ID); err != nil {
			return 0, nil, err
		}
		if targets, have, err = s.makeColumns(ctx, tq, t, a, have, im.ID, from, run, guesses); err != nil {
			return 0, nil, err
		}
	}
	for i := range targets {
		targets[i].opts.decimalComma, targets[i].opts.loc, targets[i].opts.choices = im.DecimalComma, loc, targets[i].col.Settings.Choices
	}
	check := &checker{q: tq, cols: have, look: s.asWriter(a)}
	rows := int(im.Total - from)
	imported, skipped, done := 0, 0, 0
	var afters []func()
	last := time.Time{}
	// Where the time goes, for the log line at the end: reading and
	// checking the cells, and writing the rows.
	var reading, writing time.Duration
	for at := from; ; {
		began := time.Now()
		staged, err := tq.TableImportRows(ctx, store.TableImportRowsParams{ImportID: im.ID, I: at, Limit: importBatch})
		if err != nil {
			return 0, nil, err
		}
		if len(staged) == 0 {
			break
		}
		at = staged[len(staged)-1].I + 1
		vals := make([]map[string]any, 0, len(staged))
		var bad []int32
		var why []string
		for _, r := range staged {
			data := make(map[string]any, len(targets))
			for _, tg := range targets {
				c := sheets.Cell{}
				if tg.index < len(r.Cells) {
					c = decodeCell(r.Cells[tg.index])
				}
				v, ok := read(c, tg.col.Kind, tg.opts)
				if !ok {
					v = strings.TrimSpace(cellString(c)) // the check names what is wrong with it
				}
				if v != nil {
					data[tg.col.Key] = v
				}
			}
			if len(data) == 0 {
				bad, why = append(bad, r.I), append(why, "No values in the columns kept")
				continue
			}
			v, err := check.check(ctx, data, nil)
			if f, ok := fault.As(err); ok {
				bad, why = append(bad, r.I), append(why, f.Message)
				continue
			}
			if err != nil {
				return 0, nil, err
			}
			vals = append(vals, v)
		}
		reading += time.Since(began)
		if len(vals) > 0 {
			began = time.Now()
			n, after, err := importInsert(ctx, tq, t, a, vals)
			if err != nil {
				return 0, nil, err
			}
			writing += time.Since(began)
			afters = append(afters, after...)
			imported += n
		}
		if len(bad) > 0 {
			if err := tq.MarkTableImportProblems(ctx, store.MarkTableImportProblemsParams{ImportID: im.ID, Places: bad, Problems: why}); err != nil {
				return 0, nil, err
			}
			skipped += len(bad)
		}
		done += len(staged)
		// Progress, outside the transaction, so the tabs see it now; its
		// answer says whether the person cancelled meanwhile.
		state, err := store.New(s.pool).TableImportProgress(ctx, store.TableImportProgressParams{ID: im.ID, Done: int32(done)})
		if err != nil {
			return 0, nil, err
		}
		if state == "cancelling" {
			return 0, nil, errCancelled
		}
		if time.Since(last) >= progressEvery {
			last = time.Now()
			s.tell(ctx, p.Actor.ID, ImportState{ID: im.ID, Name: im.Name, State: "running", Rows: rows, Done: done})
		}
	}
	if done == 0 && rows > 0 {
		return 0, nil, fault.Invalid("import_gone", "The file's rows are gone: upload it again")
	}
	if err := tq.TouchTable(ctx, store.TouchTableParams{ID: t.ID, Delta: int64(imported)}); err != nil {
		return 0, nil, err
	}
	slog.InfoContext(ctx, "table import written", "import", im.ID, "table", t.ID, "rows", imported, "left_out", skipped,
		"read_ms", reading.Milliseconds(), "write_ms", writing.Milliseconds())
	if err := tq.FinishTableImport(ctx, store.FinishTableImportParams{ID: im.ID, Imported: int32(imported), Skipped: int32(skipped), TableID: &t.ID}); err != nil {
		return 0, nil, err
	}
	return t.ID, afters, nil
}

// importInsert writes a batch of checked rows: through insertRows when
// the table's home hears of writes (Spaces' approval and alerts need each
// row), otherwise in the same one statement with nothing read back, which
// is most of an import's time saved on the way back (the rows' values and
// search text).
func importInsert(ctx context.Context, tq *store.Queries, t store.TblTable, a Access, vals []map[string]any) (int, []func(), error) {
	if a.Hooks != nil {
		made, after, err := insertRows(ctx, tq, t, a, vals)
		return len(made), after, err
	}
	raws, approval := rowsToWrite(t, a, vals)
	n, err := tq.CreateRowsQuiet(ctx, store.CreateRowsQuietParams{TableID: t.ID, Data: raws, Approval: approval, CreatedBy: &a.Actor.ID})
	return int(n), nil, err
}

// makeColumns gives a new table the plan's columns: the first kept text
// column becomes the table's Title column (renamed), the rest are added in
// the file's order. The Title column is settled first: another of the
// file's columns may be called "Title". It is not required here, since the
// file may have no text column, or rows with none in it. A choice column's
// choices are its values, in the order first seen. It answers the targets
// and the table's columns.
func (s *Service) makeColumns(ctx context.Context, tq *store.Queries, t store.TblTable, a Access, have []cols.Column, importID int64, from int32,
	run ImportRun, guesses []Guess) ([]target, []cols.Column, error) {
	var out []target
	first := slices.IndexFunc(run.Columns, func(c ImportColumn) bool { return !c.Skip && c.Kind == "text" })
	if first >= 0 {
		have[0].Title = run.Columns[first].Title
	} else {
		// No text: the table's own column stays, empty, under a name the
		// file has not.
		for i, base := 1, have[0].Title; slices.ContainsFunc(run.Columns, func(c ImportColumn) bool {
			return !c.Skip && strings.EqualFold(strings.TrimSpace(c.Title), have[0].Title)
		}); {
			i++
			have[0].Title = base + " " + strconv.Itoa(i)
		}
	}
	have[0].Required = false
	raw, _ := json.Marshal(have[0].Settings)
	if err := tq.UpdateTableColumn(ctx, store.UpdateTableColumnParams{ID: have[0].ID, Title: have[0].Title, Settings: raw}); err != nil {
		return nil, nil, err
	}
	for i, c := range run.Columns {
		if c.Skip {
			continue
		}
		if i == first {
			out = append(out, target{index: c.Index, col: have[0], opts: readOpts{monthFirst: c.MonthFirst}})
			continue
		}
		set := cols.ColumnSettings{}
		switch c.Kind {
		case "currency":
			if c.Index < len(guesses) {
				set.Currency = guesses[c.Index].Currency
			}
			if set.Currency == "" {
				return nil, nil, fault.Invalid("column_currency", c.Title+": its values carry no currency sign; import it as a number")
			}
		case "choice", "multichoice":
			choices, err := s.choicesOf(ctx, tq, importID, c.Index, from, c.Kind == "multichoice")
			if err != nil {
				return nil, nil, err
			}
			if len(choices) == 0 {
				return nil, nil, fault.Invalid("column_choices", c.Title+": no values to make choices of")
			}
			if len(choices) > maxChoices {
				return nil, nil, fault.Invalid("column_choices", c.Title+": more than 200 different values; import it as text")
			}
			set.Choices = choices
		}
		if (c.Kind == "text" || c.Kind == "note") && c.Index < len(guesses) && guesses[c.Index].Kind == "note" {
			c.Kind = "note"
		}
		col, err := s.addColumn(ctx, tq, t, a, have, TableColumn{Title: c.Title, Kind: c.Kind, Settings: set})
		if err != nil {
			return nil, nil, err
		}
		have = append(have, col)
		out = append(out, target{index: c.Index, col: col, opts: readOpts{monthFirst: c.MonthFirst}})
	}
	return out, have, nil
}

// choicesOf is a column's values, each once (case aside) in the order
// first seen; a multiple choice column's split at commas. At most one
// over maxChoices, so too many can be told.
func (s *Service) choicesOf(ctx context.Context, tq *store.Queries, importID int64, index int, from int32, multiple bool) ([]string, error) {
	vals, err := tq.TableImportValues(ctx, store.TableImportValuesParams{ImportID: importID, Col: int32(index + 1), FromRow: from, MaxValues: 5000})
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	add := func(v string) {
		v = strings.TrimSpace(v)
		if r := []rune(v); v == "" || len(r) > 255 || seen[strings.ToLower(v)] {
			return
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	for _, raw := range vals {
		v := cellString(decodeCell(raw))
		if multiple {
			for _, p := range strings.Split(v, ",") {
				add(p)
			}
		} else {
			add(v)
		}
		if len(out) > maxChoices {
			break
		}
	}
	return out, nil
}

// end marks a run cancelled or failed and tells the person's tabs.
func (s *Service) end(ctx context.Context, p importJob, state, msg string) {
	ctx = context.WithoutCancel(ctx)
	q := store.New(s.pool)
	if err := q.EndTableImport(ctx, store.EndTableImportParams{ID: p.ID, State: state, Error: msg}); err != nil {
		return
	}
	if st, err := s.importState(ctx, q, p.ID, p.Actor.ID, false); err == nil {
		s.tell(ctx, p.Actor.ID, st)
	}
}

// tell sends an import's state to its maker's tabs (best effort: the
// dialog also asks for it when its stream reconnects).
func (s *Service) tell(ctx context.Context, user int64, st ImportState) {
	if s.events != nil {
		st.Problems = nil
		_ = s.events.Publish(context.WithoutCancel(ctx), []int64{user}, nil, ImportEvent, st)
	}
}

// --------------------------------------------------------------- report --

// Import is where one of actor's imports is, with the first rows left out
// once it is done.
func (s *Service) Import(ctx context.Context, actor Actor, id int64) (ImportState, error) {
	return s.importState(ctx, store.New(s.pool), id, actor.ID, true)
}

func (s *Service) importState(ctx context.Context, q *store.Queries, id, user int64, problems bool) (ImportState, error) {
	im, err := q.GetTableImport(ctx, store.GetTableImportParams{ID: id, UserID: user})
	if db.NotFound(err) {
		return ImportState{}, fault.NotFound
	}
	if err != nil {
		return ImportState{}, err
	}
	var run ImportRun
	_ = json.Unmarshal(im.Plan, &run)
	st := stateOf(im, run)
	if problems && im.State == "done" && im.Skipped > 0 {
		rows, err := q.TableImportProblems(ctx, store.TableImportProblemsParams{ImportID: id, I: 0, Limit: problemsShown})
		if err != nil {
			return st, err
		}
		for _, r := range rows {
			st.Problems = append(st.Problems, ImportProblem{Row: int(r.N), Problem: r.Problem})
		}
	}
	return st, nil
}

// stateOf is an import's row as its state.
func stateOf(im store.TblImport, run ImportRun) ImportState {
	rows := int(im.Total)
	if run.Header && rows > 0 {
		rows--
	}
	st := ImportState{ID: im.ID, Name: im.Name, State: im.State, Rows: rows, Done: int(im.Done), Imported: int(im.Imported),
		Skipped: int(im.Skipped), Error: im.Error}
	if im.TableID != nil {
		st.TableID = *im.TableID
	}
	return st
}

// CancelImport stops one of actor's imports: a queued one at once, a
// running one between two batches, everything it wrote undone.
func (s *Service) CancelImport(ctx context.Context, actor Actor, id int64) (ImportState, error) {
	q := store.New(s.pool)
	state, err := q.CancelTableImport(ctx, store.CancelTableImportParams{ID: id, UserID: actor.ID})
	if db.NotFound(err) {
		return s.importState(ctx, q, id, actor.ID, false) // done already, or not one's own (404)
	}
	if err != nil {
		return ImportState{}, err
	}
	if state == "cancelled" && s.queue != nil {
		_, _ = s.queue.Cancel(ctx, ImportKind, importKey(id))
	}
	st, err := s.importState(ctx, q, id, actor.ID, false)
	if err == nil {
		s.tell(ctx, actor.ID, st)
	}
	return st, err
}

// LeftOut writes the rows an import left out as CSV, as they were in the
// file, with the first row's names (when it had them) and a last column
// saying why, so they can be put right and imported again.
func (s *Service) LeftOut(ctx context.Context, actor Actor, id int64, out io.Writer) error {
	q := store.New(s.pool)
	im, err := q.GetTableImport(ctx, store.GetTableImportParams{ID: id, UserID: actor.ID})
	if db.NotFound(err) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	var run ImportRun
	_ = json.Unmarshal(im.Plan, &run)
	bw := bufio.NewWriterSize(out, 64<<10)
	bw.WriteString("\ufeff")
	w := csv.NewWriter(bw)
	line := make([]string, im.Width+2)
	text := func(cells []string) {
		for c := range int(im.Width) {
			line[c+1] = ""
			if c < len(cells) {
				line[c+1] = cellText(decodeCell(cells[c]))
			}
		}
	}
	line[0] = "Row"
	if run.Header {
		first, err := q.TableImportRows(ctx, store.TableImportRowsParams{ImportID: id, I: 0, Limit: 1})
		if err != nil {
			return err
		}
		if len(first) == 1 {
			text(first[0].Cells)
		}
	} else {
		for c := range int(im.Width) {
			line[c+1] = "Column " + strconv.Itoa(c+1)
		}
	}
	line[len(line)-1] = "Problem"
	if err := w.Write(line); err != nil {
		return err
	}
	for at := int32(0); ; {
		rows, err := q.TableImportProblems(ctx, store.TableImportProblemsParams{ImportID: id, I: at, Limit: importBatch})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			line[0] = strconv.Itoa(int(r.N))
			text(r.Cells)
			line[len(line)-1] = r.Problem
			if err := w.Write(line); err != nil {
				return err
			}
		}
		at = rows[len(rows)-1].I + 1
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return bw.Flush()
}
