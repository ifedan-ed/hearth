package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// KitFormat names the restore kit's layout.
const KitFormat = "hearth-backup-kit/1"

// RestoreKit is what a restore needs when the server itself is gone: where the
// backup is, with the target's secrets and both repositories' passwords.
// An admin downloads it once (Administration, Backups) and keeps it
// offline. It does not hold the master key: that comes from the key
// repository and opens only with the admin's own age identity, so the kit
// and the backup together still open nothing encrypted at rest.
type RestoreKit struct {
	Format       string    `json:"format"`
	Target       Target    `json:"target"`
	DataPassword string    `json:"dataPassword"`
	KeysPassword string    `json:"keysPassword"`
	Made         time.Time `json:"made"`
}

// Kit gives the restore kit of the configured target.
func (s *Service) Kit(ctx context.Context) (RestoreKit, error) {
	l, err := s.load(ctx)
	if err != nil {
		return RestoreKit{}, err
	}
	if l.row.Kind == "" {
		return RestoreKit{}, ErrNoTarget
	}
	return RestoreKit{Format: KitFormat, Target: l.target, DataPassword: l.sealed.DataPassword, KeysPassword: l.sealed.KeysPassword,
		Made: s.d.Now().UTC()}, nil
}

// ReadKit reads a kit file.
func ReadKit(r io.Reader) (RestoreKit, error) {
	var k RestoreKit
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&k); err != nil {
		return k, fmt.Errorf("backup: the kit: %w", err)
	}
	if k.Format != KitFormat {
		return k, fmt.Errorf("backup: the kit's format %q, want %q", k.Format, KitFormat)
	}
	if k.DataPassword == "" || k.Target.Kind == "" {
		return k, errors.New("backup: the kit is incomplete")
	}
	return k, nil
}
