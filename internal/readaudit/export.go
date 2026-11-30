package readaudit

import (
	"context"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// What an export holds, and its formats.
const (
	ExportLog   = "log"
	ExportReads = "reads"

	FormatCSV   = "csv"
	FormatJSONL = "jsonl"
)

// exportPage is how many rows an export reads at a time: it never holds
// the whole range.
const exportPage = 2000

// Export asks for one export: the log or the reads in [From, To).
type Export struct {
	What   string
	Format string
	From   time.Time
	To     time.Time
}

// Check refuses an export that cannot be made.
func (x Export) Check() error {
	switch {
	case x.What != ExportLog && x.What != ExportReads:
		return fault.Invalid("export_what", "Export the log or the reads")
	case x.Format != FormatCSV && x.Format != FormatJSONL:
		return fault.Invalid("export_format", "Use CSV or JSON Lines")
	case !x.From.Before(x.To):
		return fault.Invalid("export_dates", "The start must be before the end")
	}
	return nil
}

// Name is the export's file name.
func (x Export) Name() string {
	ext := map[string]string{FormatCSV: ".csv", FormatJSONL: ".jsonl"}[x.Format]
	return "hearth-audit-" + x.What + "-" + x.From.UTC().Format("2006-01-02") + "-" + x.To.UTC().Format("2006-01-02") + ext
}

// Audited records the export (who, what, the dates and the format), in
// the log itself, before the first byte is written.
func (s *Service) Audited(ctx context.Context, actor audit.Actor, x Export) error {
	return audit.Record(ctx, s.q, actor, audit.AuditExported, audit.Target{Type: "audit", Name: x.What},
		map[string]any{"from": x.From, "to": x.To, "format": x.Format})
}

// logHeader and readHeader are the CSV columns, also the JSON names.
var (
	// The log's last three are its hash chain (internal/audit chain.go):
	// the entry's place, the hash before it and its own, in hex.
	logHeader  = []string{"id", "at", "actorId", "actorName", "action", "targetType", "targetId", "targetName", "ip", "userAgent", "details", "seq", "prevHash", "hash"}
	readHeader = []string{"id", "at", "userId", "username", "kind", "target", "targetName", "action", "ip"}
)

// Write streams the export to w, a page at a time, oldest first. The log
// is sealed first, so every entry in it carries its hashes.
func (s *Service) Write(ctx context.Context, w io.Writer, x Export) error {
	if err := x.Check(); err != nil {
		return err
	}
	if x.What == ExportLog {
		if _, err := s.chain.Seal(ctx); err != nil {
			return err
		}
	}
	header := logHeader
	if x.What == ExportReads {
		header = readHeader
	}
	out := newRows(w, x.Format, header)
	var after int64
	for {
		rows, last, err := s.page(ctx, x, after)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := out.row(r); err != nil {
				return err
			}
		}
		if err := out.flush(); err != nil {
			return err
		}
		if len(rows) < exportPage {
			return nil
		}
		after = last
	}
}

// page reads the next page after an id, as rows of the header's values.
func (s *Service) page(ctx context.Context, x Export, after int64) ([][]any, int64, error) {
	var out [][]any
	var last int64
	if x.What == ExportReads {
		rows, err := s.q.ReadsBetween(ctx, store.ReadsBetweenParams{FromAt: x.From, ToAt: x.To, After: after, Lim: exportPage})
		for _, r := range rows {
			out = append(out, []any{r.ID, r.At, r.UserID, r.Username, r.Kind, r.Target, r.TargetName, r.Action, r.Ip})
			last = r.ID
		}
		return out, last, err
	}
	rows, err := s.q.LogBetween(ctx, store.LogBetweenParams{FromAt: x.From, ToAt: x.To, After: after, Lim: exportPage})
	for _, r := range rows {
		var actor int64
		if r.ActorID != nil {
			actor = *r.ActorID
		}
		var seq int64
		if r.ChainSeq != nil {
			seq = *r.ChainSeq
		}
		out = append(out, []any{r.ID, r.At, actor, r.ActorName, r.Action, r.TargetType, r.TargetID, r.TargetName, r.Ip, r.UserAgent, json.RawMessage(r.Details),
			seq, hex.EncodeToString(r.PrevHash), hex.EncodeToString(r.Hash)})
		last = r.ID
	}
	return out, last, err
}

// rows writes rows as CSV (a header first) or as JSON objects, one a
// line.
type rows struct {
	format string
	header []string
	csv    *csv.Writer
	enc    *json.Encoder
}

func newRows(w io.Writer, format string, header []string) *rows {
	r := &rows{format: format, header: header}
	if format == FormatCSV {
		r.csv = csv.NewWriter(w)
		_ = r.csv.Write(header)
	} else {
		r.enc = json.NewEncoder(w)
	}
	return r
}

func (r *rows) row(vals []any) error {
	if r.csv != nil {
		rec := make([]string, len(vals))
		for i, v := range vals {
			rec[i] = csvCell(v)
		}
		return r.csv.Write(rec)
	}
	obj := make(map[string]any, len(vals))
	for i, v := range vals {
		obj[r.header[i]] = v
	}
	return r.enc.Encode(obj)
}

func (r *rows) flush() error {
	if r.csv != nil {
		r.csv.Flush()
		return r.csv.Error()
	}
	return nil
}

// csvCell is a value as a CSV cell. Text that a spreadsheet would read as
// a formula (= + - @ first) gets a ' before it, as Tables' exports do.
func csvCell(v any) string {
	var s string
	switch v := v.(type) {
	case int64:
		return strconv.FormatInt(v, 10)
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	case json.RawMessage:
		s = string(v)
	case string:
		s = v
	}
	if s != "" && strings.ContainsAny(s[:1], "=+-@") {
		return "'" + s
	}
	return s
}
