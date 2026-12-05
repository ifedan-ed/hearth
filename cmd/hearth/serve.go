package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"hearth/internal/app"
	"hearth/internal/changes"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/httpapi"
	"hearth/internal/observe"
	"hearth/internal/scratch"
	"hearth/internal/stopping"
	"hearth/internal/web"
)

// serve runs Hearth until SIGTERM, as the role in HEARTH_ROLE
// (config.Role; docs/decisions.md, "Web and jobs apart"). What each role
// starts, and why there:
//
//	both  the machine's load reading (the lanes pause on it; Admin, Jobs
//	      shows it), the request and error tally, the metrics listener,
//	      the process's sample for Admin, System
//	web   the sync restore guard, team spaces, the web app and API, the
//	      live event stream's subscription, Copilot stops, the virus
//	      scanner's watch (its outage notice goes out once), Office's
//	      shared folder, every mailbox's push stream (it hears of a new
//	      account in this process at once), the internal listener Hearth
//	      Mail calls (INTERNAL_LISTEN; it answers from the same data the
//	      web app does, and is asked while mail is delivered)
//	jobs  the job runner: every lane and every timed job, the content
//	      index's backfill, the mail indexer; a health listener only
//
// Web runs no job at all, not even the urgent lanes (a manifest a device
// waits for, a picture someone looks at): each answers through the
// database and the event stream, never inside the request, so it costs
// web nothing to leave them to jobs, and a backlog can never take web's
// processors. Jobs are enqueued by both (Enqueue needs only the kinds
// registered, which app.Open does in every role).
func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// Large temporary files on SCRATCH_DIR, emptied first of what a
	// killed run left (internal/scratch); the folder is this process's.
	// What the sweep cannot remove is logged once the logger exists, and
	// the server starts anyway: a leftover costs disk, never correctness.
	swept, sweepErr := scratch.Sweep(cfg.ScratchDir)
	if err := scratch.Use(cfg.ScratchDir); err != nil {
		return err
	}
	a, err := app.Open(ctx, cfg)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if swept > 0 {
		a.Log.Info("scratch: leftovers of an earlier run removed", "entries", swept)
	}
	if sweepErr != nil {
		a.Log.Warn("scratch: leftovers not removed; serving anyway", "err", sweepErr)
	}
	role := cfg.Role
	var h http.Handler
	if role.Web() {
		if h, err = startWeb(ctx, a); err != nil {
			return err
		}
	} else {
		h = a.HealthHandler()
	}
	go a.Load.Watch(ctx, 5*time.Second)
	// This process's own figures for Administration, System, every 10 s
	// into Valkey (internal/sysinfo): the page is served by web and must
	// show jobs too, and neither can read the other's memory.
	go a.System.Run(ctx)
	// The job runner: on the stop it lets running jobs finish for a few
	// seconds, then stops and releases them to the next instance; serve
	// waits for that (jobsDone) before the process ends.
	jobsDone := make(chan struct{})
	if role.Jobs() {
		go func() {
			defer close(jobsDone)
			if err := a.Jobs.Run(ctx); err != nil {
				a.Log.Error("job runner stopped", "err", err)
			}
		}()
		// The content index's first pass (or catching up after a restart:
		// storages already read keep their cursor, so only what changed is
		// read). One job across instances; the work is in the index lane.
		if err := a.Content.Backfill(ctx); err != nil {
			a.Log.Warn("content index: the backfill was not queued", "err", err)
		}
	} else {
		close(jobsDone)
	}
	// Every mailbox's push stream, held here (internal/mailapp); its
	// changes reach the content index as jobs (internal/index/mailsrc).
	mailDone := make(chan struct{})
	if role.Web() {
		go func() {
			a.Mail.Run(ctx)
			close(mailDone)
		}()
	} else {
		close(mailDone)
	}
	// Request times, error lines and this instance's build, added to
	// Postgres every few minutes for the weekly summary (internal/stats);
	// a last flush when stopping.
	statsDone := make(chan struct{})
	go func() {
		a.Stats.Run(ctx)
		close(statsDone)
	}()
	// What people open, edit and share, written every few seconds for
	// the search's personal ranking (internal/signals); a last flush
	// when stopping.
	signalsDone := make(chan struct{})
	go func() {
		a.Signals.Run(ctx)
		close(signalsDone)
	}()
	// What the people an audit of reads covers open and download (O6,
	// internal/readaudit), written every few seconds; a last flush when
	// stopping.
	readsDone := make(chan struct{})
	go func() {
		a.ReadAudit.Run(ctx)
		close(readsDone)
	}()
	if cfg.MetricsListen != "" {
		go observe.MetricsServer(ctx, cfg.MetricsListen, a.Log)
	}
	srv := &http.Server{
		Addr: cfg.Listen, Handler: h,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute,
		// No WriteTimeout: the event stream stays open for hours. Requests
		// are bounded by their own contexts instead.
		ErrorLog: slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 2)
	go func() { errc <- srv.ListenAndServe() }()
	// Hearth Mail's channel on its own listener (internal/mailchannel):
	// never on the public one, so publishing Hearth cannot publish it.
	// Short timeouts: its requests are small questions on a private
	// network.
	var internal *http.Server
	if ch := a.MailChannelHandler(); ch != nil && role.Web() {
		internal = &http.Server{
			Addr: cfg.MailChannel.Listen, Handler: ch,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute,
			MaxHeaderBytes: 64 << 10,
			ErrorLog:       slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
		}
		go func() { errc <- internal.ListenAndServe() }()
		a.Log.Info("mail channel started", "listen", cfg.MailChannel.Listen)
	}
	a.Log.Info("hearth started", "role", string(role), "listen", cfg.Listen, "public", cfg.Origin(), "release", observe.Release())
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Drain: not ready any more, event streams end (browsers reconnect
	// elsewhere), then up to SHUTDOWN_SECONDS for requests in flight
	// (uploads, downloads) before closing what is left.
	a.Log.Info("hearth stopping", "grace", cfg.ShutdownGrace.String())
	a.Drain()
	shutdown, cancel := context.WithTimeout(context.Background(), cfg.ShutdownGrace)
	defer cancel()
	err = srv.Shutdown(shutdown)
	if internal != nil {
		// Its requests take milliseconds: the same grace is ample.
		if ierr := internal.Shutdown(shutdown); ierr != nil {
			_ = internal.Close()
		}
	}
	// Then the steps internal/stopping names, one after another, each up
	// to its bound (stopping.AfterGrace in all; the deployment's stop
	// timeout allows for it: stopping.Budget). The mail followers sign
	// out (they started on ctx's end, alongside the drain), running jobs
	// are released (their grace began with the stop), and the stats',
	// signals' and reads' last flushes.
	stopping.Wait(context.Background(), a.Log, role, stopping.Done{
		stopping.MailSignOut:  mailDone,
		stopping.JobsReleased: jobsDone,
		stopping.StatsFlush:   statsDone,
		stopping.SignalsFlush: signalsDone,
		stopping.ReadsFlush:   readsDone,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			a.Log.Warn("requests still running at the end of the grace period were cut")
			return srv.Close()
		}
		return err
	}
	a.Log.Info("hearth stopped cleanly")
	return nil
}

