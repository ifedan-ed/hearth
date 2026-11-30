// Package push sends Hearth's notifications to the phone app: straight to
// Apple's push service (APNs) for iPhones and through Firebase Cloud
// Messaging (FCM) for Android, never through a third party's relay.
//
// A phone registers its push token once it is signed in; the token is
// bound to that app session, so signing out (or the session ending any
// other way) stops the pushes. Each platform is on only when its settings
// are given (PUSH_APNS_*, PUSH_FCM_SERVICE_ACCOUNT_FILE); otherwise tokens
// are still kept and nothing is sent, as the start-up log says.
//
// Sending never holds up the request that made a notification: Push
// queues it for a few workers, and a full queue drops the push (the
// notification itself is stored and shows in the app either way).
package push

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/theming"
)

// Platforms and APNs environments, as stored and as the app sends them.
const (
	PlatformIOS     = "ios"
	PlatformAndroid = "android"
	// EnvProduction: App Store, TestFlight and ad hoc (EAS preview) builds.
	EnvProduction = "production"
	// EnvDevelopment: builds signed for development (the APNs sandbox).
	EnvDevelopment = "development"
)

// ErrUnregistered: the push service says the token is dead.
var ErrUnregistered = errors.New("push token unregistered")

// Message is one push.
type Message struct {
	Title string
	Body  string
	ID    int64
	Kind  string
	Link  string
	// Badge is the unread count shown on the app's icon.
	Badge int64
}

// Count is how a send went on one platform.
type Count struct {
	Sent   int `json:"sent"`
	Failed int `json:"failed"`
	// Off: devices of a platform whose sending is not set up.
	Off int `json:"off"`
}

// Report is how a send went, per platform.
type Report struct {
	IOS     Count `json:"ios"`
	Android Count `json:"android"`
}

// Deps is what the Service is built from. APNs and FCM nil: that platform
// is off.
type Deps struct {
	Pool     *pgxpool.Pool
	Sessions *session.Store
	Theming  *theming.Service
	APNs     *APNs
	FCM      *FCM
	Log      *slog.Logger
}

// Service keeps the devices and sends to them.
type Service struct {
	d     Deps
	queue chan job
	stop  context.CancelFunc
	wg    sync.WaitGroup
}

type job struct {
	userID int64
	n      notifications.Notification
}

// Queue size and workers: enough for bursts (a calendar invitation to a
// whole team), small enough that a stalled push service costs little.
const (
	queueSize = 1000
	workers   = 4
	// sendTimeout bounds one notification's sending to all its devices.
	sendTimeout = 30 * time.Second
)

