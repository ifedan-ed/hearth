package passwords

import (
	"context"
	"encoding/base32"
	"strings"

	"hearth/internal/auth/totp"
	"hearth/internal/fault"
	"hearth/internal/qrsvg"
)

// Two-step login for Bitwarden's own apps (docs/decisions.md, "Passwords:
// two-factor is the owner's choice") is turned on and off by the browser,
// through the relay, with Bitwarden's documented calls
// (web/src/screens/passwords/bw/twostep.ts). The one thing the server
// adds is the QR code for the authenticator app: the browser has no QR
// encoder, and the secret already passed through Hearth on its way from
// Vaultwarden, so drawing it here shows Hearth nothing new. It is never
// stored or logged.

// TwoStepIssuer names the entry in the authenticator app, apart from
// Hearth's own sign-in ("Hearth").
const TwoStepIssuer = "Hearth Passwords"

// TwoStepQR is the authenticator app's link and QR code for the secret
// Vaultwarden handed out: Vaultwarden's secrets are 20 bytes in base32
// (32 characters), which is all this accepts.
func (s *Service) TwoStepQR(ctx context.Context, p Person, key string) (uri, svg string, err error) {
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(key))
	if err != nil || len(secret) != 20 {
		return "", "", fault.Invalid("bad_secret", "Not an authenticator secret")
	}
	a, err := s.account(ctx, p.ID)
	if err != nil {
		return "", "", err
	}
	if a == nil {
		return "", "", ErrNoVault
	}
	uri = totp.URI(secret, TwoStepIssuer, a.Email)
	svg, err = qrsvg.Draw(uri)
	return uri, svg, err
}
