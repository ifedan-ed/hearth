package conferences

import (
	"crypto/hkdf"
	"crypto/sha256"
	"strconv"
	"strings"

	"hearth/internal/secretbox"
)

// A guest link can include a passcode. Its key is distinct from the
// organiser's access token, refresh token and pending sign-in material.
func guestBox(master []byte) (*secretbox.Box, error) {
	if len(master) != 32 {
		return nil, errConfig
	}
	key, err := hkdf.Key(sha256.New, master, nil, "hearth conference guest links v1", 32)
	if err != nil {
		return nil, err
	}
	return secretbox.New(key)
}

// The receipt keeps the revision for which the link was verified.
// Pending moves can open the old value but never expose it to visitors.
func (r Ref) context(remote string) string {
	return strings.Join([]string{
		strconv.FormatInt(r.MeetingID, 10), strconv.FormatInt(r.Binding.OwnerID, 10),
		string(r.Binding.Provider), r.Binding.ConnectionID, remote, strconv.FormatInt(r.Revision, 10),
	}, "\x00")
}

// SealedColumns enables master-key rotation for active and pending links.
var SealedColumns = []secretbox.Column{{
	Table: "conference_occurrences", Column: "guest_sealed",
	Fields:  []string{"meeting_id", "owner_id", "provider", "connection_id", "remote_id", "applied_revision"},
	Context: func(fields []string) (string, error) { return strings.Join(fields, "\x00"), nil },
	Key:     guestBox,
}}
