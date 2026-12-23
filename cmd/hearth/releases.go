package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"hearth/internal/appreleases"
	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/db/store"
)

const releasesUsage = "usage: hearth releases link --app hearth|talk --platform ios|android [--build N] [--days 1 to 7]"

// releasesCommand is `hearth releases link`: an address to send to someone
// for one build in APP_RELEASES_DIR, good for a few days without a
// sign-in (internal/httpapi applink.go). Only whoever runs commands on the
// server can make one; it is printed once and kept nowhere,
// and the audit log says that it was made.
func releasesCommand(args []string) error {
	if len(args) == 0 || args[0] != "link" {
		return errors.New(releasesUsage)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	return releaseLink(cfg, args[1:], recordLink, os.Stdout)
}

// recordLink writes the link's making in the audit log.
func recordLink(r appreleases.Release, ends time.Time) error {
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	target, details := linkEntry(r, ends)
	return audit.Record(ctx, store.New(a.Pool), audit.Actor{Name: "from the server"}, audit.AppLinkMade, target, details)
}

// linkEntry is what the audit log keeps of a link: which build and until
// when, never the link.
func linkEntry(r appreleases.Release, ends time.Time) (audit.Target, map[string]any) {
	return audit.Target{Type: "app_build", Name: fmt.Sprintf("%s %s (%d)", appreleases.Title(r.App), r.Version, r.Build)},
		map[string]any{"app": r.App, "platform": r.Platform, "version": r.Version, "build": r.Build, "ends": ends.Format(time.RFC3339)}
}

// releaseLink makes the link and prints it once record has kept that it
// was made: a link nobody could trace is not handed out.
func releaseLink(cfg *config.Config, args []string, record func(appreleases.Release, time.Time) error, out io.Writer) error {
	fl := flag.NewFlagSet("releases link", flag.ContinueOnError)
	app := fl.String("app", "", "hearth or talk")
	platform := fl.String("platform", "", "ios or android")
	build := fl.Int("build", 0, "the build number (default: the newest)")
	days := fl.Int("days", 7, "how many days the link works, 1 to 7")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 0 || appreleases.Title(*app) == "" || (*platform != appreleases.IOS && *platform != appreleases.Android) || *build < 0 {
		return errors.New(releasesUsage)
	}
	if *days < 1 || *days > 7 {
		return errors.New("--days: 1 to 7")
	}
	if cfg.AppReleasesDir == "" {
		return errors.New("APP_RELEASES_DIR is not set: this server holds no builds")
	}
	if cfg.PublicURL == nil || cfg.PublicURL.Scheme != "https" {
		return errors.New("PUBLIC_URL must be an https address: the link is opened from outside")
	}
	r, err := appreleases.New(cfg.AppReleasesDir).Build(*app, *platform, *build)
	if errors.Is(err, appreleases.ErrNone) {
		return errors.New("no such build in APP_RELEASES_DIR's index.json")
	}
	if err != nil {
		return err
	}
	tokens, err := appreleases.NewTokens(cfg.MasterKey)
	if err != nil {
		return err
	}
	token, ends, err := tokens.Mint(r, time.Duration(*days)*24*time.Hour)
	if err != nil {
		return err
	}
	if err := record(r, ends); err != nil {
		return fmt.Errorf("the audit log could not be written, so no link was made: %w", err)
	}
	_, err = fmt.Fprintf(out, "%s %s (%d) for %s, until %s\n%s\n", appreleases.Title(r.App), r.Version, r.Build, r.Platform,
		ends.Format("2 January 2006 at 15:04 UTC"), cfg.Origin()+appreleases.LinkPath+token)
	return err
}
