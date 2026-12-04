package references

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/ncbi"
	"hearth/internal/secretbox"
)

// Settings are a person's own References settings as the screen shows
// them: their NCBI key only as set or not, never its value.
type Settings struct {
	NCBIKeySet bool `json:"ncbiKeySet"`
	// Lookups: whether this server looks papers up at all.
	Lookups bool `json:"lookups"`
}

// SettingsChange sets or removes the person's NCBI key: a key replaces
// the stored one, "" removes it.
type SettingsChange struct {
	NCBIKey string `json:"ncbiKey" maxLength:"100"`
}

// sealContext binds a sealed key to its owner and purpose.
func sealContext(userID int64) string { return "references:ncbi:" + strconv.FormatInt(userID, 10) }

// PersonalKey is the person's own NCBI key, "" when they set none
// (ncbi.KeyStore: the literature client asks this for every lookup).
func (s *Service) PersonalKey(ctx context.Context, personID int64) (string, error) {
	sealed, err := s.q.RefUserNCBIKey(ctx, personID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(sealed) == 0 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	k, err := s.box.Open(sealed, sealContext(personID))
	if err != nil {
		return "", err
	}
	return string(k), nil
}

// Settings reads the person's settings.
func (s *Service) Settings(ctx context.Context, a Actor) (Settings, error) {
	k, err := s.PersonalKey(ctx, a.ID)
	return Settings{NCBIKeySet: k != "", Lookups: s.lit != nil}, err
}

// SetSettings stores or removes the person's NCBI key. A key is asked of
// NCBI once before it is stored: one NCBI refuses is not kept.
func (s *Service) SetSettings(ctx context.Context, a Actor, in SettingsChange) (Settings, error) {
	key := strings.TrimSpace(in.NCBIKey)
	var sealed []byte
	if key != "" {
		if s.lit == nil {
			return Settings{}, ErrNoLiterature
		}
		if len(key) < 20 || strings.ContainsAny(key, " \t\n/?&=") {
			return Settings{}, fault.Invalid("references_ncbi_key", "This is not an NCBI API key")
		}
		switch err := s.lit.CheckKey(ctx, key); {
		case errors.Is(err, ncbi.ErrKeyRefused):
			return Settings{}, fault.Invalid("references_ncbi_key", "NCBI does not accept this key")
		case err != nil:
			return Settings{}, fault.New(503, "references_busy", "NCBI could not be asked; try again in a minute")
		}
		var err error
		if sealed, err = s.box.Seal([]byte(key), sealContext(a.ID)); err != nil {
			return Settings{}, err
		}
	}
	if err := s.q.RefSetUserNCBIKey(ctx, store.RefSetUserNCBIKeyParams{UserID: a.ID, NcbiKey: sealed}); err != nil {
		return Settings{}, err
	}
	return s.Settings(ctx, a)
}

// SealedColumns is a person's NCBI key sealed with the master key
// (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "ref_user_settings", Column: "ncbi_key", Fields: []string{"user_id"}, Context: secretbox.ByID(sealContext)},
}
