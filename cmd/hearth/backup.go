package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"hearth/internal/app"
	"hearth/internal/backup"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/kv"
)

const backupUsage = "usage: hearth backup run | test | status | kit\n" +
	"       hearth backup restore-key --kit FILE --identity FILE --out FILE [--run ID]\n" +
	"       hearth backup audit-anchors --kit FILE [--run ID]\n" +
	"       hearth backup restore-server --kit FILE [--run ID] [--vaultwarden-dir DIR] [--skip PART,...]"

// backupCommand is the server's backup (internal/backup; docs/operations.md, "Backups"):
//
//	run             back up now, in this process (the page queues it instead)
//	test            the restore test now
//	status          the settings, the next runs and the last ones (JSON)
//	kit             print the restore kit (JSON): where the backup is and its
//	                passwords; keep it offline
//	restore-key     the master key back from its copy, opened with the age
//	                identity that matches the key copy's recipient; needs no
//	                database or settings, only BACKUP_RESTIC and
//	                BACKUP_WORK_DIR (or --restic, --work-dir)
//	audit-anchors   the audit log's day anchors copied with a run (JSON),
//	                to compare with the database's (hearth audit verify);
//	                needs only the kit, as restore-key
//	restore-server  a whole run into this server's empty database, empty
//	                file store, Valkey and Vaultwarden's folder, then new
//	                sync epochs; run with the server stopped, after
//	                restore-key put MASTER_KEY_FILE back
func backupCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(backupUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "run", "test", "status", "kit":
		a, err := openApp(ctx)
		if a != nil {
			defer a.Close()
		}
		if err != nil {
			return err
		}
		var out any
		switch args[0] {
		case "run":
			out, err = a.Backup.Run(ctx, nil)
		case "test":
			out, err = a.Backup.Test(ctx, nil)
		case "status":
			out, err = a.Backup.Status(ctx)
		case "kit":
			out, err = a.Backup.Kit(ctx)
		}
		if out != nil {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(out)
		}
		return err
	case "restore-key":
		return backupRestoreKey(ctx, args[1:])
	case "audit-anchors":
		return backupAuditAnchors(ctx, args[1:])
	case "restore-server":
		return backupRestoreServer(ctx, args[1:])
	}
	return errors.New(backupUsage)
}

func readKit(name string) (backup.RestoreKit, error) {
	if name == "" {
		return backup.RestoreKit{}, errors.New("--kit is required")
	}
	f, err := os.Open(name)
	if err != nil {
		return backup.RestoreKit{}, err
	}
	defer f.Close()
	return backup.ReadKit(f)
}

// backupAuditAnchors prints the audit anchors kept with a run.
func backupAuditAnchors(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("backup audit-anchors", flag.ContinueOnError)
	kitFile := fl.String("kit", "", "the restore kit (required)")
	run := fl.String("run", "latest", "the backup run whose copy to read")
	restic := fl.String("restic", os.Getenv("BACKUP_RESTIC"), "the restic program")
	work := fl.String("work-dir", os.Getenv("BACKUP_WORK_DIR"), "a folder for restic's cache")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *restic == "" || *work == "" {
		return errors.New("--restic and --work-dir are required")
	}
	kit, err := readKit(*kitFile)
	if err != nil {
		return err
	}
	svc := backup.New(backup.Deps{Config: config.Backup{Restic: *restic, WorkDir: *work, Threads: 2}})
	anchors, err := svc.RestoreAnchors(ctx, kit, *run)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(anchors)
}

func backupRestoreKey(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("backup restore-key", flag.ContinueOnError)
	kitFile := fl.String("kit", "", "the restore kit (required)")
	identity := fl.String("identity", "", "the age identity file whose public key the copy was made for (required)")
	out := fl.String("out", "", "where to write the master key; must not exist (required)")
	run := fl.String("run", "latest", "the backup run whose copy to read")
	restic := fl.String("restic", os.Getenv("BACKUP_RESTIC"), "the restic program")
	work := fl.String("work-dir", os.Getenv("BACKUP_WORK_DIR"), "a folder for restic's cache")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *identity == "" || *out == "" || *restic == "" || *work == "" {
		return errors.New("--identity, --out, --restic and --work-dir are required")
	}
	kit, err := readKit(*kitFile)
	if err != nil {
		return err
	}
	id, err := os.Open(*identity)
	if err != nil {
		return err
	}
	defer id.Close()
	svc := backup.New(backup.Deps{Config: config.Backup{Restic: *restic, WorkDir: *work, Threads: 2}})
	key, err := svc.RestoreKey(ctx, kit, *run, id)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "the master key is in", *out)
	return nil
}

func backupRestoreServer(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("backup restore-server", flag.ContinueOnError)
	kitFile := fl.String("kit", "", "the restore kit (required)")
	run := fl.String("run", "latest", "the backup run to restore")
	vw := fl.String("vaultwarden-dir", "", "Vaultwarden's data folder to restore into (empty or missing)")
	skip := fl.String("skip", "", "parts to leave out, comma-separated (valkey: people sign in again)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	kit, err := readKit(*kitFile)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Storage.Kind != "local" {
		return errors.New("restore-server restores the file store into STORAGE_DIR: STORAGE=local only")
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, 4)
	if err != nil {
		return err
	}
	defer pool.Close()
	valkey, err := kv.Open(ctx, cfg.ValkeyURL)
	if err != nil {
		return err
	}
	defer valkey.Close()
	svc := backup.New(backup.Deps{Config: cfg.Backup})
	app.DeclareBackupParts(svc, cfg, nil, nil)
	var skipped []string
	if *skip != "" {
		skipped = strings.Split(*skip, ",")
	}
	dirs := map[string]string{"files": cfg.Storage.Dir, "vaultwarden": *vw}
	// The sync restore guard's folder is never restored and never written
	// by a restore: a database from a backup must no longer match it, so
	// the guard starts new epochs and no device trusts ids from before
	// (docs/sync-api.md 6.8). A folder the restore writes into must not
	// hold it.
	if err := lineageApart(cfg.Files.SyncLineageDir, dirs); err != nil {
		return err
	}
	to := backup.Destination{Pool: pool, Valkey: valkey, Dirs: dirs}
	rep, err := svc.RestoreServer(ctx, kit, *run, to, skipped, func(s string) { fmt.Fprintln(os.Stderr, s) })
	if err != nil {
		return err
	}
	// The restored database is behind what sync clients saw: every
	// storage gets a new epoch before anything is served.
	a, err := app.Open(ctx, cfg)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if err := a.Feed.NewEpoch(ctx); err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	fmt.Fprintln(os.Stderr, "restored run", rep.Run, "; every storage has a new sync epoch")
	return nil
}

// lineageApart refuses a restore whose destination folders hold the sync
// restore guard's folder (SYNC_LINEAGE_DIR): restoring into them could
// bring an old lineage back, and with it the trust in ids from before
// the backup that the guard exists to end.
func lineageApart(lineage string, dirs map[string]string) error {
	if lineage == "" {
		return nil
	}
	l, err := filepath.Abs(lineage)
	if err != nil {
		return err
	}
	for part, d := range dirs {
		if d == "" {
			continue
		}
		a, err := filepath.Abs(d)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(a, l); err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
			return fmt.Errorf("SYNC_LINEAGE_DIR (%s) is inside the %s folder the restore writes into (%s): keep it apart, a restore never brings it back", lineage, part, d)
		}
	}
	return nil
}
