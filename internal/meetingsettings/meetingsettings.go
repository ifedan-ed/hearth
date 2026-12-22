// Package meetingsettings keeps what an admin saved in Administration,
// Meetings for a meeting service the deployment's settings leave off
// (plugNmeet, BigBlueButton, Jitsi, and the Zoom, Google Meet, Teams and
// Webex app registrations). The settings are named as the environment
// names them (config.SavedMeetingFields); the plain ones (an address, a
// client id) are kept as text, the secrets (those ending in _FILE, saved
// as their contents) as one object sealed with the master key, which
// never leaves the server again: the page learns only which are set.
//
// Hearth reads them once when it starts (Load, then
// config.ApplySavedMeetings), as it reads the environment: a change
// applies at the next start. The deployment's settings always win.
package meetingsettings

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// Service reads and saves the settings.
type Service struct {
	pool *pgxpool.Pool
	box  *secretbox.Box
}

// New needs the master key's box.
func New(pool *pgxpool.Pool, box *secretbox.Box) *Service {
	return &Service{pool: pool, box: box}
}

// sealContext binds a service's sealed secrets to its row.
func sealContext(service string) string { return "meeting_settings:" + service }

// SealedColumns lets hearth crypt reseal move the secrets to a new key.
var SealedColumns = []secretbox.Column{{
	Table: "meeting_settings", Column: "secrets_sealed", Fields: []string{"service"},
	Context: func(f []string) (string, error) { return sealContext(f[0]), nil },
}}

// SavedSettings is one service's saved settings as the page may see them
// (named apart from plugnmeet.Saved: the API's schemas share one namespace).
type SavedSettings struct {
	// Values are the plain settings.
	Values map[string]string `json:"values"`
	// Secrets names the secrets that are set; never their values.
	Secrets   []string  `json:"secrets"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// row is a row opened: plain and secret values together.
type row struct {
	plain, secrets map[string]string
	updated        time.Time
}

func (s *Service) rows(ctx context.Context, q *store.Queries) (map[string]row, error) {
	all, err := q.MeetingSettingsAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]row, len(all))
	for _, r := range all {
		o := row{plain: map[string]string{}, secrets: map[string]string{}, updated: r.UpdatedAt}
		if err := json.Unmarshal(r.Plain, &o.plain); err != nil {
			return nil, err
		}
		if len(r.SecretsSealed) > 0 {
			raw, err := s.box.Open(r.SecretsSealed, sealContext(r.Service))
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(raw, &o.secrets); err != nil {
				return nil, err
			}
		}
		out[r.Service] = o
	}
	return out, nil
}

// Load gives every saved service's settings, secrets opened, for
// config.ApplySavedMeetings at start.
func (s *Service) Load(ctx context.Context) (map[string]map[string]string, error) {
	rows, err := s.rows(ctx, store.New(s.pool))
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]string, len(rows))
	for service, r := range rows {
		values := maps.Clone(r.plain)
		maps.Copy(values, r.secrets)
		out[service] = values
	}
	return out, nil
}

// List gives what the page may see of each saved service.
func (s *Service) List(ctx context.Context) (map[string]SavedSettings, error) {
	rows, err := s.rows(ctx, store.New(s.pool))
	if err != nil {
		return nil, err
	}
	out := make(map[string]SavedSettings, len(rows))
	for service, r := range rows {
		out[service] = SavedSettings{Values: r.plain, Secrets: slices.Sorted(maps.Keys(r.secrets)), UpdatedAt: r.updated}
	}
	return out, nil
}

// Change is what an admin saves for one service. A plain setting given
// replaces the saved one ("" clears it); a secret given replaces the saved
// one, a secret left out (or "") keeps it, and one named in Remove is
// taken away.
type Change struct {
	Values map[string]string
	Remove []string
}

var (
	errField = fault.Invalid("setting", "Not a setting of this service")
	// ErrDeployment: the deployment's settings set this service up, and
	// they win; nothing saved here would be used.
	ErrDeployment = fault.New(409, "meeting_in_deployment", "This service is set in the server settings")
)

// Save stores a change after cfg's own checks of the result (the
// environment's, config.CheckSavedMeeting), and records it in the audit
// log by setting names only. The service must not be one the
// deployment's settings set up.
func (s *Service) Save(ctx context.Context, cfg *config.Config, actor audit.Actor, service string, c Change) error {
	fields, ok := config.SavedMeetingFields[service]
	if !ok {
		return errField
	}
	if cfg.MeetingSources[service] == "env" {
		return ErrDeployment
	}
	for name := range c.Values {
		if !slices.Contains(fields, name) {
			return errField
		}
	}
	for _, name := range c.Remove {
		if !slices.Contains(fields, name) || !config.SecretField(name) {
			return errField
		}
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		rows, err := s.rows(ctx, q)
		if err != nil {
			return err
		}
		old := rows[service]
		plain, secrets := map[string]string{}, map[string]string{}
		maps.Copy(plain, old.plain)
		maps.Copy(secrets, old.secrets)
		var changed []string
		for name, v := range c.Values {
			v = strings.TrimSpace(v)
			switch {
			case config.SecretField(name) && v == "":
			case config.SecretField(name):
				secrets[name] = v
				changed = append(changed, name)
			case v == "":
				if _, had := plain[name]; had {
					delete(plain, name)
					changed = append(changed, name)
				}
			case plain[name] != v:
				plain[name] = v
				changed = append(changed, name)
			}
		}
		for _, name := range c.Remove {
			if _, had := secrets[name]; had {
				delete(secrets, name)
				changed = append(changed, name)
			}
		}
		all := maps.Clone(plain)
		maps.Copy(all, secrets)
		if err := cfg.CheckSavedMeeting(service, all); err != nil {
			return fault.Invalid("meeting_settings", checkMessage(err))
		}
		p, err := json.Marshal(plain)
		if err != nil {
			return err
		}
		var sealed []byte
		if len(secrets) > 0 {
			raw, err := json.Marshal(secrets)
			if err != nil {
				return err
			}
			if sealed, err = s.box.Seal(raw, sealContext(service)); err != nil {
				return err
			}
		}
		if err := q.MeetingSettingsSave(ctx, store.MeetingSettingsSaveParams{Service: service, Plain: p, SecretsSealed: sealed}); err != nil {
			return err
		}
		slices.Sort(changed)
		return audit.Record(ctx, q, actor, audit.MeetingSettingsChanged, audit.Target{Type: "meeting_service", Name: service},
			map[string]any{"settings": changed})
	})
}

// Remove forgets a service's saved settings.
func (s *Service) Remove(ctx context.Context, actor audit.Actor, service string) error {
	if _, ok := config.SavedMeetingFields[service]; !ok {
		return errField
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		n, err := q.MeetingSettingsDelete(ctx, service)
		if err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, q, actor, audit.MeetingSettingsRemoved, audit.Target{Type: "meeting_service", Name: service}, nil)
	})
}

// checkMessage is the reader's complaint, one line a problem. It names
// settings, never a value (config's reader never puts one in an error).
func checkMessage(err error) string {
	var lines []string
	for line := range strings.SplitSeq(err.Error(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "Check the settings"
	}
	return strings.Join(lines, "; ")
}
