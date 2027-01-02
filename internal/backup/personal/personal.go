// Package personal is personal backups (Settings, Backups): each person
// copies all of their files, or folders they choose, to storage of their
// own (S3 and compatible such as Backblaze B2, Scaleway or MinIO; WebDAV;
// another Hearth or compatible server; SFTP; Google Drive; OneDrive), for their own peace of mind.
//
// The copies are plain files the person browses at their target, laid
// out as in Hearth; there is no restore through Hearth. With an age public
// key given, every file is written as a standard <name>.age file encrypted
// to it: Hearth holds nothing that can open them (the age tool does).
//
// It runs gently (AGENTS.md, "Background work"): one backup at a time
// across every instance (a lane of width one), however many people have
// one, as backlog that waits while the server is busy, inside the
// admins' hours (01:00-07:00 by default) unless the person asks for a run
// now, at the admins' bandwidth. The backups waiting are served in the
// order they became due, and they take turns: a run that has gone on for
// ten minutes while others wait gives its place to the next and goes on
// when its turn comes again, so nobody's large first copy holds up the
// others' nightly ones.
// Each run copies only what changed since the last (each file's etag is
// kept per backup, by file id, so a rename is a new path and a changed
// file a new copy), and records every file as it is written, so a run
// stopped by a deploy or the end of the hours goes on from there next
// time. Files are read as committed (files.OpenEntry, no lock), so
// nobody editing is ever held up.
//
// Only the person's own files are copied: every folder chosen must be in
// their own files, never a share, a space's library or external storage, and
// folders encrypted end to end are left out (the server cannot read them).
// The target's secrets are sealed with the master key, bound to the row.
package personal

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
	"hearth/internal/secretbox"
	"hearth/internal/storage"
	"hearth/internal/storage/external"
)

// Deps is what personal backups run with.
type Deps struct {
	Pool  *pgxpool.Pool
	Box   *secretbox.Box
	Files *files.Service
	Jobs  *jobs.Runner
	Notes *notifications.Service
	Log   *slog.Logger
	// Zone is the admins' hours' zone (JOBS_TIME_ZONE).
	Zone *time.Location
	// AllowPrivate (EXTERNAL_OWN_ALLOW_PRIVATE, tests on one machine)
	// lets targets be on private addresses; otherwise a target is
	// reached on the open internet only (external.OwnDialer), as a
	// person's own mount is.
	AllowPrivate bool
	// Open builds a target's backend (external.Open; tests may wrap it).
	Open func(ctx context.Context, cfg external.Config, save func(name, value string) error) (storage.Backend, error)
	// Now is the clock (tests set it).
	Now func() time.Time
	// Turn is how long a run goes on while others wait (turn, 10
	// minutes; tests set less).
	Turn time.Duration
}

// Service is personal backups.
type Service struct {
	d Deps
	// limit is the admins' bandwidth as one bucket for every run of this
	// process (limiter, run.go). One run at a time, so it is the server's.
	limitMu sync.Mutex
	limit   *rate.Limiter
}

// New makes the service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Turn <= 0 {
		d.Turn = turn
	}
	if d.Zone == nil {
		d.Zone = time.UTC
	}
	if d.Open == nil {
		d.Open = func(ctx context.Context, cfg external.Config, save func(name, value string) error) (storage.Backend, error) {
			return external.Open(ctx, cfg, external.Options{SaveSecret: save, Dialer: external.OwnDialer(d.AllowPrivate)})
		}
	}
	return &Service{d: d}
}

// The kinds a person may back up to: storage that is theirs elsewhere.
// Not a folder on the server (that is the server's, not theirs), not SMB
// or FTP (not reachable from outside a network, or unencrypted).
var allowedKinds = []string{"s3", "webdav", external.KindFileServer, "sftp", "gdrive", "onedrive"}

// Kinds lists the kinds with their fields (the read-only switch, which
// means nothing for a backup, left out).
func Kinds() []external.Kind {
	var out []external.Kind
	for _, k := range external.Kinds() {
		for _, a := range allowedKinds {
			if k.Name != a {
				continue
			}
			params := make([]external.Param, 0, len(k.Params))
			for _, p := range k.Params {
				if p.Name != "read_only" {
					params = append(params, p)
				}
			}
			k.Params = params
			out = append(out, k)
		}
	}
	return out
}

func allowed(kind string) bool {
	for _, a := range allowedKinds {
		if a == kind {
			return true
		}
	}
	return false
}

