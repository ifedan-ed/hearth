package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// BackupPlace is one of the places backups go to, as the page shows it. Its
// secrets are never sent back; Secrets names those that are set.
type BackupPlace struct {
	ID      int64             `json:"id"`
	Name    string            `json:"name"`
	Kind    string            `json:"kind"`
	Params  map[string]string `json:"params"`
	Secrets []string          `json:"secrets"`
	// Last is what the newest backup did there.
	Last *PlaceLast `json:"last,omitempty"`
}

// PlaceLast is a place's last backup: how much it held, how much of that
// was new there, and what went wrong.
type PlaceLast struct {
	Started time.Time `json:"started"`
	Bytes   int64     `json:"bytes"`
	Added   int64     `json:"added"`
	Error   string    `json:"error,omitempty"`
}

// PlaceChange is a place as an admin sends it: secrets left out keep their
// stored value.
type PlaceChange struct {
	Name   string            `json:"name" minLength:"1" maxLength:"64"`
	Kind   string            `json:"kind" maxLength:"20"`
	Params map[string]string `json:"params"`
	Secret map[string]string `json:"secret,omitempty"`
}

// sealed is what secret_sealed holds: the target's secrets and the
// passwords of the place's two repositories, made once and kept when the
// place is edited.
type sealed struct {
	Secret       map[string]string `json:"secret"`
	DataPassword string            `json:"dataPassword"`
	KeysPassword string            `json:"keysPassword"`
}

const sealContext = "backup:target"

// SealedColumns is the places' secrets sealed with the master key
// (internal/reseal); backup_settings' is the release before's.
var SealedColumns = []secretbox.Column{
	{Table: "backup_places", Column: "secret_sealed", Context: secretbox.Fixed(sealContext)},
	{Table: "backup_settings", Column: "secret_sealed", Context: secretbox.Fixed(sealContext)},
}

func (s *Service) seal(v sealed) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return s.d.Box.Seal(b, sealContext)
}

// place is a backup_places row with its secrets open.
type place struct {
	row    store.BackupPlace
	target Target
	sealed sealed
}

// places are all of them, in the order they were added, which is the order
// a backup goes to them.
func (s *Service) places(ctx context.Context) ([]place, error) {
	rows, err := store.New(s.d.Pool).BackupPlaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]place, len(rows))
	for i, row := range rows {
		p := place{row: row}
		plain, err := s.d.Box.Open(row.SecretSealed, sealContext)
		if err != nil {
			return nil, fmt.Errorf("backup: the secrets of %s do not open (another master key?): %w", row.Name, err)
		}
		if err := json.Unmarshal(plain, &p.sealed); err != nil {
			return nil, err
		}
		params := map[string]string{}
		_ = json.Unmarshal(row.Params, &params)
		p.target = Target{Kind: row.Kind, Params: params, Secret: p.sealed.Secret}
		out[i] = p
	}
	return out, nil
}

// ErrNoTarget: there is no place to back up to yet.
var ErrNoTarget = fault.Conflict("no_target", "Choose where backups go first")

// ErrOff: this deploy has no restic (BACKUP_RESTIC).
var ErrOff = fault.Conflict("backups_off", "Backups are not set up on this server (BACKUP_RESTIC)")

// usable are the places a backup can go to now: those named by ids, or all.
func (s *Service) usable(ctx context.Context, ids ...int64) ([]place, error) {
	if !s.Enabled() {
		return nil, ErrOff
	}
	all, err := s.places(ctx)
	if err != nil {
		return nil, err
	}
	var out []place
	for _, p := range all {
		if len(ids) == 0 || slices.Contains(ids, p.row.ID) {
			out = append(out, p)
		}
	}
	if len(all) == 0 {
		return nil, ErrNoTarget
	}
	if len(out) == 0 {
		return nil, errNoPlace
	}
	return out, nil
}

// openData opens the backup's repository at a place (0: the first).
func (s *Service) openData(ctx context.Context, id int64) (opened, error) {
	var ids []int64
	if id != 0 {
		ids = []int64{id}
	}
	list, err := s.usable(ctx, ids...)
	if err != nil {
		return opened{}, err
	}
	return s.open(list[0].target, repoData, list[0].sealed.DataPassword)
}

// openBoth opens both of a place's repositories, for writing.
func (s *Service) openBoth(p place, uploadKiB int) (data, keys opened, err error) {
	if data, err = s.open(p.target, repoData, p.sealed.DataPassword); err != nil {
		return
	}
	if keys, err = s.open(p.target, repoKeys, p.sealed.KeysPassword); err != nil {
		data.close()
		return
	}
	data.repo.UploadKiB, keys.repo.UploadKiB = uploadKiB, uploadKiB
	return
}

