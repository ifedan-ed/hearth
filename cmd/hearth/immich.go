package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"hearth/internal/app"
	"hearth/internal/fault"
	"hearth/internal/photoimport"
	"hearth/internal/photoimport/immich"
)

const immichUsage = `usage: hearth import immich --url URL --key-file FILE --user HEARTH_USER [--copy] [--albums] [--people]
           [--max-bytes N] [--dry-run] [--report FILE]
       hearth import immich nightly --url URL --key-file FILE --user HEARTH_USER [--albums] [--people]
       hearth import immich nightly --user HEARTH_USER --off
       hearth import immich nightly --list

Copies one Immich account's photos and videos into one Hearth account's
Photos. Immich is only read, never changed: the key must hold read
permissions only, and nothing made in Hearth goes back. With none of
--copy, --albums and --people it lists what could be copied.

  --url        Immich's address (https://photos.example.org)
  --key-file   a file holding an API key of that Immich account
               (/dev/stdin to give it on standard input); the key may
               hold only these permissions: asset.read, asset.download,
               asset.statistics, user.read, stack.read, partner.read,
               and album.read for --albums, person.read and face.read
               for --people
  --user       the Hearth account to copy into
  --copy       the photos and videos, with their dates, places,
               descriptions, ratings, favourites, archive, stacks and
               Live Photo pairs
  --albums     the albums (kept for Photos' albums)
  --people     the people and their faces (kept for Photos' people)
  --max-bytes N stop before N bytes (run again for the rest)
  --dry-run    say what would be copied, write nothing
  --report FILE also write the report as JSON to FILE

  nightly      repeat the import (--copy, and --albums and --people as
               given) every night for HEARTH_USER, from the next night
               on; --off stops it, --list shows what is set up`

// immichFlags are the options both forms share.
type immichFlags struct {
	base, keyFile, user string
	albums, people      bool
}

func (f *immichFlags) add(fl *flag.FlagSet) {
	fl.StringVar(&f.base, "url", "", "")
	fl.StringVar(&f.keyFile, "key-file", "", "")
	fl.StringVar(&f.user, "user", "", "")
	fl.BoolVar(&f.albums, "albums", false, "")
	fl.BoolVar(&f.people, "people", false, "")
}