// New makes the Service and starts its workers; Close stops them.
func New(d Deps) *Service {
	if d.APNs == nil {
		d.Log.Info("push: iPhone notifications off (PUSH_APNS_KEY_FILE, PUSH_APNS_KEY_ID, PUSH_APNS_TEAM_ID, PUSH_APNS_TOPIC not set)")
	} else {
		d.Log.Info("push: iPhone notifications on (APNs)", "topic", d.APNs.topic)
	}
	if d.FCM == nil {
		d.Log.Info("push: Android notifications off (PUSH_FCM_SERVICE_ACCOUNT_FILE not set)")
	} else {
		d.Log.Info("push: Android notifications on (FCM)", "project", d.FCM.project)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{d: d, queue: make(chan job, queueSize), stop: cancel}
	for range workers {
		s.wg.Add(1)
		go s.work(ctx)
	}
	return s
}

// Close stops the workers: pushes still queued are dropped (the
// notifications themselves are stored). The queue is never closed, so a
// notification made during shutdown cannot panic on it.
func (s *Service) Close() {
	s.stop()
	s.wg.Wait()
}

func (s *Service) work(ctx context.Context) {
	defer s.wg.Done()
	for {
		var j job
		select {
		case <-ctx.Done():
			return
		case j = <-s.queue:
		}
		c, cancel := context.WithTimeout(ctx, sendTimeout)
		m, err := s.message(c, j.userID, j.n)
		if err == nil {
			_, err = s.Send(c, j.userID, m)
		}
		cancel()
		if err != nil {
			s.d.Log.Warn("push failed", "user", j.userID, "err", err)
		}
	}
}

// Push queues a stored notification for the person's phones; it never
// waits (notifications.Pusher).
func (s *Service) Push(userID int64, n notifications.Notification) {
	select {
	case s.queue <- job{userID, n}:
	default:
		s.d.Log.Warn("push queue full; push dropped", "user", userID, "kind", n.Kind)
	}
}

// message makes a notification's push: the instance's name as the title
// (its theming), the subject as the text, the unread count as the badge.
func (s *Service) message(ctx context.Context, userID int64, n notifications.Notification) (Message, error) {
	e, err := s.d.Theming.Effective(ctx, 0)
	if err != nil {
		return Message{}, err
	}
	unread, err := store.New(s.d.Pool).CountUnreadNotifications(ctx, userID)
	if err != nil {
		return Message{}, err
	}
	return Message{Title: e.Name, Body: n.Subject, ID: n.ID, Kind: n.Kind, Link: n.Link, Badge: unread}, nil
}

// Test sends a test push to the person's own phones (the app's settings
// offer it, to prove push works end to end).
func (s *Service) Test(ctx context.Context, userID int64) (Report, error) {
	m, err := s.message(ctx, userID, notifications.Notification{Kind: "test", Subject: "Test notification"})
	if err != nil {
		return Report{}, err
	}
	return s.Send(ctx, userID, m)
}

// Send delivers m to every live device of a person now. Devices whose
// session ended, or whose token the push service calls dead, are deleted.
func (s *Service) Send(ctx context.Context, userID int64, m Message) (Report, error) {
	q := store.New(s.d.Pool)
	devs, err := q.ListPushDevices(ctx, userID)
	if err != nil {
		return Report{}, err
	}
	var r Report
	for _, d := range devs {
		alive, err := s.d.Sessions.Alive(ctx, d.SessionID)
		if err != nil {
			return r, err
		}
		if !alive {
			if err := q.DeletePushDeviceByToken(ctx, d.Token); err != nil {
				return r, err
			}
			continue
		}
		c := &r.Android
		if d.Platform == PlatformIOS {
			c = &r.IOS
		}
		var serr error
		switch {
		case d.Platform == PlatformIOS && s.d.APNs != nil && d.ApnsEnvironment != nil:
			serr = s.d.APNs.Send(ctx, *d.ApnsEnvironment, d.Token, m)
		case d.Platform == PlatformAndroid && s.d.FCM != nil:
			serr = s.d.FCM.Send(ctx, d.Token, m)
		default:
			c.Off++
			continue
		}
		switch {
		case serr == nil:
			c.Sent++
			_ = q.TouchPushDevice(ctx, d.ID)
		case errors.Is(serr, ErrUnregistered):
			c.Failed++
			if err := q.DeletePushDeviceByToken(ctx, d.Token); err != nil {
				return r, err
			}
		default:
			c.Failed++
			s.d.Log.Warn("push not delivered", "user", userID, "platform", d.Platform, "err", serr)
		}
	}
	return r, nil
}

// Token shapes: APNs tokens are hex (32 bytes today; Apple may lengthen
// them), FCM tokens are long URL-safe strings (20 to 4096 characters, the
// API's limits).
var (
	apnsToken = regexp.MustCompile(`^[0-9a-fA-F]{64,200}$`)
	fcmToken  = regexp.MustCompile(`^[A-Za-z0-9_:\-]+$`)
)

var errDevice = fault.New(400, "bad_device", "Unknown platform, environment or token")

// Register keeps a phone's push token for a person's app session. An
// iPhone must say which APNs environment its build uses; Android must not.
func (s *Service) Register(ctx context.Context, userID int64, sessionID, platform, token, env string) error {
	var envp *string
	switch platform {
	case PlatformIOS:
		if (env != EnvProduction && env != EnvDevelopment) || !apnsToken.MatchString(token) {
			return errDevice
		}
		envp = &env
	case PlatformAndroid:
		if env != "" || len(token) < 20 || len(token) > 4096 || !fcmToken.MatchString(token) {
			return errDevice
		}
	default:
		return errDevice
	}
	_, err := store.New(s.d.Pool).UpsertPushDevice(ctx, store.UpsertPushDeviceParams{UserID: userID, SessionID: sessionID,
		Platform: platform, Token: token, ApnsEnvironment: envp})
	return err
}

// Unregister forgets one of a person's tokens (the app does it when the
// person turns notifications off). Forgetting an unknown token is no error.
func (s *Service) Unregister(ctx context.Context, userID int64, token string) error {
	_, err := store.New(s.d.Pool).DeletePushDevice(ctx, store.DeletePushDeviceParams{UserID: userID, Token: token})
	return err
}

// ForgetSession forgets the phones of a session that just signed out.
func (s *Service) ForgetSession(ctx context.Context, sessionID string) error {
	return store.New(s.d.Pool).DeletePushDevicesOfSession(ctx, sessionID)
}
