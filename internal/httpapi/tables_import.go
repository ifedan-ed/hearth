package httpapi

// Tables' import (internal/tables import.go): a file is uploaded and
// staged (the answer is its preview), its plan is run in the background,
// and the run's state and the rows it left out are asked for here. The
// routes are /table-imports, not under /tables/{id}: Go's router would
// find /tables/import/{id} and /tables/{id}/rows equally specific.

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/sheets"
	"hearth/internal/tables"
)

// The largest file an import takes: a workbook is spooled to a temporary
// file (a zip is read with random access), text streams as it arrives.
const (
	maxImportText     = 200 << 20
	maxImportWorkbook = 100 << 20
)

type tableImportInput struct {
	Name  string `query:"name" maxLength:"255" doc:"The file's name"`
	Table int64  `query:"table" doc:"The table the rows will go into (none: a new table)"`
	streamBody
}

type tableImportPath struct {
	ID int64 `path:"id"`
}

type tableImportRunInput struct {
	ID   int64 `path:"id"`
	Body tables.ImportRun
}

func (s *Server) registerTableImports() {
	tags := []string{"Tables"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	who := func(ctx context.Context) tables.Actor { return tableActor(principal(ctx)) }

	stage := op("table-import", http.MethodPost, "/table-imports", "Upload a CSV, TSV or Excel file to import: its preview, with each column's guessed kind")
	stage.DefaultStatus = 201
	register(s, stage, Browser,
		func(ctx context.Context, in *tableImportInput) (*body[tables.ImportPreview], error) {
			var into tables.Open
			if in.Table != 0 {
				into = s.tables.Open(who(ctx), in.Table)
			}
			br := bufio.NewReaderSize(in.body, 64<<10)
			head, _ := br.Peek(4)
			if sheets.IsWorkbook(head) {
				tmp, size, err := spool(br, maxImportWorkbook, fault.New(413, "too_large", "The workbook is larger than 100 MB"))
				if err != nil {
					return nil, err
				}
				defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
				wb, err := sheets.OpenWorkbook(tmp, size)
				if err != nil {
					return nil, fault.Invalid("import_format", "Not a CSV, TSV or Excel (.xlsx) file")
				}
				defer wb.Close()
				return out(s.tables.Stage(ctx, who(ctx), in.Name, wb, false, into))
			}
			if strings.HasSuffix(strings.ToLower(in.Name), ".xls") {
				return nil, fault.Invalid("import_format", "Save the workbook as .xlsx (Excel 2007 or later) to import it")
			}
			d, err := sheets.NewDelimited(&capped{r: br, left: maxImportText, tooLarge: fault.New(413, "too_large", "The file is larger than 200 MB")})
			if err != nil {
				return nil, fault.Invalid("import_format", "Not a CSV, TSV or Excel (.xlsx) file")
			}
			return out(s.tables.Stage(ctx, who(ctx), in.Name, d, d.DecimalComma, into))
		})
	register(s, op("table-import-state", http.MethodGet, "/table-imports/{id}", "Where one's import is; the first rows it left out once done"), Browser,
		func(ctx context.Context, in *tableImportPath) (*body[tables.ImportState], error) {
			return out(s.tables.Import(ctx, who(ctx), in.ID))
		})
	register(s, op("table-import-run", http.MethodPost, "/table-imports/{id}/run", "Import a staged file by a plan (in the background, with progress on the event stream)"), Browser,
		func(ctx context.Context, in *tableImportRunInput) (*body[tables.ImportState], error) {
			return out(s.tables.StartImport(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("table-import-cancel", http.MethodPost, "/table-imports/{id}/cancel", "Stop an import; nothing it wrote stays"), Browser,
		func(ctx context.Context, in *tableImportPath) (*body[tables.ImportState], error) {
			return out(s.tables.CancelImport(ctx, who(ctx), in.ID))
		})
	leftOut := op("table-import-left-out", http.MethodGet, "/table-imports/{id}/left-out", "The rows an import left out, as CSV, with why")
	leftOut.Responses = map[string]*huma.Response{"200": {Description: "The rows", Content: map[string]*huma.MediaType{"text/csv": {}}}}
	register(s, leftOut, Browser,
		func(ctx context.Context, in *tableImportPath) (*huma.StreamResponse, error) {
			st, err := s.tables.Import(ctx, who(ctx), in.ID)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				name := strings.TrimSuffix(st.Name, ".csv")
				if i := strings.LastIndexByte(name, '.'); i > 0 {
					name = name[:i]
				}
				hctx.SetHeader("Content-Type", "text/csv; charset=utf-8")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name+" - left out.csv"))
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetStatus(http.StatusOK)
				if err := s.tables.LeftOut(ctx, who(ctx), in.ID, hctx.BodyWriter()); err != nil {
					if ctx.Err() == nil {
						slog.ErrorContext(ctx, "table import's left-out rows cut short", "import", in.ID, "err", err)
					}
					// An answer that ends in order would pass for the whole file.
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})
}
