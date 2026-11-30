-- +goose Up
-- Tables' import (phase 8a, step T3; internal/tables import.go). A file
-- is read once, as it is uploaded, into staged rows: the dialog's
-- preview and the guessed kinds come from them, and the import itself,
-- a job in the "tables-import" lane, reads them back in order by key
-- and writes the table's rows in one transaction (Cancel undoes all of
-- it). A row that does not fit keeps its reason here for the report and
-- the "rows left out" file. Imports go a day after they were made.
CREATE TABLE tbl_imports (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          text NOT NULL CHECK (length(name) <= 255),
    state         text NOT NULL DEFAULT 'staging'
                  CHECK (state IN ('staging', 'staged', 'queued', 'running', 'cancelling', 'cancelled', 'done', 'failed')),
    -- How the file writes numbers (1.234,5), as its separator said.
    decimal_comma boolean NOT NULL DEFAULT false,
    -- The file's columns and staged rows (its first row too).
    width         int NOT NULL DEFAULT 0,
    total         int NOT NULL DEFAULT 0,
    -- Each column's guessed kind (tables.Guess), and the plan run (tables.ImportRun).
    guesses       jsonb NOT NULL DEFAULT '[]',
    plan          jsonb,
    done          int NOT NULL DEFAULT 0,
    imported      int NOT NULL DEFAULT 0,
    skipped       int NOT NULL DEFAULT 0,
    table_id      bigint REFERENCES tbl_tables (id) ON DELETE SET NULL,
    error         text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz
);
CREATE INDEX tbl_imports_user ON tbl_imports (user_id);
CREATE INDEX tbl_imports_table ON tbl_imports (table_id) WHERE table_id IS NOT NULL;
CREATE INDEX tbl_imports_created ON tbl_imports (created_at);

-- A staged row: i is its place among the file's rows (0 the first), n
-- its number in the file (a CSV's line, a sheet's row), cells its values
-- each with its kind's letter in front (internal/tables import.go, cellCode).
CREATE TABLE tbl_import_rows (
    import_id bigint NOT NULL REFERENCES tbl_imports (id) ON DELETE CASCADE,
    i         int NOT NULL,
    n         int NOT NULL,
    cells     text[] NOT NULL,
    problem   text,
    PRIMARY KEY (import_id, i)
);
CREATE INDEX tbl_import_rows_problems ON tbl_import_rows (import_id, i) WHERE problem IS NOT NULL;

-- +goose Down
DROP TABLE tbl_import_rows;
DROP TABLE tbl_imports;
