package backup

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"filippo.io/age"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/secretbox"
)

// Plan is the admins' choices, as the page shows and sends them.
type Plan struct {
	// Target: kind "" is none yet. Secrets are never sent back; Secrets
	// names those that are set.
	Kind    string            `json:"kind"`
	Params  map[string]string `json:"params"`
	Secrets []string          `json:"secrets"`
	// The nightly run (in JOBS_TIME_ZONE).
	Schedule bool `json:"schedule"`
	Hour     int  `json:"hour" minimum:"0" maximum:"23"`
	Minute   int  `json:"minute" minimum:"0" maximum:"59"`
	// Retention: the last run of each of so many days, weeks, months,
	// years is kept.
	KeepDaily   int `json:"keepDaily" minimum:"1" maximum:"365"`
	KeepWeekly  int `json:"keepWeekly" minimum:"0" maximum:"520"`
	KeepMonthly int `json:"keepMonthly" minimum:"0" maximum:"240"`
	KeepYearly  int `json:"keepYearly" minimum:"0" maximum:"100"`
	// The weekly restore test (0 Sunday).
	Test        bool `json:"test"`
	TestWeekday int  `json:"testWeekday" minimum:"0" maximum:"6"`
	TestHour    int  `json:"testHour" minimum:"0" maximum:"23"`
	// KeyRecipient is the age public key the master key's copy is
	// encrypted to ("" keeps no copy).
	KeyRecipient string `json:"keyRecipient" maxLength:"100"`
	// UploadKiB limits restic's upload (0 none).
	UploadKiB int `json:"uploadKiB" minimum:"0" maximum:"10485760"`
	// Personal backups' hours ("01:00-07:00") and bandwidth.
	PersonalHours string `json:"personalHours" maxLength:"11"`
	PersonalKiB   int    `json:"personalKiB" minimum:"64" maximum:"1048576"`
}

// sealed is what secret_sealed holds: the target's secrets and the two
// repositories' passwords, made once and kept when the target changes (a
// new place is set up with the same passwords).
type sealed struct {
	Secret       map[string]string `json:"secret"`
	DataPassword string            `json:"dataPassword"`
	KeysPassword string            `json:"keysPassword"`
}

const sealContext = "backup:target"

func (s *Service) openSealed(b []byte) (sealed, error) {
	var out sealed
	if len(b) == 0 {
		return out, nil
	}
	plain, err := s.d.Box.Open(b, sealContext)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(plain, &out)
	return out, err
}

func (s *Service) seal(v sealed) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return s.d.Box.Seal(b, sealContext)
}

func password() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// loaded is the settings row with its secrets open.
type loaded struct {
	row    store.BackupSetting
	target Target
	sealed sealed
}

func (s *Service) load(ctx context.Context) (loaded, error) {
	q := store.New(s.d.Pool)
	if err := q.EnsureBackupSettings(ctx); err != nil {
		return loaded{}, err
	}
	row, err := q.BackupSettings(ctx)
	if err != nil {
		return loaded{}, err
	}
	sl, err := s.openSealed(row.SecretSealed)
	if err != nil {
		return loaded{}, fmt.Errorf("backup: the target's secrets do not open (another master key?): %w", err)
	}
	params := map[string]string{}
	_ = json.Unmarshal(row.Params, &params)
	return loaded{row: row, target: Target{Kind: row.Kind, Params: params, Secret: sl.Secret}, sealed: sl}, nil
}

func toSettings(l loaded) Plan {
	r := l.row
	names := make([]string, 0, len(l.target.Secret))
	for k := range l.target.Secret {
		names = append(names, k)
	}
	params := l.target.Params
	if params == nil {
		params = map[string]string{}
	}
	return Plan{Kind: r.Kind, Params: params, Secrets: names, Schedule: r.ScheduleOn, Hour: int(r.Hour), Minute: int(r.Minute),
		KeepDaily: int(r.KeepDaily), KeepWeekly: int(r.KeepWeekly), KeepMonthly: int(r.KeepMonthly), KeepYearly: int(r.KeepYearly),
		Test: r.TestOn, TestWeekday: int(r.TestWeekday), TestHour: int(r.TestHour), KeyRecipient: r.KeyRecipient,
		UploadKiB: int(r.UploadKib), PersonalHours: r.PersonalHours, PersonalKiB: int(r.PersonalKib)}
}

// Plan gives the admins' settings.
func (s *Service) Settings(ctx context.Context) (Plan, error) {
	l, err := s.load(ctx)
	if err != nil {
		return Plan{}, err
	}
	return toSettings(l), nil
}

// TargetChange is a target as an admin sends it: secrets left out keep
// their stored value.
type TargetChange struct {
	Kind   string            `json:"kind" maxLength:"20"`
	Params map[string]string `json:"params"`
	Secret map[string]string `json:"secret,omitempty"`
}