// startWeb starts what only a process serving people runs (see serve) and
// returns the whole HTTP surface.
func startWeb(ctx context.Context, a *app.App) (http.Handler, error) {
	// The sync feed's restore guard, before anything is served and every
	// 30 seconds after: a database that is not the one this server last
	// wrote gets new epochs (internal/changes, lineage.go). Web's alone:
	// the numbers it guards are the ones the sync API hands out.
	if _, err := a.Feed.CheckLineage(ctx); err != nil {
		return nil, fmt.Errorf("sync restore guard: %w", err)
	}
	lineage := time.NewTicker(changes.LineageEvery)
	context.AfterFunc(ctx, lineage.Stop)
	go a.Feed.RunLineage(ctx, lineage.C)
	// Teams made before Spaces existed get their spaces (once; a no-op after).
	if err := a.Spaces.EnsureTeamSpaces(ctx); err != nil {
		return nil, fmt.Errorf("spaces for existing teams: %w", err)
	}
	files := web.Built()
	if a.Config.WebDir != "" {
		files = os.DirFS(a.Config.WebDir)
	}
	h, err := a.Handler(files)
	if err != nil {
		return nil, err
	}
	go a.Hub.Run(ctx)
	// Stops of Copilot answers asked on other instances.
	go a.Copilot.Run(ctx)
	// Whether clamd answers: uploads stop waiting for it during a long
	// outage, and admins hear of the outage once (internal/scan). A jobs
	// process's checks only report to their own watch, which never
	// declares an outage, so the notice is not sent twice.
	if a.ScanWatch != nil {
		go a.ScanWatch.Run(ctx)
	}
	// Office: the theme files and fonts in the folder shared with the
	// engine, and the engine's discovery read before the first document.
	go func() {
		if err := a.Office.SyncShared(ctx); err != nil {
			a.Log.Warn("office: the shared folder could not be brought up to date", "err", err)
		}
		a.Office.Warm(ctx)
	}()
	return h, nil
}

func migrateOnly() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// `hearth migrate` is the step that runs before the servers start (the
	// Kubernetes migration Job): it needs the database only, not Valkey or
	// the file store, so it can run before those are up.
	ctx := context.Background()
	pool, err := db.Open(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	fmt.Println("migrations applied")
	return nil
}

func printOpenAPI() error {
	spec, err := httpapi.Spec()
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(spec, '\n'))
	return err
}

func healthcheck() error {
	addr := os.Getenv("LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: %s", resp.Status)
	}
	return nil
}
