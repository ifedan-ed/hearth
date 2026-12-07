package push

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"hearth/internal/db/store"
)

// Badge pushes: when a person's unread count drops (Mark all read on the
// web bell, or one notification read), their phones' app icons are told
// the new count by a silent push that shows and sounds nothing, so the
// icon does not keep saying "3" after everything was read elsewhere.
// Reads come in runs (a person going down the list), so a person's badge
// is sent once per badgeDelay at most, with the count as it is then.

// badgeDelay is how long a badge push waits for more reads to fold in.
// Short enough that the icon follows within seconds, long enough that a
// run of reads is one push.
const badgeDelay = 2 * time.Second

// Badge has the person's phones told their unread count shortly, once
// for a run of reads; it never waits (notifications.Pusher).
func (s *Service) Badge(userID int64) {
	s.badgeMu.Lock()
	defer s.badgeMu.Unlock()
	if s.badgeDue[userID] {
		return
	}
	s.badgeDue[userID] = true
	time.AfterFunc(s.badgeDelay, func() {
		// Taken off before the job runs: a read after the count is read
		// for this push makes another.
		s.badgeMu.Lock()
		delete(s.badgeDue, userID)
		s.badgeMu.Unlock()
		select {
		case s.queue <- job{userID: userID, badge: true}:
		default:
			s.d.Log.Warn("push queue full; badge push dropped", "user", userID)
		}
	})
}

// SendBadge tells every live alert device of a person their unread count
// now (the count read at sending, so a coalesced push is current).
func (s *Service) SendBadge(ctx context.Context, userID int64) (Report, error) {
	n, err := store.New(s.d.Pool).CountUnreadNotifications(ctx, userID)
	if err != nil {
		return Report{}, err
	}
	return s.send(ctx, userID, KindAlert, func(d device) error {
		if d.ios {
			return s.d.APNs.SendBadge(ctx, d.env, d.token, n)
		}
		return s.d.FCM.SendBadge(ctx, d.token, n)
	})
}

// SendBadge sets one iPhone's app icon badge: an aps dictionary with the
// badge alone, which iOS applies without showing or sounding anything.
// Apple's push type for a badge is alert (background is only for
// content-available pushes, and may carry no badge); priority 5, as
// Apple asks of a push with no alert or sound, and one collapse id, so
// a phone that was off gets only the latest count.
func (a *APNs) SendBadge(ctx context.Context, env, device string, n int64) error {
	host, ok := a.hosts[env]
	if !ok {
		return errors.New("apns: unknown environment " + env)
	}
	var p struct {
		APS struct {
			Badge int64 `json:"badge"`
		} `json:"aps"`
	}
	p.APS.Badge = n
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return a.post(ctx, host, device, apnsHeaders{topic: a.topic, pushType: "alert", priority: "5", collapseID: "badge"}, body)
}

// SendBadge gives one Android device its unread count as a data message
// alone (kind "badge"; Android sets a launcher count only with a shown
// notification, so the app applies it), at normal priority: nothing
// needs to wake a phone in Doze for it. One collapse key, so only the
// latest count waits for a phone that was off.
func (f *FCM) SendBadge(ctx context.Context, device string, n int64) error {
	var msg struct {
		Message struct {
			Token   string            `json:"token"`
			Data    map[string]string `json:"data"`
			Android struct {
				Priority    string `json:"priority"`
				CollapseKey string `json:"collapse_key"`
			} `json:"android"`
		} `json:"message"`
	}
	msg.Message.Token = device
	msg.Message.Data = map[string]string{"kind": "badge", "badge": strconv.FormatInt(n, 10)}
	msg.Message.Android.Priority, msg.Message.Android.CollapseKey = "normal", "badge"
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return f.post(ctx, body)
}
