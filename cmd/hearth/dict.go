package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/dict"
)

const dictUsage = `usage: hearth dict import SOURCE [--version V] (FILE | -)
       hearth dict show

import  replaces one dictionary of Look up (internal/dict) with a file
        as published, gzipped or not; - reads it from stdin (docker exec
        -i hearth /hearth dict import wordnet - < english-wordnet-2025.xml.gz).
        SOURCE is one of:
          wordnet        Open English WordNet, WN-LMF XML (its version is
                         read from the file)
          wiktionary-en  kaikki.org's English extract: translations into
                         Spanish and French, English forms
          wiktionary-es  kaikki.org's Spanish extract: Spanish to English
          wiktionary-fr  kaikki.org's French extract: French to English
        --version names a Wiktionary extract's edition (its date): the
        files carry none. Readers keep the old dictionary until the new
        one is whole.
show    lists the dictionaries imported, their editions and SHA-256`

// dictCommand imports Look up's dictionaries or lists them. It needs the
// database only (migrated: `hearth migrate` or a server's start), not the
// rest of the app.
func dictCommand(args []string) error {
	if len(args) == 0 || (args[0] != "import" && args[0] != "show") {
		return errors.New(dictUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	d := dict.New(pool)
	if args[0] == "show" {
		srcs, err := d.Sources(ctx)
		if err != nil {
			return err
		}
		if len(srcs) == 0 {
			fmt.Println("no dictionaries imported")
		}
		for _, s := range srcs {
			fmt.Printf("%-14s %-12s %9d entries  %s  sha256 %s\n", s.Source, s.Version, s.Entries, s.ImportedAt.Format(time.DateTime), s.SHA256)
		}
		return nil
	}
	if len(args) < 2 {
		return errors.New(dictUsage)
	}
	fl := flag.NewFlagSet("dict import", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprintln(fl.Output(), dictUsage) }
	version := fl.String("version", "", "")
	if err := fl.Parse(args[2:]); err != nil {
		return err
	}
	if fl.NArg() != 1 {
		return errors.New(dictUsage)
	}
	var in io.Reader = os.Stdin
	if name := fl.Arg(0); name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	start := time.Now()
	st, err := d.Import(ctx, args[1], *version, in)
	if err != nil {
		return err
	}
	fmt.Printf("%s %s: %d senses, %d translations, %d forms in %s (sha256 %s)\n", st.Source, st.Version, st.Senses, st.Translations, st.Forms,
		time.Since(start).Round(time.Second), st.SHA256)
	return nil
}
