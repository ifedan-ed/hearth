package shares

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// ShareSettings is how a person takes what others share with them (Settings,
// Files). By default a share is in their files at once, as in Nextcloud;
// AddManually keeps each one under Files' Shared until they choose Add to
// My files.
type ShareSettings struct {
	AddManually bool `json:"addManually"`
}

// SettingsOf reads actor's share settings.
func (s *Service) SettingsOf(ctx context.Context, actor files.User) (ShareSettings, error) {
	manual, err := store.New(s.pool).ShareAddManually(ctx, actor.ID)
	return ShareSettings{AddManually: manual}, err
}

// SetSettings saves actor's share settings. Their mount table is dropped,
// so turning the manual way off places every waiting share on the next
// request (the web, WebDAV and sync clients alike); turning it on moves
// nothing already placed.
func (s *Service) SetSettings(ctx context.Context, actor files.User, in ShareSettings) (ShareSettings, error) {
	if err := store.New(s.pool).SetShareAddManually(ctx, store.SetShareAddManuallyParams{UserID: actor.ID, AddManually: in.AddManually}); err != nil {
		return ShareSettings{}, err
	}
	s.files.Invalidate(actor.ID)
	return in, nil
}