// SetTarget checks and stores where backups go. The repository is made
// there by the first run (Check tries it at once).
func (s *Service) SetTarget(ctx context.Context, in TargetChange) (Plan, error) {
	l, err := s.load(ctx)
	if err != nil {
		return Plan{}, err
	}
	t := Target{Kind: in.Kind, Params: map[string]string{}, Secret: map[string]string{}}
	for k, v := range in.Params {
		if v = strings.TrimSpace(v); v != "" {
			t.Params[k] = v
		}
	}
	for k, v := range in.Secret {
		if v != "" {
			t.Secret[k] = v
		}
	}
	// A secret not sent keeps its value while the kind stays the same.
	if in.Kind == l.target.Kind {
		for k, v := range l.target.Secret {
			if _, ok := t.Secret[k]; !ok {
				t.Secret[k] = v
			}
		}
	}
	if err := t.validate(s.d.Config.LocalRoots); err != nil {
		return Plan{}, fault.Invalid("invalid_target", err.Error())
	}
	sl := l.sealed
	sl.Secret = t.Secret
	if sl.DataPassword == "" {
		sl.DataPassword, sl.KeysPassword = password(), password()
	}
	box, err := s.seal(sl)
	if err != nil {
		return Plan{}, err
	}
	params, _ := json.Marshal(t.Params)
	if err := store.New(s.d.Pool).SetBackupTarget(ctx, store.SetBackupTargetParams{Kind: t.Kind, Params: params, SecretSealed: box}); err != nil {
		return Plan{}, err
	}
	return s.Settings(ctx)
}

// SetSchedule stores everything but the target.
func (s *Service) SetSchedule(ctx context.Context, in Plan) (Plan, error) {
	in.KeyRecipient = strings.TrimSpace(in.KeyRecipient)
	if in.KeyRecipient != "" {
		if _, err := age.ParseX25519Recipient(in.KeyRecipient); err != nil {
			return Plan{}, fault.Invalid("invalid_recipient", "Not an age public key (age1...)")
		}
	}
	if _, err := jobs.ParseHours(in.PersonalHours, s.d.Zone); err != nil {
		return Plan{}, fault.Invalid("invalid_hours", "Hours as HH:MM-HH:MM")
	}
	_, err := store.New(s.d.Pool).SetBackupSchedule(ctx, store.SetBackupScheduleParams{ScheduleOn: in.Schedule, Hour: int16(in.Hour),
		Minute: int16(in.Minute), KeepDaily: int32(in.KeepDaily), KeepWeekly: int32(in.KeepWeekly), KeepMonthly: int32(in.KeepMonthly),
		KeepYearly: int32(in.KeepYearly), TestOn: in.Test, TestWeekday: int16(in.TestWeekday), TestHour: int16(in.TestHour),
		KeyRecipient: in.KeyRecipient, UploadKib: int32(in.UploadKiB), PersonalHours: in.PersonalHours, PersonalKib: int32(in.PersonalKiB)})
	if err != nil {
		return Plan{}, err
	}
	return s.Settings(ctx)
}

// ErrNoTarget: no target is set up yet.
var ErrNoTarget = fault.Conflict("no_target", "Choose where backups go first")

// ErrOff: this deploy has no restic (BACKUP_RESTIC).
var ErrOff = fault.Conflict("backups_off", "Backups are not set up on this server (BACKUP_RESTIC)")

// repos opens both repositories of the configured target.
func (s *Service) repos(ctx context.Context) (loaded, opened, opened, error) {
	if !s.Enabled() {
		return loaded{}, opened{}, opened{}, ErrOff
	}
	l, err := s.load(ctx)
	if err != nil {
		return l, opened{}, opened{}, err
	}
	if l.row.Kind == "" {
		return l, opened{}, opened{}, ErrNoTarget
	}
	data, err := s.open(l.target, repoData, l.sealed.DataPassword)
	if err != nil {
		return l, opened{}, opened{}, err
	}
	keys, err := s.open(l.target, repoKeys, l.sealed.KeysPassword)
	if err != nil {
		data.close()
		return l, opened{}, opened{}, err
	}
	data.repo.UploadKiB, keys.repo.UploadKiB = int(l.row.UploadKib), int(l.row.UploadKib)
	return l, data, keys, nil
}

// Check tries the target: makes the repositories if they are not there
// and opens them. "ok", or what failed in words.
func (s *Service) Check(ctx context.Context) (string, error) {
	_, data, keys, err := s.repos(ctx)
	if err != nil {
		var f *fault.Error
		if errors.As(err, &f) {
			return "", err
		}
		return err.Error(), nil
	}
	defer data.close()
	defer keys.close()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for _, r := range []opened{data, keys} {
		if err := r.repo.Init(ctx); err != nil {
			return err.Error(), nil
		}
	}
	return "ok", nil
}

// SealedColumns is the backup target's secrets sealed with the master key
// (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "backup_settings", Column: "secret_sealed", Context: secretbox.Fixed(sealContext)},
}
