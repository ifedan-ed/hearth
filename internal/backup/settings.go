package backup

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"

	"filippo.io/age"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// Plan is the admins' choices for every place (place.go), as the page shows
// and sends them.
type Plan struct {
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

func password() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// settings is the one settings row.
func (s *Service) settings(ctx context.Context) (store.BackupSetting, error) {
	q := store.New(s.d.Pool)
	if err := q.EnsureBackupSettings(ctx); err != nil {
		return store.BackupSetting{}, err
	}
	return q.BackupSettings(ctx)
}

func toSettings(r store.BackupSetting) Plan {
	return Plan{Schedule: r.ScheduleOn, Hour: int(r.Hour), Minute: int(r.Minute),
		KeepDaily: int(r.KeepDaily), KeepWeekly: int(r.KeepWeekly), KeepMonthly: int(r.KeepMonthly), KeepYearly: int(r.KeepYearly),
		Test: r.TestOn, TestWeekday: int(r.TestWeekday), TestHour: int(r.TestHour), KeyRecipient: r.KeyRecipient,
		UploadKiB: int(r.UploadKib), PersonalHours: r.PersonalHours, PersonalKiB: int(r.PersonalKib)}
}

// Settings gives the admins' settings.
func (s *Service) Settings(ctx context.Context) (Plan, error) {
	row, err := s.settings(ctx)
	return toSettings(row), err
}

// SetSchedule stores the settings.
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
