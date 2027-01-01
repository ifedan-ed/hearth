// Package push sends Hearth's notifications to the phone app, and Talk's
// calls to the Hearth Talk app (call.go): straight to Apple's push service
// (APNs) for iPhones and through Firebase Cloud Messaging (FCM) for
// Android, never through a third party's relay. Browsers get the same
// notifications, new mail and calls by Web Push (web.go, webpush.go).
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
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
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
	// Account is the number of the account it is for, as in every push to
	// a phone: an app signed into another one by now (the first signed out
	// while Hearth was out of reach) leaves it out. Never a name.
	Account int64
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
	// Web is browsers' Web Push (PUSH_WEB_VAPID_*); nil: browsers get none.
	Web *Web
	Log *slog.Logger
}

// Service keeps the devices and sends to them.
type Service struct {
	d     Deps
	queue chan job
	stop  context.CancelFunc
	wg    sync.WaitGroup
	// badgeDue: people with a badge push waiting to fold in more reads
	// (badge.go); badgeDelay is badge.go's, shorter in tests.
	badgeMu    sync.Mutex
	badgeDue   map[int64]bool
	badgeDelay time.Duration
	// chatDue: chats with a new-message notification waiting to fold in
	// more messages, per person (chat.go); chatDelay is chat.go's.
	chatMu    sync.Mutex
	chatDue   map[chatKey]*chatBurst
	chatDelay time.Duration
	// chatShown: chats whose new messages were pushed to a person's Talk
	// phones and not read since (chat.go, ChatRead); kept in memory: after
	// a restart the app clears what it shows when the chat is opened.
	chatShown map[chatKey]bool
}

// job is one queued push: a notification, a call when call is set, a
// chat's new messages or their reading for Talk's phones when chat is, the
// person's unread count alone when badge is, or messages for browsers
// alone when web is (new mail, a chat's new messages).
type job struct {
	userID  int64
	n       notifications.Notification
	call    *Call
	chat    *ChatPush
	badge   bool
	web     []WebMessage
	webOpts webSend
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
	if d.Web == nil {
		d.Log.Info("push: browser notifications off (PUSH_WEB_VAPID_PUBLIC_KEY, PUSH_WEB_VAPID_PRIVATE_KEY, PUSH_WEB_VAPID_SUBJECT not set)")
	} else {
		d.Log.Info("push: browser notifications on (Web Push)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{d: d, queue: make(chan job, queueSize), stop: cancel, badgeDue: map[int64]bool{}, badgeDelay: badgeDelay,
		chatDue: map[chatKey]*chatBurst{}, chatDelay: chatDelay, chatShown: map[chatKey]bool{}}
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
		var err error
		switch {
		case j.call != nil:
			_, err = s.SendCall(c, j.userID, *j.call)
		case j.chat != nil:
			_, err = s.SendChat(c, j.userID, *j.chat)
		case j.badge:
			_, err = s.SendBadge(c, j.userID)
		case j.web != nil:
			_, err = s.SendWeb(c, j.userID, j.web, j.webOpts)
		default:
			var m Message
			if m, err = s.message(c, j.userID, j.n); err == nil {
				_, err = s.Send(c, j.userID, m)
				if terr := s.tellTalk(c, j.userID, j.n); err == nil {
					err = terr
				}
				if _, werr := s.SendWeb(c, j.userID, []WebMessage{bellMessage(m.Title, j.n)}, webSend{ttl: ttlNews, urgency: "normal"}); err == nil {
					err = werr
				}
			}
		}
		cancel()
		if err != nil {
			s.d.Log.Warn("push failed", "user", j.userID, "err", err)
		}
	}
}

// Push queues a stored notification for the person's phones and
// browsers; it never waits (notifications.Pusher).
func (s *Service) Push(userID int64, n notifications.Notification) {
	s.enqueue(job{userID: userID, n: n}, n.Kind)
}

// enqueue queues a job without waiting: a full queue drops it (what it
// tells is stored, or shows in the open app, either way).
func (s *Service) enqueue(j job, what string) {
	select {
	case s.queue <- j:
	default:
		s.d.Log.Warn("push queue full; push dropped", "user", j.userID, "kind", what)
	}
}

