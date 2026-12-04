package auth

// An app password that waits in Valkey for the app it was made for (the
// Nextcloud login flow, internal/ncapi: granted in the browser, fetched
// by the app's next poll) waits sealed with the master key, as the
// contacts and calendars profile's does (davprofile.go): a copy of
// Valkey's data alone opens no account.

// waitingContext binds a sealed app password to the record it waits in,
// so a sealed value moved under another key does not open.
func waitingContext(bind string) string { return "waiting-app-password:" + bind }

// SealWaitingAppPassword seals secret for the record named bind.
func (s *Service) SealWaitingAppPassword(secret, bind string) ([]byte, error) {
	return s.box.Seal([]byte(secret), waitingContext(bind))
}

// OpenWaitingAppPassword opens what SealWaitingAppPassword sealed for bind.
func (s *Service) OpenWaitingAppPassword(sealed []byte, bind string) (string, error) {
	plain, err := s.box.Open(sealed, waitingContext(bind))
	return string(plain), err
}
