package auth

import (
	"context"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Remote wipe (docs/plans/organisations.md, O9): an admin, or the person
// themselves, wipes a person's devices after one is lost. Every session
// ends (browsers and the phone and desktop apps), every sync device and
// app password is removed, and the apps' sessions are remembered as
// wiped: an app that comes back with its old token is answered 401
// device_wiped, and deletes Hearth's data on the device before anything
// else (the apps' side: hearth-native). A device that never comes online
// again is protected by its own encryption and lock.

// ErrDeviceWiped answers an app whose session was wiped.
var ErrDeviceWiped = fault.New(401, "device_wiped", "This device was wiped: sign in again")

// Wiped is what a wipe ended.
type Wiped struct {
	Sessions int `json:"sessions"`
	Apps     int `json:"apps"`
}

// WipeDevices wipes all of userID's devices, recorded as actor's doing.
func (s *Service) WipeDevices(ctx context.Context, actor audit.Actor, userID int64) (Wiped, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return Wiped{}, err
	}
	all, err := s.sessions.List(ctx, userID)
	if err != nil {
		return Wiped{}, err
	}
	var apps []string
	for _, sess := range all {
		if sess.App {
			apps = append(apps, sess.ID)
		}
	}
	// Remembered first: an app asking between the two steps is told to
	// wipe, never only signed out.
	if err := s.sessions.MarkWiped(ctx, apps); err != nil {
		return Wiped{}, err
	}
	// The app passwords go before the sync devices: EndSyncDevices tells
	// the mail server to make every mail program sign in again, and a
	// password still here then would be answered yes once more and
	// remembered there for minutes.
	q := store.New(s.pool)
	if err := q.DeleteAllAppPasswords(ctx, userID); err != nil {
		return Wiped{}, err
	}
	if err := s.EndSyncDevices(ctx, userID); err != nil {
		return Wiped{}, err
	}
	if err := s.EndSessions(ctx, userID, ""); err != nil {
		return Wiped{}, err
	}
	w := Wiped{Sessions: len(all), Apps: len(apps)}
	return w, audit.Record(ctx, q, actor, audit.DevicesWiped, target(row), map[string]any{"sessions": w.Sessions, "apps": w.Apps})
}
