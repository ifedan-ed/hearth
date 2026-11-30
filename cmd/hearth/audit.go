package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"time"

	"hearth/internal/audit"
	"hearth/internal/readaudit"
)

const auditUsage = "usage: hearth audit export --what log|reads --from YYYY-MM-DD --to YYYY-MM-DD [--format csv|jsonl] > FILE\n" +
	"       hearth audit verify [--file EXPORT.jsonl]"

// auditCommand exports the audit log or the audit of reads (docs/plans/
// organisations.md, O6) to standard output, as Administration, Audit
// does; the export is itself recorded in the log, by "hearth" on the
// command line. The end day is included. "verify" checks the log's hash
// chain in the database, or a JSON Lines export of the log on its own.
func auditCommand(args []string) error {
	if len(args) > 0 && args[0] == "verify" {
		return auditVerify(args[1:])
	}
	if len(args) == 0 || args[0] != "export" {
		return errors.New(auditUsage)
	}
	fl := flag.NewFlagSet("audit export", flag.ContinueOnError)
	what := fl.String("what", readaudit.ExportLog, "log or reads")
	format := fl.String("format", readaudit.FormatCSV, "csv or jsonl")
	from := fl.String("from", "", "the first day (UTC)")
	to := fl.String("to", "", "the last day (UTC), included")
	if err := fl.Parse(args[1:]); err != nil {
		return err
	}
	f, err1 := time.Parse(time.DateOnly, *from)
	t, err2 := time.Parse(time.DateOnly, *to)
	if err1 != nil || err2 != nil || fl.NArg() > 0 {
		return errors.New(auditUsage)
	}
	x := readaudit.Export{What: *what, Format: *format, From: f, To: t.Add(24 * time.Hour)}
	if err := x.Check(); err != nil {
		return err
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if err := a.ReadAudit.Audited(ctx, audit.Actor{Name: "hearth (command line)"}, x); err != nil {
		return err
	}
	w := bufio.NewWriterSize(os.Stdout, 1<<16)
	if err := a.ReadAudit.Write(ctx, w, x); err != nil {
		return err
	}
	return w.Flush()
}

// auditVerify checks the hash chain and prints the report as JSON; it
// exits non-zero when anything does not hold. With --file it reads an
// export and needs no database (an auditor's copy), and prints the hash
// the export's first entry follows, to compare with that day's anchor.
func auditVerify(args []string) error {
	fl := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	file := fl.String("file", "", "a JSON Lines export of the log")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 {
		return errors.New(auditUsage)
	}
	var rep audit.ChainReport
	out := map[string]any{}
	if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		var first string
		if rep, first, err = audit.VerifyLines(f); err != nil {
			return err
		}
		out["follows"] = first
	} else {
		ctx := context.Background()
		a, err := openApp(ctx)
		if a != nil {
			defer a.Close()
		}
		if err != nil {
			return err
		}
		if rep, err = a.ReadAudit.Verify(ctx, audit.Actor{Name: "hearth (command line)"}); err != nil {
			return err
		}
	}
	out["report"] = rep
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	if !rep.OK {
		return errors.New("the audit log's chain does not hold")
	}
	return nil
}
