package signing

import (
	"context"
	"errors"
	"fmt"

	"hearth/internal/notifications"
)

// What an admin is told, and the senders after, when PDF and signing are
// switched off for the server (appswitch.Waiting; Administration, Apps).
// The requests stay as they are: their links say they are not available
// and work again once the app is on.

// requests is a count in words.
func requests(n int64) string {
	if n == 1 {
		return "1 signing request"
	}
	return fmt.Sprintf("%d signing requests", n)
}

// StillOpen says how many requests wait for a signature.
func (s *Service) StillOpen(ctx context.Context) (string, error) {
	rows, err := s.q.OpenSignRequests(ctx)
	if err != nil {
		return "", err
	}
	var n int64
	for _, r := range rows {
		n += r.Open
	}
	switch n {
	case 0:
		return "", nil
	case 1:
		return "1 signing request still waits for a signature; its sender is told", nil
	}
	return requests(n) + " still wait for signatures; their senders are told", nil
}

// TellOff tells each sender in the bell. Of the server's kind and without
// a link: Signing's own are hidden while it is off, and its pages gone.
func (s *Service) TellOff(ctx context.Context) error {
	rows, err := s.q.OpenSignRequests(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rows {
		announce, err := s.d.Notes.Notify(ctx, nil, r.OwnerID, notifications.KindServer,
			"Signing was turned off on this server: nobody can sign "+requests(r.Open)+" of yours until it is on again", "")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		announce()
	}
	return errors.Join(errs...)
}