// importImmich is `hearth import immich` (internal/photoimport).
func importImmich(args []string) error {
	if len(args) > 0 && args[0] == "nightly" {
		return immichNightly(args[1:])
	}
	fl := flag.NewFlagSet("import immich", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprintln(fl.Output(), immichUsage) }
	var f immichFlags
	f.add(fl)
	var opt photoimport.Options
	fl.BoolVar(&opt.Copy, "copy", false, "")
	fl.Int64Var(&opt.MaxBytes, "max-bytes", 0, "")
	fl.BoolVar(&opt.DryRun, "dry-run", false, "")
	reportFile := fl.String("report", "", "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	opt.Albums, opt.People = f.albums, f.people
	switch {
	case fl.NArg() > 0:
		return fmt.Errorf("unexpected %q\n%s", fl.Arg(0), immichUsage)
	case f.base == "" || f.keyFile == "" || f.user == "":
		return errors.New("--url, --key-file and --user are all needed\n" + immichUsage)
	case opt.MaxBytes < 0:
		return errors.New("--max-bytes: a number of bytes")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	src, a, acct, _, err := openImmich(ctx, f)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	rep, runErr := a.PhotoImporter.Run(ctx, src, acct, opt)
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

// openImmich checks the key with Immich (read only, the version tested)
// and finds the Hearth account. The key is read from its file and goes
// nowhere but Immich's x-api-key header (and, for the nightly, sealed
// into the database).
func openImmich(ctx context.Context, f immichFlags) (*immich.Source, *app.App, photoimport.Account, string, error) {
	key, err := readSecret("--key-file", f.keyFile)
	if err != nil {
		return nil, nil, photoimport.Account{}, "", err
	}
	c, err := immich.NewClient(f.base, key, nil)
	if err != nil {
		return nil, nil, photoimport.Account{}, "", err
	}
	src, v, err := immich.Open(ctx, c, immich.Needs{Albums: f.albums, People: f.people})
	if err != nil {
		return nil, nil, photoimport.Account{}, "", err
	}
	fmt.Fprintf(os.Stderr, "Immich %s: the key reads only.\n", v)
	a, err := openApp(ctx)
	if err != nil {
		return nil, a, photoimport.Account{}, "", err
	}
	if a.PhotoImporter == nil {
		return nil, a, photoimport.Account{}, "", errors.New("Photos is off on this server (PHOTOS=off)")
	}
	acct, err := photoAccount(ctx, a, f.user)
	return src, a, acct, key, err
}

func photoAccount(ctx context.Context, a *app.App, name string) (photoimport.Account, error) {
	u, err := a.Users.ByUsername(ctx, name)
	if f, ok := fault.As(err); ok && f.Status == 404 {
		return photoimport.Account{}, fmt.Errorf("no Hearth account %q", name)
	}
	if err != nil {
		return photoimport.Account{}, err
	}
	if u.Kind == "guest" || u.Disabled {
		return photoimport.Account{}, fmt.Errorf("%s is a guest or disabled account", u.Username)
	}
	return photoimport.Account{ID: u.ID, Username: u.Username}, nil
}

// immichNightly sets up, stops or lists the nightly import.
func immichNightly(args []string) error {
	fl := flag.NewFlagSet("import immich nightly", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprintln(fl.Output(), immichUsage) }
	var f immichFlags
	f.add(fl)
	off := fl.Bool("off", false, "")
	list := fl.Bool("list", false, "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	ctx := context.Background()
	switch {
	case fl.NArg() > 0:
		return fmt.Errorf("unexpected %q\n%s", fl.Arg(0), immichUsage)
	case *list:
		return nightlyList(ctx)
	case *off:
		if f.user == "" {
			return errors.New("--off needs --user")
		}
		return nightlyOff(ctx, f.user)
	case f.base == "" || f.keyFile == "" || f.user == "":
		return errors.New("--url, --key-file and --user are all needed\n" + immichUsage)
	}
	// The key is checked now, so a wrong one is said here and not found
	// at night.
	_, a, acct, key, err := openImmich(ctx, f)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if err := a.PhotoNightly.Save(ctx, acct.ID, f.base, key, f.albums, f.people); err != nil {
		return err
	}
	fmt.Printf("Every night from now on: Immich %s into %s (photos and videos%s%s).\n", f.base, acct.Username,
		map[bool]string{true: ", albums"}[f.albums], map[bool]string{true: ", people"}[f.people])
	return nil
}

func nightlyOff(ctx context.Context, user string) error {
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if a.PhotoNightly == nil {
		return errors.New("Photos is off on this server (PHOTOS=off)")
	}
	acct, err := photoAccount(ctx, a, user)
	if err != nil {
		return err
	}
	ok, err := a.PhotoNightly.Remove(ctx, acct.ID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no nightly import was set up for %s", user)
	}
	fmt.Printf("The nightly import for %s is off.\n", user)
	return nil
}

func nightlyList(ctx context.Context) error {
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if a.PhotoNightly == nil {
		return errors.New("Photos is off on this server (PHOTOS=off)")
	}
	ss, err := a.PhotoNightly.List(ctx)
	if err != nil {
		return err
	}
	if len(ss) == 0 {
		fmt.Println("No nightly import is set up.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ACCOUNT\tIMMICH\tALBUMS\tPEOPLE\tLAST START\tLAST END\tLAST ERROR")
	at := func(t *time.Time) string {
		if t == nil {
			return "-"
		}
		return t.Local().Format("2006-01-02 15:04")
	}
	for _, s := range ss {
		fmt.Fprintf(w, "%s\t%s\t%v\t%v\t%s\t%s\t%s\n", s.Username, s.URL, s.Albums, s.People, at(s.LastStarted), at(s.LastFinished), s.LastError)
	}
	return w.Flush()
}
