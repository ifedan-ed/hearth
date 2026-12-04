package shares

import "crypto/subtle"

// sameSecret compares a secret Hearth holds with one a stranger sent, in
// time that does not depend on how much of it was right: the federation
// notifications (Notified) are open to any server, and a comparison that
// stops at the first wrong byte lets a patient one learn a share's secret
// byte by byte. (The lengths may be told apart; the secrets are random
// and of one length.)
func sameSecret(held, sent string) bool {
	return subtle.ConstantTimeCompare([]byte(held), []byte(sent)) == 1
}