// SavePlace adds a place (id 0) or changes one. Its repositories are made
// by the first backup, or by Check.
func (s *Service) SavePlace(ctx context.Context, id int64, in PlaceChange) error {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return fault.Invalid("invalid_name", "Name is required")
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
	sl := sealed{DataPassword: password(), KeysPassword: password()}
	if id != 0 {
		old, err := s.place(ctx, id)
		if err != nil {
			return err
		}
		sl = old.sealed
		// A secret not sent keeps its value while the kind stays the same.
		if in.Kind == old.target.Kind {
			for k, v := range old.target.Secret {
				if _, ok := t.Secret[k]; !ok {
					t.Secret[k] = v
				}
			}
		}
	}
	if err := t.validate(s.d.Config.LocalRoots); err != nil {
		return fault.Invalid("invalid_target", err.Error())
	}
	sl.Secret = t.Secret
	box, err := s.seal(sl)
	if err != nil {
		return err
	}
	params, err := json.Marshal(t.Params)
	if err != nil {
		return err
	}
	q := store.New(s.d.Pool)
	if id == 0 {
		err = q.CreateBackupPlace(ctx, store.CreateBackupPlaceParams{Name: name, Kind: t.Kind, Params: params, SecretSealed: box})
	} else {
		err = q.UpdateBackupPlace(ctx, store.UpdateBackupPlaceParams{ID: id, Name: name, Kind: t.Kind, Params: params, SecretSealed: box})
	}
	if db.IsUniqueViolation(err) {
		return fault.Conflict("name_taken", "Another place has this name")
	}
	return err
}

var errNoPlace = fault.New(404, "not_found", "No such place")

func (s *Service) place(ctx context.Context, id int64) (place, error) {
	all, err := s.places(ctx)
	if err != nil {
		return place{}, err
	}
	for _, p := range all {
		if p.row.ID == id {
			return p, nil
		}
	}
	return place{}, errNoPlace
}

// RemovePlace forgets a place. What is stored there stays.
func (s *Service) RemovePlace(ctx context.Context, id int64) error {
	n, err := store.New(s.d.Pool).DeleteBackupPlace(ctx, id)
	if err == nil && n == 0 {
		return errNoPlace
	}
	return err
}

// Check tries a place: makes the repositories if they are not there and
// opens them. "ok", or what failed in words.
func (s *Service) Check(ctx context.Context, id int64) (string, error) {
	if !s.Enabled() {
		return "", ErrOff
	}
	p, err := s.place(ctx, id)
	if err != nil {
		return "", err
	}
	data, keys, err := s.openBoth(p, 0)
	if err != nil {
		return err.Error(), nil
	}
	defer data.close()
	defer keys.close()
	for _, r := range []opened{data, keys} {
		if err := r.repo.Init(ctx); err != nil {
			return err.Error(), nil
		}
	}
	return "ok", nil
}

// view is the places as the page shows them, each with its last backup
// from the history (newest first). Hearth's own and the mail's go there
// apart: of the last of each, one that failed is shown first, then
// Hearth's own. A place given another address since holds none of them.
func view(list []place, history []HistoryRow) []BackupPlace {
	out := make([]BackupPlace, len(list))
	for i, p := range list {
		v := BackupPlace{ID: p.row.ID, Name: p.row.Name, Kind: p.row.Kind, Params: p.target.Params, Secrets: []string{}}
		for k := range p.target.Secret {
			v.Secrets = append(v.Secrets, k)
		}
		for _, kind := range []string{"backup", "mail"} {
			last := lastAt(p.row.ID, kind, history)
			if last != nil && (last.Error != "" || p.row.LastOkAt != nil) && (v.Last == nil || v.Last.Error == "" && last.Error != "") {
				v.Last = last
			}
		}
		out[i] = v
	}
	return out
}

func lastAt(id int64, kind string, history []HistoryRow) *PlaceLast {
	for _, h := range history {
		var rep RunReport
		if h.Kind != kind || json.Unmarshal(h.Report, &rep) != nil {
			continue
		}
		for _, p := range rep.Places {
			if p.Place != id {
				continue
			}
			last := PlaceLast{Started: h.Started, Error: p.Error}
			for _, part := range p.Parts {
				last.Bytes += part.Bytes
				last.Added += part.Added
			}
			return &last
		}
	}
	return nil
}

// failed names the places a run did not reach, with the first one's error.
func (r RunReport) failed() (ids []int64, names []string, first error) {
	for _, p := range r.Places {
		if p.Error == "" {
			continue
		}
		if first == nil {
			first = errors.New(p.Error)
		}
		ids, names = append(ids, p.Place), append(names, p.Name)
	}
	return ids, names, first
}
