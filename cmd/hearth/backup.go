package main

import (
	"cmp"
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

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/app"
	"hearth/internal/auth"
	"hearth/internal/backup"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/kv"
	"hearth/internal/lookback"
)

const backupUsage = "usage: hearth backup run | mail | test | status | kit\n" +
	"       hearth backup restore-key --kit FILE [--place NAME] --identity FILE --out FILE [--run ID]\n" +
	"       hearth backup audit-anchors --kit FILE [--place NAME] [--run ID]\n" +
	"       hearth backup restore-server --kit FILE [--place NAME] [--run ID] [--vaultwarden-dir DIR] [--skip PART,...] [--look-back]\n" +
	"       hearth backup restore-mail --database-url-file FILE [--kit FILE] [--place NAME] [--run ID]\n" +
	"       hearth backup look-back-password --username NAME"

// backupCommand is the server's backup (internal/backup; docs/operations.md, "Backups"):
//
//	run             back up now, in this process (the page queues it instead)
//	mail            back up Hearth Mail's mail now, in this process
//	test            the restore test now, at the place whose turn it is
//	status          the settings, the places and how the last backup went at
//	                each, the next runs and the last ones (JSON)
//	kit             print the restore kit (JSON): every place the backup is
//	                at and its passwords; keep it offline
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
//	                restore-key put MASTER_KEY_FILE back. With --look-back
//	                the database is closed for good after it: a copy of
//	                that night to read, which sends nothing
//	                (docs/look-back.md)
//	restore-mail    a run of the mail's backup into Hearth Mail's empty
//	                database: its server started once and stopped, the
//	                file holding the address of the database's owner. Without
//	                --kit the backup is the one this server is set up with
//	look-back-password  a password that signs an administrator in to such
//	                a copy once
//
// A restore reads one place: --place names it when there are several.
func backupCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(backupUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "run", "mail", "test", "status", "kit":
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
		case "mail":
			out, err = a.Backup.RunMail(ctx, nil)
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
	case "restore-mail":
		return backupRestoreMail(ctx, args[1:])
	case "look-back-password":
		return lookBackPassword(ctx, args[1:])
	}
	return errors.New(backupUsage)
}

// placeFlag is what every command that restores takes.
func placeFlag(fl *flag.FlagSet) *string {
	return fl.String("place", "", "the name of the place to restore from (needed when there are several)")
}

// readKit is a place of a kit file.
func readKit(name, place string) (backup.KitPlace, error) {
	if name == "" {
		return backup.KitPlace{}, errors.New("--kit is required")
	}
	f, err := os.Open(name)
	if err != nil {
		return backup.KitPlace{}, err
	}
	defer f.Close()
	kit, err := backup.ReadKit(f)
	if err != nil {
		return backup.KitPlace{}, err
	}
	return kit.Place(place)
}

// backupAuditAnchors prints the audit anchors kept with a run.
func backupAuditAnchors(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("backup audit-anchors", flag.ContinueOnError)
	kitFile := fl.String("kit", "", "the restore kit (required)")
	place := placeFlag(fl)
	run := fl.String("run", "latest", "the backup run whose copy to read")
	restic := fl.String("restic", os.Getenv("BACKUP_RESTIC"), "the restic program")
	work := fl.String("work-dir", os.Getenv("BACKUP_WORK_DIR"), "a folder for restic's cache")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *restic == "" || *work == "" {
		return errors.New("--restic and --work-dir are required")
	}
	kit, err := readKit(*kitFile, *place)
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
	place := placeFlag(fl)
	run := fl.String("run", "latest", "the backup run whose copy to read")
	restic := fl.String("restic", os.Getenv("BACKUP_RESTIC"), "the restic program")
	work := fl.String("work-dir", os.Getenv("BACKUP_WORK_DIR"), "a folder for restic's cache")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *identity == "" || *out == "" || *restic == "" || *work == "" {
		return errors.New("--identity, --out, --restic and --work-dir are required")
	}
	kit, err := readKit(*kitFile, *place)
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
	place := placeFlag(fl)
	run := fl.String("run", "latest", "the backup run to restore")
	vw := fl.String("vaultwarden-dir", "", "Vaultwarden's data folder to restore into (empty or missing)")
	skip := fl.String("skip", "", "parts to leave out, comma-separated (valkey: people sign in again)")
	look := fl.Bool("look-back", false, "make a copy to look back at: nobody can change it, and it sends nothing")
	if err := fl.Parse(args); err != nil {
		return err
	}
	kit, err := readKit(*kitFile, *place)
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
	if *look {
		// Marked before anything is in it: a restore cut short here or
		// later never starts as a server that sends. Sign-in sessions are
		// left out, and so are the vaults: both are for a server that goes
		// on.
		if n, err := valkey.Do(ctx, valkey.B().Dbsize().Build()).AsInt64(); err != nil || n > 0 {
			return cmp.Or(err, errors.New("VALKEY_URL is in use: a copy needs a Valkey of its own, or its people would share sessions with the running server"))
		}
		if err := lookback.Begin(ctx, pool); err != nil {
			return err
		}
		skipped = append(skipped, "valkey", "vaultwarden")
	}
	to := backup.Destination{Pool: pool, Valkey: valkey, Dirs: dirs}
	rep, err := svc.RestoreServer(ctx, kit, *run, to, skipped, func(s string) { fmt.Fprintln(os.Stderr, s) })
	if err != nil {
		return err
	}
	if *look {
		if err := finishLookBack(ctx, cfg, pool, rep); err != nil {
			return err
		}
	} else if err := newEpochs(ctx, cfg); err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	if *look {
		fmt.Fprintln(os.Stderr, "restored run", rep.Run, "as a copy to look back at; start Hearth on it")
		return nil
	}
	fmt.Fprintln(os.Stderr, "restored run", rep.Run, "; every storage has a new sync epoch")
	return nil
}