// PersonalBackup is one of a person's backups as their page shows it.
type PersonalBackup struct {
	ID           int64             `json:"id"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	Params       map[string]string `json:"params"`
	Secrets      []string          `json:"secrets"`
	Folders      []string          `json:"folders"`
	AgeRecipient string            `json:"ageRecipient"`
	Mirror       bool              `json:"mirror"`
	Enabled      bool              `json:"enabled"`
	LastStarted  *time.Time        `json:"lastStarted,omitempty"`
	LastFinished *time.Time        `json:"lastFinished,omitempty"`
	LastOK       *time.Time        `json:"lastOk,omitempty"`
	LastError    string            `json:"lastError,omitempty"`
	LastReport   json.RawMessage   `json:"lastReport"`
	Failures     int               `json:"failures"`
}

// PersonalBackupInput is what a person sends. Secrets left out keep their value.
type PersonalBackupInput struct {
	Name         string            `json:"name" minLength:"1" maxLength:"64"`
	Kind         string            `json:"kind" maxLength:"32"`
	Params       map[string]string `json:"params"`
	Secret       map[string]string `json:"secret,omitempty"`
	Folders      []string          `json:"folders" maxItems:"100"`
	AgeRecipient string            `json:"ageRecipient" maxLength:"100"`
	Mirror       bool              `json:"mirror"`
	Enabled      bool              `json:"enabled"`
}

func secretContext(id int64) string { return "personal-backup:" + strconv.FormatInt(id, 10) }

func (s *Service) secrets(id int64, sealed []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(sealed) == 0 {
		return out, nil
	}
	raw, err := s.d.Box.Open(sealed, secretContext(id))
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (s *Service) seal(id int64, sec map[string]string) ([]byte, error) {
	raw, _ := json.Marshal(sec)
	return s.d.Box.Seal(raw, secretContext(id))
}

func toBackup(r store.PersonalBackup, secretNames []string) PersonalBackup {
	params := paramsOf(r)
	if secretNames == nil {
		secretNames = []string{}
	}
	return PersonalBackup{ID: r.ID, Name: r.Name, Kind: r.Kind, Params: params, Secrets: secretNames, Folders: r.Folders,
		AgeRecipient: r.AgeRecipient, Mirror: r.Mirror, Enabled: r.Enabled, LastStarted: r.LastStarted, LastFinished: r.LastFinished,
		LastOK: r.LastOk, LastError: r.LastError, LastReport: r.LastReport, Failures: int(r.Failures)}
}

// List gives the person's backups.
func (s *Service) List(ctx context.Context, userID int64) ([]PersonalBackup, error) {
	rows, err := store.New(s.d.Pool).PersonalBackups(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]PersonalBackup, 0, len(rows))
	for _, r := range rows {
		sec, err := s.secrets(r.ID, r.SecretSealed)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(sec))
		for k := range sec {
			names = append(names, k)
		}
		out = append(out, toBackup(r, names))
	}
	return out, nil
}

// own loads a backup that is the person's (ErrNotFound otherwise: one
// person never learns of another's).
func (s *Service) own(ctx context.Context, userID, id int64) (store.PersonalBackup, error) {
	r, err := store.New(s.d.Pool).PersonalBackup(ctx, id)
	if db.NotFound(err) || (err == nil && r.UserID != userID) {
		return r, files.ErrNotFound
	}
	return r, err
}

// checkFolders cleans the folders chosen and refuses any that is not in
// the person's own files, or is encrypted end to end.
func (s *Service) checkFolders(ctx context.Context, u files.User, folders []string) ([]string, error) {
	out := make([]string, 0, len(folders))
	seen := map[string]bool{}
	for _, f := range folders {
		f = "/" + strings.Trim(strings.TrimSpace(f), "/")
		if seen[f] {
			continue
		}
		seen[f] = true
		n, err := s.d.Files.Stat(ctx, u, f)
		if err != nil || !n.IsDir {
			return nil, fault.Invalid("invalid_folder", f+": no such folder")
		}
		key, inner, _, err := s.d.Files.Where(ctx, u, f)
		if err != nil {
			return nil, fault.Invalid("invalid_folder", f+": no such folder")
		}
		if key != homeKey(u.ID) {
			return nil, fault.Invalid("not_own_files", f+": only your own files can be backed up here")
		}
		if s.d.Files.InEndToEnd(ctx, key, inner) {
			return nil, fault.Invalid("end_to_end", f+": encrypted end to end")
		}
		out = append(out, f)
	}
	return out, nil
}

func homeKey(id int64) string { return "home:" + strconv.FormatInt(id, 10) }

// Save creates (id 0) or changes one of the person's backups. A change of
// the target or of the encryption starts the copy again from nothing
// (what is at the old target, or written without the key, is not this
// backup's any more).
func (s *Service) Save(ctx context.Context, u files.User, id int64, in PersonalBackupInput) (PersonalBackup, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.AgeRecipient = strings.TrimSpace(in.AgeRecipient)
	if in.Name == "" {
		return PersonalBackup{}, fault.Invalid("invalid_name", "A name is required")
	}
	if !allowed(in.Kind) {
		return PersonalBackup{}, fault.Invalid("invalid_kind", "Not a kind of storage personal backups go to")
	}
	if in.AgeRecipient != "" {
		if _, err := age.ParseX25519Recipient(in.AgeRecipient); err != nil {
			return PersonalBackup{}, fault.Invalid("invalid_recipient", "Not an age public key (age1...)")
		}
	}
	folders, err := s.checkFolders(ctx, u, in.Folders)
	if err != nil {
		return PersonalBackup{}, err
	}
	params := map[string]string{}
	for k, v := range in.Params {
		if v = strings.TrimSpace(v); v != "" {
			params[k] = v
		}
	}
	raw, _ := json.Marshal(params)
	sec := map[string]string{}
	var row store.PersonalBackup
	// One step with the row held: a run that is going on sees all of the
	// change or none of it (copier.record), and a token it stores
	// meanwhile is not lost.
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var old store.PersonalBackup
		if id != 0 {
			old, err = q.PersonalBackupForUpdate(ctx, id)
			if db.NotFound(err) || (err == nil && old.UserID != u.ID) {
				return files.ErrNotFound
			}
			if err != nil {
				return err
			}
			if old.Kind != in.Kind {
				return fault.Invalid("kind_fixed", "The kind of a backup cannot change; add a new one")
			}
			if sec, err = s.secrets(old.ID, old.SecretSealed); err != nil {
				return err
			}
		}
		for k, v := range in.Secret {
			if v != "" {
				sec[k] = v
			}
		}
		cfg := external.Config{Kind: in.Kind, Params: params, Secret: sec}
		if err := cfg.Validate(external.Options{}); err != nil {
			return fault.Invalid("invalid_target", err.Error())
		}
		if id == 0 {
			row, err = q.CreatePersonalBackup(ctx, store.CreatePersonalBackupParams{UserID: u.ID, Name: in.Name, Kind: in.Kind, Params: raw,
				Folders: folders, AgeRecipient: in.AgeRecipient, Mirror: in.Mirror, Enabled: in.Enabled})
		} else {
			row, err = q.UpdatePersonalBackup(ctx, store.UpdatePersonalBackupParams{ID: id, UserID: u.ID, Name: in.Name, Params: raw,
				Folders: folders, AgeRecipient: in.AgeRecipient, Mirror: in.Mirror, Enabled: in.Enabled})
		}
		if err != nil {
			return err
		}
		if row.SecretSealed, err = s.seal(row.ID, sec); err != nil {
			return err
		}
		if err := q.SetPersonalBackupSecret(ctx, store.SetPersonalBackupSecretParams{ID: row.ID, SecretSealed: row.SecretSealed}); err != nil {
			return err
		}
		if id == 0 {
			return nil
		}
		same, err := s.sameCopy(old, row)
		if err != nil || same {
			return err
		}
		return q.ForgetPersonalBackupFiles(ctx, id)
	})
	if err != nil {
		return PersonalBackup{}, err
	}
	names := make([]string, 0, len(sec))
	for k := range sec {
		names = append(names, k)
	}
	return toBackup(row, names), nil
}

// sameCopy says whether what was copied for one state of a backup is the
// copy for another: the same place and the same encryption. Another token
// counts as another place: reconnecting may have chosen another account,
// which holds none of the files. (A token the provider replaced is stored
// by target, and the run that got it follows it.)
func (s *Service) sameCopy(a, b store.PersonalBackup) (bool, error) {
	secA, err := s.secrets(a.ID, a.SecretSealed)
	if err != nil {
		return false, err
	}
	secB, err := s.secrets(b.ID, b.SecretSealed)
	if err != nil {
		return false, err
	}
	return maps.Equal(paramsOf(a), paramsOf(b)) && a.AgeRecipient == b.AgeRecipient && maps.Equal(secA, secB), nil
}

func paramsOf(r store.PersonalBackup) map[string]string {
	params := map[string]string{}
	_ = json.Unmarshal(r.Params, &params)
	return params
}

// editSecrets changes a backup's secrets as they are stored now, with the
// row held; change says whether to store them. It gives them as sealed,
// nil when nothing was stored. A backup removed meanwhile has none.
func (s *Service) editSecrets(ctx context.Context, id int64, change func(q *store.Queries, now store.PersonalBackup, sec map[string]string) (bool, error)) (sealed []byte, err error) {
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.PersonalBackupForUpdate(ctx, id)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		sec, err := s.secrets(id, r.SecretSealed)
		if err != nil {
			return err
		}
		if keep, err := change(q, r, sec); err != nil || !keep {
			return err
		}
		if sealed, err = s.seal(id, sec); err != nil {
			return err
		}
		return q.SetPersonalBackupSecret(ctx, store.SetPersonalBackupSecretParams{ID: id, SecretSealed: sealed})
	})
	return sealed, err
}

// Delete removes one of the person's backups (the copies at the target
// stay theirs).
func (s *Service) Delete(ctx context.Context, userID, id int64) error {
	n, err := store.New(s.d.Pool).DeletePersonalBackup(ctx, store.DeletePersonalBackupParams{ID: id, UserID: userID})
	if err == nil && n == 0 {
		return files.ErrNotFound
	}
	if err == nil {
		_, _ = s.d.Jobs.Cancel(ctx, kindRun, strconv.FormatInt(id, 10))
	}
	return err
}

// target opens a backup's target, keeping a token its provider replaced,
// unless the connection it belongs to was changed since. r then has the
// secrets as they are stored.
func (s *Service) target(ctx context.Context, r *store.PersonalBackup) (storage.Backend, error) {
	sec, err := s.secrets(r.ID, r.SecretSealed)
	if err != nil {
		return nil, err
	}
	params := paramsOf(*r)
	return s.d.Open(ctx, external.Config{Kind: r.Kind, Params: params, Secret: maps.Clone(sec)}, func(name, value string) error {
		sealed, err := s.editSecrets(context.WithoutCancel(ctx), r.ID, func(_ *store.Queries, now store.PersonalBackup, stored map[string]string) (bool, error) {
			if !maps.Equal(stored, sec) || !maps.Equal(paramsOf(now), params) {
				return false, nil
			}
			stored[name] = value
			return true, nil
		})
		if err != nil {
			return err
		}
		sec[name] = value
		if sealed != nil {
			r.SecretSealed = sealed
		}
		return nil
	})
}

// Check opens the target, makes its folder when it can and is not there
// yet (makeRoot), and lists it: "ok", or what failed.
func (s *Service) Check(ctx context.Context, userID, id int64) (string, error) {
	r, err := s.own(ctx, userID, id)
	if err != nil {
		return "", err
	}
	b, err := s.target(ctx, &r)
	if err != nil {
		return external.CheckFailure(err), nil
	}
	defer closeBackend(b)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// The folder the backup goes to is made as a run would make it.
	if err := makeRoot(ctx, b); err != nil {
		return external.CheckFailure(err), nil
	}
	if _, err := b.List(ctx, ""); err != nil {
		return external.CheckFailure(err), nil
	}
	return "ok", nil
}

func closeBackend(b storage.Backend) {
	if c, ok := b.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

// OAuthClient implements mounts.OAuthOwner: a cloud drive's client of a
// person's backup.
func (s *Service) OAuthClient(ctx context.Context, userID, id int64) (string, string, string, error) {
	r, err := s.own(ctx, userID, id)
	if err != nil {
		return "", "", "", err
	}
	sec, err := s.secrets(r.ID, r.SecretSealed)
	if err != nil {
		return "", "", "", err
	}
	return r.Kind, paramsOf(r)["client_id"], sec["client_secret"], nil
}

// SaveRefreshToken implements mounts.OAuthOwner. The account may be another
// one than before, so the copy starts again from nothing.
func (s *Service) SaveRefreshToken(ctx context.Context, userID, id int64, token string) (string, error) {
	r, err := s.own(ctx, userID, id)
	if err != nil {
		return "", err
	}
	_, err = s.editSecrets(ctx, r.ID, func(q *store.Queries, _ store.PersonalBackup, sec map[string]string) (bool, error) {
		sec["refresh_token"] = token
		return true, q.ForgetPersonalBackupFiles(ctx, r.ID)
	})
	if err != nil {
		return "", err
	}
	return "/settings/backups?connected=" + url.QueryEscape(r.Name), nil
}

// SealedColumns is a personal backup target's secret sealed with the
// master key (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "personal_backups", Column: "secret_sealed", Fields: []string{"id"}, Context: secretbox.ByID(secretContext)},
}
