package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// KitFormat names the restore kit's layout; kitFormat1 is that of the time
// there was one place, whose kits still open their backup.
const (
	KitFormat  = "hearth-backup-kit/2"
	kitFormat1 = "hearth-backup-kit/1"
)

// RestoreKit is what a restore needs when the server itself is gone: every
// place the backup is at, with its secrets and both repositories' passwords.
// An admin downloads it once (Administration, Backups) and keeps it
// offline. It does not hold the master key: that comes from the key
// repository and opens only with the admin's own age identity, so the kit
// and the backup together still open nothing encrypted at rest.
type RestoreKit struct {
	Format string     `json:"format"`
	Places []KitPlace `json:"places"`
	Made   time.Time  `json:"made"`
}

// KitPlace is one place of the kit: all a restore from there needs.
type KitPlace struct {
	Name         string `json:"name"`
	Target       Target `json:"target"`
	DataPassword string `json:"dataPassword"`
	KeysPassword string `json:"keysPassword"`
}

// Kit gives the restore kit of every place.
func (s *Service) Kit(ctx context.Context) (RestoreKit, error) {
	list, err := s.places(ctx)
	if err != nil {
		return RestoreKit{}, err
	}
	if len(list) == 0 {
		return RestoreKit{}, ErrNoTarget
	}
	k := RestoreKit{Format: KitFormat, Made: s.d.Now().UTC()}
	for _, p := range list {
		k.Places = append(k.Places, KitPlace{Name: p.row.Name, Target: p.target, DataPassword: p.sealed.DataPassword, KeysPassword: p.sealed.KeysPassword})
	}
	return k, nil
}

// Place is the place to restore from: the one named, or for "" the only one.
func (k RestoreKit) Place(name string) (KitPlace, error) {
	names := make([]string, len(k.Places))
	for i, p := range k.Places {
		if p.Name == name || name == "" && len(k.Places) == 1 {
			return p, nil
		}
		names[i] = strconv.Quote(p.Name)
	}
	have := strings.Join(names, ", ")
	if name == "" {
		return KitPlace{}, fmt.Errorf("backup: --place says which place to restore from: %s", have)
	}
	return KitPlace{}, fmt.Errorf("backup: no place %q; there are %s", name, have)
}

// ReadKit reads a kit file.
func ReadKit(r io.Reader) (RestoreKit, error) {
	var k struct {
		RestoreKit
		// The one place of a kit of the first format.
		KitPlace
	}
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&k); err != nil {
		return k.RestoreKit, fmt.Errorf("backup: the kit: %w", err)
	}
	switch k.Format {
	case KitFormat:
	case kitFormat1:
		k.Places = []KitPlace{k.KitPlace}
	default:
		return k.RestoreKit, fmt.Errorf("backup: the kit's format %q, want %q", k.Format, KitFormat)
	}
	if len(k.Places) == 0 {
		return k.RestoreKit, errors.New("backup: the kit is incomplete")
	}
	for _, p := range k.Places {
		if p.DataPassword == "" || p.Target.Kind == "" {
			return k.RestoreKit, errors.New("backup: the kit is incomplete")
		}
	}
	return k.RestoreKit, nil
}