// message makes a notification's push: the instance's name as the title
// (its theming), the subject as the text, the unread count as the badge.
func (s *Service) message(ctx context.Context, userID int64, n notifications.Notification) (Message, error) {
	e, err := s.d.Theming.Effective(ctx, 0)
	if err != nil {
		return Message{}, err
	}
	unread, err := store.New(s.d.Pool).CountUnreadNotifications(ctx, store.CountUnreadNotificationsParams{UserID: userID, Without: s.HiddenInApps(ctx, userID)})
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

// Send delivers m to every live alert device of a person now: their phones'
// Hearth apps. Talk's own notifications are left out there for a person
// with Hearth Talk (TalkOn).
func (s *Service) Send(ctx context.Context, userID int64, m Message) (Report, error) {
	if m.Kind == notifications.KindTalk {
		// When it cannot be told, the alert goes: two are better than none.
		if on, err := s.TalkOn(ctx, userID); err == nil && on {
			return Report{}, nil
		}
	}
	m.Account = userID
	return s.send(ctx, userID, KindAlert, "", func(d device) error {
		if d.ios {
			return s.d.APNs.Send(ctx, d.env, d.token, m)
		}
		return s.d.FCM.Send(ctx, d.token, m)
	})
}

// TalkOn says whether a person has Hearth Talk on any phone: a live token
// for calls that this server can push to. Talk's notifications are then
// Talk's alone (Maintainer, 2026-12-22: "Hearth has no business with this"):
// the Hearth phone apps get no push of them, do not list them and do not
// count them. Signed out of Talk, its session over or its token dead, the
// Hearth apps have them again, so nobody misses calls altogether. The web,
// which Talk is part of, always shows them.
func (s *Service) TalkOn(ctx context.Context, userID int64) (bool, error) {
	devs, err := store.New(s.d.Pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: userID, Kind: KindVoIP})
	if err != nil {
		return false, err
	}
	for _, d := range devs {
		ios := d.Platform == PlatformIOS
		if !s.on(ios, KindVoIP) || (ios && d.ApnsEnvironment == nil) {
			continue
		}
		if alive, err := s.d.Sessions.Alive(ctx, d.SessionID); err != nil || alive {
			return alive, err
		}
	}
	return false, nil
}

// HiddenInApps gives the kinds of notification the Hearth phone apps leave
// out for a person (TalkOn); none when it cannot be told.
func (s *Service) HiddenInApps(ctx context.Context, userID int64) []string {
	if on, err := s.TalkOn(ctx, userID); err != nil || !on {
		return []string{}
	}
	return []string{notifications.KindTalk}
}

// tellTalk gives Hearth Talk's phones a notification of Talk's that is no
// call (new replies in a thread, a reminder), as the chat's: a call rings
// there by itself.
func (s *Service) tellTalk(ctx context.Context, userID int64, n notifications.Notification) error {
	path, ok := strings.CutPrefix(n.Link, "/talk/r/")
	if !ok || n.Kind != notifications.KindTalk || isCall(n.Kind, n.Subject) {
		return nil
	}
	path, _, _ = strings.Cut(path, "?")
	room, err := strconv.ParseInt(path, 10, 64)
	if err != nil {
		return nil
	}
	s.chatMu.Lock()
	s.chatShown[chatKey{userID, room}] = true
	s.chatMu.Unlock()
	_, err = s.SendChat(ctx, userID, ChatPush{Room: room, Title: "Talk", Body: n.Subject})
	return err
}

// device is one registered phone as a send sees it.
type device struct {
	ios   bool
	env   string
	token string
	// session is the app session that registered it.
	session string
	// talkServers: its app reads Encrypted chats between servers.
	talkServers bool
}

// errLeftOut is what deliver gives for a device this push is not for: it
// counts as neither sent nor failed.
var errLeftOut = errors.New("push: not for this device")

// send runs deliver for every live device of a person of one kind (alert,
// voip or chat), on the platforms set up for that kind; platform, when
// not empty, keeps to that platform's devices alone (Talk's Android token
// is a voip one and carries its messages too: chat.go). Devices whose
// session ended, or whose token the push service calls dead, are deleted.
func (s *Service) send(ctx context.Context, userID int64, kind, platform string, deliver func(device) error) (Report, error) {
	q := store.New(s.d.Pool)
	devs, err := q.ListPushDevices(ctx, store.ListPushDevicesParams{UserID: userID, Kind: kind})
	if err != nil {
		return Report{}, err
	}
	var r Report
	for _, d := range devs {
		if platform != "" && d.Platform != platform {
			continue
		}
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
		ios := d.Platform == PlatformIOS
		c := &r.Android
		if ios {
			c = &r.IOS
		}
		if !s.on(ios, kind) || (ios && d.ApnsEnvironment == nil) {
			c.Off++
			continue
		}
		env := ""
		if d.ApnsEnvironment != nil {
			env = *d.ApnsEnvironment
		}
		serr := deliver(device{ios: ios, env: env, token: d.Token, session: d.SessionID, talkServers: d.TalkServers})
		switch {
		case errors.Is(serr, errLeftOut):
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
			s.d.Log.Warn("push not delivered", "user", userID, "platform", d.Platform, "kind", kind, "err", serr)
		}
	}
	return r, nil
}

