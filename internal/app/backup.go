package app

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/backup"
	"hearth/internal/backup/personal"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/observe"
	"hearth/internal/secretbox"
)

// openBackup makes the server's backup service with every part this
// deploy has (internal/backup).
func (a *App) openBackup(box *secretbox.Box) error {
	cfg := a.Config
	mail, err := openMailDatabase(cfg)
	if err != nil {
		return err
	}
	if mail != nil {
		a.cleanup = append(a.cleanup, mail.Close)
	}
	a.Backup = backup.New(backup.Deps{Pool: a.Pool, Box: box, Keyring: a.Keyring, Files: a.Files, Jobs: a.Jobs, Notes: a.notes,
		PIM: a.PIM, Log: a.Log, Config: cfg.Backup, MasterKey: cfg.MasterKey, DatabaseURL: cfg.DatabaseURL, Zone: cfg.Jobs.TimeZone,
		Release: observe.Release(), MailPool: mail, MailHere: cfg.Mailboxes.ProvisionURL != "",
		Admins: func(ctx context.Context) ([]int64, error) { return store.New(a.Pool).ActiveAdminIDs(ctx) },
		Mailer: a.Mailer, Origin: cfg.Origin(),
		AdminEmails: func(ctx context.Context) ([]string, error) { return store.New(a.Pool).DigestAdminEmails(ctx) }})
	DeclareBackupParts(a.Backup, cfg, a.Pool, a.KV)
	a.Backup.Register()
	// Personal backups: each person's copies to their own storage; their
	// cloud drives connect through external storage's consent flow.
	a.PersonalBackup = personal.New(personal.Deps{Pool: a.Pool, Box: box, Files: a.Files, Jobs: a.Jobs, Notes: a.notes, Log: a.Log,
		Zone: cfg.Jobs.TimeZone, AllowPrivate: cfg.Files.OwnStorageAllowPrivate})
	a.PersonalBackup.Register()
	a.Mounts.AddOAuthOwner(personalOAuth, a.PersonalBackup)
	return nil
}

// openMailDatabase is the pool that reads Hearth Mail's database for its
// backup (BACKUP_MAIL_DATABASE_URL_FILE); nil without one. Nothing is
// dialled until a backup runs: a mail server that is down keeps no Hearth
// from starting. One connection: one dump at a time.
func openMailDatabase(cfg *config.Config) (*pgxpool.Pool, error) {
	if cfg.Backup.MailDatabaseURL == "" {
		return nil, nil
	}
	pc, err := pgxpool.ParseConfig(cfg.Backup.MailDatabaseURL)
	if err != nil {
		return nil, errors.New("BACKUP_MAIL_DATABASE_URL_FILE: not a database address")
	}
	pc.MaxConns, pc.MinConns = 1, 0
	pc.MaxConnIdleTime = time.Minute
	return pgxpool.NewWithConfig(context.Background(), pc)
}

// personalOAuth names personal backups in the consent flow's state.
const personalOAuth = "personal-backup"

// DeclareBackupParts adds what a backup of this deploy holds, in the order
// it is taken (the database first). Each module with state outside the
// database and the file store has its line here; the restore command
// declares the same parts to know how to put each back.
func DeclareBackupParts(b *backup.Service, cfg *config.Config, pool *pgxpool.Pool, kv valkey.Client) {
	b.Add(backup.DatabasePart(pool, []string{
		"Accounts, groups and teams", "Sharing and public links", "Calendars, contacts and tasks",
		"Notes, Deck and References", "Mail settings", "Office settings", "Theming and the sign-in page",
		"Signing records", "The audit log", "The search index",
	}))
	b.Add(backup.ValkeyPart(kv, []string{"Sign-in sessions"}))
	if dir := cfg.Backup.VaultwardenDir; dir != "" {
		b.Add(backup.CopiedFolderPart("vaultwarden", "Passwords", dir, []string{"tmp", "icon_cache"},
			filepath.Join(cfg.Backup.WorkDir, "stage"), []string{"Every vault, its keys and attachments"}))
	} else if cfg.Passwords.Enabled() {
		b.AddOmission(backup.Omission{Title: "Passwords", Text: "Not in the backup: BACKUP_VAULTWARDEN_DIR is not set"})
	}
	if cfg.Storage.Kind == "local" {
		b.Add(backup.FolderPart("files", "Files", cfg.Storage.Dir, files.BackupExclude, files.BackupExcludeNames, []string{
			"People's files, versions and trash", "Spaces' libraries", "Office fonts",
		}))
	} else {
		b.AddOmission(backup.Omission{Title: "Files", Text: "On S3: kept by the bucket's own replication and versioning"})
	}
	b.AddOmission(backup.Omission{Title: "Thumbnails", Text: "Made again when seen"})
	if cfg.Qdrant.Enabled() {
		b.AddOmission(backup.Omission{Title: "Search by meaning", Text: "Vectors made again from the files and mail"})
	}
}
