// Command mail-client-check signs in to a Hearth Mail server as mail
// programs do at setup, with one password, and checks every protocol a
// person's devices use: autoconfig, IMAP, SMTP submission (a message to
// the mailbox itself), Autodiscover, ActiveSync, JMAP, and Hearth's
// CalDAV and CardDAV (internal/mailclientcheck has the steps).
//
//	go run ./scripts/mail-client-check --address ada@example.org --password-file FILE [--dav https://hearth.example.org]
//
// Everything else is found from the address, as Thunderbird and phones
// find it. For a server reached at other names or ports than it
// announces (a throwaway one), --autoconfig, --autodiscover, --http and
// --connect point the check there. It exits 1 when any check failed.
// The password is read from a file so it never shows in the process list
// or the shell's history.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"hearth/internal/mailclientcheck"
)

func main() {
	var cfg mailclientcheck.Config
	var pwFile, autoconfig, connect string
	flag.StringVar(&cfg.Address, "address", "", "the mailbox's address (its sign-in name)")
	flag.StringVar(&pwFile, "password-file", "", "a file holding the password (a Hearth Mail app password)")
	flag.StringVar(&autoconfig, "autoconfig", "", "autoconfig URLs to try, comma-separated (default: Thunderbird's two for the domain)")
	flag.StringVar(&cfg.AutodiscoverURL, "autodiscover", "", "Autodiscover's JSON URL (default: https://autodiscover.<domain>/...)")
	flag.StringVar(&cfg.HTTPBase, "http", "", "scheme and host to use instead of the ones the server hands out")
	flag.StringVar(&cfg.JMAPURL, "jmap", "", "the JMAP session URL (default: /.well-known/jmap on ActiveSync's host)")
	flag.StringVar(&connect, "connect", "", "PORT=HOST:PORT[/starttls],... where to dial the ports autoconfig names (/starttls: a plain port with STARTTLS)")
	flag.StringVar(&cfg.DAVURL, "dav", "", "Hearth's address, for CalDAV and CardDAV (empty: skipped)")
	flag.BoolVar(&cfg.RequireBridge, "require-bridge", false, "fail when ActiveSync carries no calendars and contacts")
	flag.BoolVar(&cfg.Insecure, "insecure", false, "accept any TLS certificate (a throwaway server)")
	flag.DurationVar(&cfg.Wait, "wait", 30*time.Second, "how long the test message may take to arrive")
	flag.Parse()
	if cfg.Address == "" || pwFile == "" || !strings.Contains(cfg.Address, "@") {
		flag.Usage()
		os.Exit(2)
	}
	raw, err := os.ReadFile(pwFile)
	if err != nil {
		log.Fatal(err)
	}
	cfg.Password = strings.TrimSpace(string(raw))
	if autoconfig != "" {
		cfg.AutoconfigURLs = strings.Split(autoconfig, ",")
	}
	if connect != "" {
		cfg.Connect = map[string]string{}
		for _, pair := range strings.Split(connect, ",") {
			port, addr, ok := strings.Cut(pair, "=")
			if !ok {
				log.Fatalf("--connect %q: want PORT=HOST:PORT", pair)
			}
			cfg.Connect[port] = addr
		}
	}
	cfg.Logf = func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	report := mailclientcheck.Run(ctx, cfg)
	fmt.Print(report)
	if report.Failed() {
		os.Exit(1)
	}
}
