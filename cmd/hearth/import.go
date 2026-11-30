package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"hearth/internal/fault"
	"hearth/internal/ncimport"
)

const importUsage = `usage: hearth import nextcloud --url URL --nc-user ID --password-file FILE --user HEARTH_USER --copy
           [--calendars] [--contacts] [--notes] [--files PATH]... [--max-bytes N] [--dry-run] [--report FILE]

Copies one Nextcloud account into one Hearth account. Nextcloud is only
read, never changed; what changes in Hearth afterwards does not go back.
With no --calendars, --contacts, --notes or --files it only lists what
could be copied, with the sizes of the top-level folders.

  --url            the Nextcloud's address (https://cloud.example.org)
  --nc-user        the Nextcloud account's id
  --password-file  a file holding an app password of that account
                   (/dev/stdin to give it on standard input)
  --user           the Hearth account to copy into
  --copy           copy (the one mode there is)
  --calendars      calendars, task lists and subscriptions
  --contacts       address books
  --notes          the Notes app's notes, into the notebook "Nextcloud Notes"
  --files PATH     a folder (or file) to copy to the same path; repeat for more
  --max-bytes N    stop the files before N bytes (run again for the rest)
  --dry-run        say what would be copied, write nothing
  --report FILE    also write the report as JSON to FILE`

// importCommand is `hearth import nextcloud` (internal/ncimport) and
// `hearth import immich` (immich.go, internal/photoimport).
func importCommand(args []string) error {
	switch {
	case len(args) > 0 && args[0] == "nextcloud":
		return importNextcloud(args[1:])
	case len(args) > 0 && args[0] == "immich":
		return importImmich(args[1:])
	}
	return errors.New(importUsage + "\n\n" + immichUsage)
}

// importNextcloud is `hearth import nextcloud`.
func importNextcloud(args []string) error {
	fl := flag.NewFlagSet("import nextcloud", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprintln(fl.Output(), importUsage) }
	base := fl.String("url", "", "")
	ncUser := fl.String("nc-user", "", "")
	passFile := fl.String("password-file", "", "")
	user := fl.String("user", "", "")
	copyMode := fl.Bool("copy", false, "")
	var opt ncimport.Options
	fl.BoolVar(&opt.Calendars, "calendars", false, "")
	fl.BoolVar(&opt.Contacts, "contacts", false, "")
	fl.BoolVar(&opt.Notes, "notes", false, "")
	fl.Func("files", "", func(p string) error {
		if !strings.HasPrefix(p, "/") {
			return errors.New("give the path from the account's root: /Documents")
		}
		opt.Files = append(opt.Files, p)
		return nil
	})
	fl.Int64Var(&opt.MaxBytes, "max-bytes", 0, "")
	fl.BoolVar(&opt.DryRun, "dry-run", false, "")
	reportFile := fl.String("report", "", "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	switch {
	case fl.NArg() > 0:
		return fmt.Errorf("unexpected %q\n%s", fl.Arg(0), importUsage)
	case *base == "" || *ncUser == "" || *passFile == "" || *user == "":
		return errors.New("--url, --nc-user, --password-file and --user are all needed\n" + importUsage)
	case !*copyMode:
		return errors.New("--copy is needed (the one mode there is)\n" + importUsage)
	case opt.MaxBytes < 0:
		return errors.New("--max-bytes: a number of bytes")
	}
	secret, err := readSecret("--password-file", *passFile)
	if err != nil {
		return err
	}
	client, err := ncimport.NewClient(*base, *ncUser, secret, ncimport.Parallel, nil)
	if err != nil {
		return err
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
	u, err := a.Users.ByUsername(ctx, *user)
	if f, ok := fault.As(err); ok && f.Status == 404 {
		return fmt.Errorf("no Hearth account %q", *user)
	}
	if err != nil {
		return err
	}
	if u.Kind == "guest" || u.Disabled {
		return fmt.Errorf("%s is a guest or disabled account", u.Username)
	}
	storageDir := ""
	if a.Config.Storage.Kind == "local" {
		storageDir = a.Config.Storage.Dir
	}
	im := ncimport.New(ncimport.Deps{Pool: a.Pool, PIM: a.PIM, Files: a.Files, Notes: a.Notes, Log: a.Log, StorageDir: storageDir})
	rep, runErr := im.Run(ctx, ncimport.NewNextcloud(client), ncimport.Account{ID: u.ID, Username: u.Username, Email: u.Email,
		DisplayName: u.DisplayName}, opt)
	if rep != nil {
		rep.WriteText(os.Stdout)
		if *reportFile != "" {
			if err := writeJSON(*reportFile, rep); err != nil {
				return err
			}
		}
	}
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) {
			return errors.New("stopped; run the same command again to finish")
		}
		return runErr
	}
	if n := rep.Failures(); n > 0 {
		return fmt.Errorf("%d items failed (named above)", n)
	}
	return nil
}

// readSecret reads a password or key: the file's first line (the file
// may be /dev/stdin). It is never taken from the command line or the
// environment, where process listings and logs would show it. flag names
// the option in errors.
func readSecret(flag, file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", flag, err)
	}
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimRight(line, "\r")
	if line == "" {
		return "", fmt.Errorf("%s is empty", flag)
	}
	return line, nil
}

func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o600)
}
