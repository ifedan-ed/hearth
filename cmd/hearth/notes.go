package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/users"
)

const notesUsage = `usage: hearth notes reindex (--user NAME | --all)
       hearth notes migrate --user NAME [--apply] [--report FILE]
       hearth notes migrate --user NAME --undo [--run ID]

reindex  builds the Notes index again from the files alone: every page
         and notebook settings file read, rows of files that are gone
         dropped (docs/notes-v2.md, B1). Safe at any time.
migrate  writes a person's notebooks in syntax v2 (docs/notes-v2.md,
         B10): links by name, order and placements in the pages' front
         matter, colours and order in _notebook.json, OneNote subpages
         beside their pages. Without --apply it only says what it would
         do (the default). Running it again changes nothing; a run
         stopped anywhere is finished by running it again; every file
         it writes keeps its old content as a labelled version.
  --undo    puts back the files of a run (--run, as the report names it)
            or of every run, where they are still as it left them`

// notesCommand is Notes' upkeep: the index and the migration.
func notesCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(notesUsage)
	}
	fl := flag.NewFlagSet("notes "+args[0], flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprintln(fl.Output(), notesUsage) }
	user := fl.String("user", "", "")
	all := fl.Bool("all", false, "")
	apply := fl.Bool("apply", false, "")
	undo := fl.Bool("undo", false, "")
	run := fl.String("run", "", "")
	reportFile := fl.String("report", "", "")
	if err := fl.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	switch {
	case args[0] != "reindex" && args[0] != "migrate":
		return fmt.Errorf("unknown notes command %q\n%s", args[0], notesUsage)
	case fl.NArg() > 0:
		return fmt.Errorf("unexpected %q\n%s", fl.Arg(0), notesUsage)
	case args[0] == "reindex" && (*user == "") == !*all:
		return errors.New("give --user NAME or --all\n" + notesUsage)
	case args[0] == "migrate" && (*user == "" || *all):
		return errors.New("migrate is for one person at a time: --user NAME\n" + notesUsage)
	case *apply && *undo:
		return errors.New("--apply and --undo are two different runs")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	var who []users.User
	if *all {
		for off := int32(0); ; off += 200 {
			page, _, err := a.Users.List(ctx, "", off, 200)
			if err != nil {
				return err
			}
			who = append(who, page...)
			if len(page) < 200 {
				break
			}
		}
	} else {
		u, err := a.Users.ByUsername(ctx, *user)
		if err != nil {
			return fmt.Errorf("no Hearth account %q", *user)
		}
		who = []users.User{u}
	}
	for _, u := range who {
		fu := files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == users.KindGuest}
		if args[0] == "reindex" {
			rep, err := a.Notes.Reindex(ctx, fu)
			fmt.Printf("%s: %d notebooks, %d pages indexed, %d rows of files gone dropped, in %v\n",
				u.Username, rep.Notebooks, rep.Pages, rep.Dropped, rep.Took.Round(1e6))
			for _, f := range rep.Failed {
				fmt.Println("  not indexed:", f)
			}
			if err != nil {
				return err
			}
			continue
		}
		rep, err := a.Notes.Migrate(ctx, fu, notes.MigrateOptions{Apply: *apply, Undo: *undo, Run: *run})
		if rep != nil {
			writeMigrateReport(os.Stdout, u.Username, rep, *undo)
			if *reportFile != "" {
				if err := writeJSON(*reportFile, rep); err != nil {
					return err
				}
			}
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return errors.New("stopped; run the same command again to finish")
			}
			return err
		}
		if len(rep.Failed) > 0 {
			return fmt.Errorf("%d items failed (named above)", len(rep.Failed))
		}
	}
	return nil
}

// writeMigrateReport prints a migration's report for a person.
func writeMigrateReport(w io.Writer, who string, r *notes.MigrateReport, undo bool) {
	if undo {
		fmt.Fprintf(w, "%s: %d changes undone\n", who, r.Undone)
		for _, l := range r.Left {
			fmt.Fprintln(w, "  left:", l)
		}
		for _, f := range r.Failed {
			fmt.Fprintln(w, "  failed:", f)
		}
		return
	}
	mode := "ran"
	if r.DryRun {
		mode = "dry run, nothing written"
	}
	fmt.Fprintf(w, "%s (%s; run %s): %d notebooks, %d pages: %d to write, %d to move, %d untouched; %d settings files\n",
		who, mode, r.Run, r.Notebooks, r.Pages, r.Written, r.Moved, r.Untouched, r.Settings)
	fmt.Fprintf(w, "  links by name %d (to pages that are gone, kept as they are: %d); order keys %d; placements %d\n",
		r.Links, r.Broken, r.Orders, r.Placed)
	for _, c := range r.Changes {
		line := "  " + c.Path
		if c.MoveTo != "" {
			line += " -> " + c.MoveTo
		}
		if len(c.What) > 0 {
			line += ": " + strings.Join(c.What, "; ")
		}
		fmt.Fprintln(w, line)
	}
	for _, p := range r.Waiting {
		fmt.Fprintln(w, "  left for its next opening (co-editing edits not in the file yet):", p)
	}
	for _, p := range r.Refused {
		fmt.Fprintln(w, "  left as it is (its change could not be written exactly):", p)
	}
	for _, f := range r.Failed {
		fmt.Fprintln(w, "  failed:", f)
	}
}

// writeJSON writes v as indented JSON to file, readable by its owner only.
func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o600)
}