// backupRestoreMail puts the mail back into Hearth Mail's database.
func backupRestoreMail(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("backup restore-mail", flag.ContinueOnError)
	urlFile := fl.String("database-url-file", "", "a file with the mail database's address, as its owner (required; /dev/stdin reads it from standard input)")
	kitFile := fl.String("kit", "", "the restore kit (default: the backup this server is set up with)")
	place := placeFlag(fl)
	run := fl.String("run", "latest", "the run to restore")
	restic := fl.String("restic", os.Getenv("BACKUP_RESTIC"), "the restic program")
	work := fl.String("work-dir", os.Getenv("BACKUP_WORK_DIR"), "a folder for restic's cache")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *urlFile == "" {
		return errors.New("--database-url-file is required")
	}
	address, err := os.ReadFile(*urlFile)
	if err != nil {
		return err
	}
	pc, err := pgxpool.ParseConfig(strings.TrimSpace(string(address)))
	if err != nil {
		return errors.New("--database-url-file: not a database address (postgres://user:password@host:5432/database)")
	}
	// One connection, so any other of the same role is the mail server's.
	pc.MaxConns = 1
	mail, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return err
	}
	defer mail.Close()
	var from backup.KitPlace
	var svc *backup.Service
	if *kitFile != "" {
		if *restic == "" || *work == "" {
			return errors.New("--restic and --work-dir are required")
		}
		if from, err = readKit(*kitFile, *place); err != nil {
			return err
		}
		svc = backup.New(backup.Deps{Config: config.Backup{Restic: *restic, WorkDir: *work, Threads: 2}})
	} else {
		a, err := openApp(ctx)
		if a != nil {
			defer a.Close()
		}
		if err != nil {
			return err
		}
		svc = a.Backup
		kit, err := svc.Kit(ctx)
		if err != nil {
			return err
		}
		if from, err = kit.Place(*place); err != nil {
			return err
		}
	}
	rep, err := svc.RestoreMail(ctx, from, *run, mail)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	fmt.Fprintln(os.Stderr, "restored the mail of run", rep.Run, "; start the mail server")
	return nil
}

// newEpochs: the restored database is behind what sync clients saw, so
// every storage gets a new epoch before anything is served.
func newEpochs(ctx context.Context, cfg *config.Config) error {
	a, err := app.Open(ctx, cfg)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	return a.Feed.NewEpoch(ctx)
}

// finishLookBack ends what the server was in the middle of that night (a
// file operation the backup caught between two steps), then closes the
// database for good. Nothing starts here that sends: opening Hearth runs
// no job, and it is opened with a copy's settings and no way out.
func finishLookBack(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, rep backup.ServerReport) error {
	a, err := app.OpenToCopy(ctx, cfg)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if err := a.Spaces.EnsureTeamSpaces(ctx); err != nil {
		return err
	}
	if err := lookback.Settle(ctx, pool); err != nil {
		return err
	}
	return lookback.Lock(ctx, pool, lookback.Copy{Run: rep.Run, Taken: rep.Taken})
}

// lookBackPassword prints a password that signs an administrator in to a
// copy for looking back, once.
func lookBackPassword(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("backup look-back-password", flag.ContinueOnError)
	username := fl.String("username", "", "an administrator's username (required)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *username == "" {
		return errors.New("--username is required")
	}
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	pw, err := a.Auth.OncePassword(ctx, *username)
	if err != nil {
		return err
	}
	fmt.Println(pw)
	fmt.Fprintf(os.Stderr, "sign in as %s with this password within %d minutes; it works once\n", *username, int(auth.OncePasswordTTL.Minutes()))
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