// on reports whether a platform sends pushes of a kind: Apple's calls and
// Talk's messages need the VoIP topic besides the key (Talk's own topic
// is named from it: chat.go).
func (s *Service) on(ios bool, kind string) bool {
	if ios {
		return s.d.APNs != nil && (kind == KindAlert || s.d.APNs.voipTopic != "")
	}
	return s.d.FCM != nil
}

// Token shapes: APNs tokens are hex (32 bytes today; Apple may lengthen
// them), FCM tokens are long URL-safe strings (20 to 4096 characters, the
// API's limits).
var (
	apnsToken = regexp.MustCompile(`^[0-9a-fA-F]{64,200}$`)
	fcmToken  = regexp.MustCompile(`^[A-Za-z0-9_:\-]+$`)
)

var errDevice = fault.New(400, "bad_device", "Unknown platform, environment, kind or token")

// Register keeps a phone's push token of a kind (alert, voip or chat) for
// a person's app session. An iPhone must say which APNs environment its
// build uses; Android must not. A chat token is an iPhone's alone: Talk's
// Android token is its voip one, which carries its messages too.
// talkServers: the app reads Encrypted chats between servers. phoneKey is
// the phone's own secret (mayTake), empty from an app that has none.
func (s *Service) Register(ctx context.Context, userID int64, sessionID, platform, token, env, kind string, talkServers bool, phoneKey string) error {
	if (kind != KindAlert && kind != KindVoIP && kind != KindChat) || (kind == KindChat && platform != PlatformIOS) {
		return errDevice
	}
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
	var key []byte
	if phoneKey != "" {
		sum := sha256.Sum256([]byte(phoneKey))
		key = sum[:]
	}
	q := store.New(s.d.Pool)
	if err := s.mayTake(ctx, q, userID, token, key); err != nil {
		return err
	}
	before, err := q.PushDeviceByToken(ctx, token)
	if err != nil {
		return err
	}
	_, err = q.UpsertPushDevice(ctx, store.UpsertPushDeviceParams{UserID: userID, SessionID: sessionID,
		Platform: platform, Token: token, ApnsEnvironment: envp, Kind: kind, TalkServers: talkServers, PhoneKey: key})
	if err == nil && kind == KindVoIP && len(before) == 0 {
		// Talk is new on this phone: the Hearth apps let go of what is
		// Talk's (TalkOn), their icon's count with it.
		s.Badge(userID)
	}
	return err
}

// errTokenTaken: the token is another person's, whose app session that
// registered it is still signed in.
var errTokenTaken = fault.Conflict("push_token_taken", "This phone's notifications belong to another account that is still signed in on it")

// mayTake says whether userID may register token. A token another
// account registered moves only once the session that registered it has
// ended (signed out, expired, ended from Sessions): a phone handed to
// someone else, signed in again. While that session lives, the token is
// refused rather than moved, so nobody who learns a phone's token can
// silence its owner's notifications by registering it as theirs.
//
// The same phone may: somebody signed out there while Hearth was out of
// reach, so their session lives on here. The phone proves it with the
// secret it registered the token with (key, its SHA-256), which the app
// makes once and keeps through sign-outs. A token registered without one
// waits for its session's end, as before.
func (s *Service) mayTake(ctx context.Context, q *store.Queries, userID int64, token string, key []byte) error {
	rows, err := q.PushDeviceByToken(ctx, token)
	if err != nil || len(rows) == 0 || rows[0].UserID == userID {
		return err
	}
	if len(key) > 0 && subtle.ConstantTimeCompare(key, rows[0].PhoneKey) == 1 {
		return nil
	}
	alive, err := s.d.Sessions.Alive(ctx, rows[0].SessionID)
	if err != nil {
		return err
	}
	if alive {
		return errTokenTaken
	}
	return nil
}

// Unregister forgets one of a person's tokens (the app does it when the
// person turns notifications off). Forgetting an unknown token is no error.
func (s *Service) Unregister(ctx context.Context, userID int64, token string) error {
	_, err := store.New(s.d.Pool).DeletePushDevice(ctx, store.DeletePushDeviceParams{UserID: userID, Token: token})
	return err
}

// ForgetSession forgets the phones and browsers of a session that just
// signed out.
func (s *Service) ForgetSession(ctx context.Context, sessionID string) error {
	q := store.New(s.d.Pool)
	if err := q.DeletePushDevicesOfSession(ctx, sessionID); err != nil {
		return err
	}
	return q.DeleteWebPushSubscriptionsOfSession(ctx, sessionID)
}
