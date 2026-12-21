package conferenceauth

import (
	"crypto/hkdf"
	"crypto/sha256"
	"strconv"
	"strings"

	"hearth/internal/conferenceapi"
	"hearth/internal/db/store"
	"hearth/internal/secretbox"
)

// Each credential type and the temporary PKCE verifier have independent
// keys. Reject a missing master key before deriving anything from it.
func purposeBox(master []byte, purpose string) (*secretbox.Box, error) {
	if len(master) != 32 {
		return nil, errConfig
	}
	key, err := hkdf.Key(sha256.New, master, nil, "hearth conference oauth v1 "+purpose, 32)
	if err != nil {
		return nil, err
	}
	return secretbox.New(key)
}

// Context binds ciphertext to a single owner, registration, host and
// generation. Database text and the validated IDs cannot contain NUL.
func credentialContext(fields []string) string {
	return strings.Join(fields, "\x00")
}

func binding(c store.ConferenceConnection) string {
	return credentialContext([]string{c.ID, strconv.FormatInt(c.UserID, 10), c.Provider,
		c.Registration, c.HostID, c.OrgID, strconv.FormatInt(c.Generation, 10)})
}

// SealedColumns lets hearth crypt reseal rotate each credential, including
// a pair waiting for the provider's identity endpoint to recover.
var SealedColumns = []secretbox.Column{sealedColumn("access_sealed"), sealedColumn("refresh_sealed")}

func sealedColumn(column string) secretbox.Column {
	return secretbox.Column{
		Table: "conference_connections", Column: column,
		Fields:  []string{"id", "user_id", "provider", "registration", "host_id", "org_id", "generation"},
		Context: func(fields []string) (string, error) { return credentialContext(fields), nil },
		Key:     func(master []byte) (*secretbox.Box, error) { return purposeBox(master, column) },
	}
}

// sealPair seals the next generation before it can enter the database.
func (s *Service) sealPair(c *store.ConferenceConnection, t conferenceapi.Tokens) error {
	if t.AccessToken == "" || t.RefreshToken == "" || t.Expiry.IsZero() {
		return conferenceapi.ErrAuth
	}
	bind := binding(*c)
	access, err := s.access.Seal([]byte(t.AccessToken), bind)
	if err != nil {
		return err
	}
	refresh, err := s.refresh.Seal([]byte(t.RefreshToken), bind)
	if err != nil {
		return err
	}
	c.AccessSealed, c.RefreshSealed, c.ExpiresAt = access, refresh, t.Expiry
	return nil
}
