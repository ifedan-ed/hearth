package conferenceauth

import "hearth/internal/conferenceapi"

// Registered checks a saved registration against this server's OAuth app,
// without loading either credential. Grant readers must separately check
// the connection, provider, owner and status in the same database read.
func (s *Service) Registered(provider conferenceapi.Provider, registration string) bool {
	if s == nil || registration == "" {
		return false
	}
	r, ok := s.regs[provider]
	return ok && r.id == registration
}
