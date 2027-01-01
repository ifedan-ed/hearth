package push

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

// Kinds of push token (push_devices.kind): alert tokens get notifications,
// voip tokens get calls (Hearth Talk's PushKit token on an iPhone, its FCM
// token on Android, which gets Talk's new messages too), chat tokens get
// Talk's new messages on an iPhone (Hearth Talk's APNs alert token).
const (
	KindAlert = "alert"
	KindVoIP  = "voip"
	KindChat  = "chat"
)

// Call states a call push says.
const (
	// CallRing: a call started; the phone shows the system's call screen.
	CallRing = "ring"
	// CallAnswered: the person answered or declined on another device;
	// stop ringing, no missed call.
	CallAnswered = "answered"
	// CallEnd: the call ended unanswered; stop ringing.
	CallEnd = "end"
)

// Call is one call push: which room's call, who calls, and what happened.
// It carries no key: the app joins the call and opens its key from the
// room's sealed notice, as every client does (Hearth's docs/talk-format.md,
// "Calls").
type Call struct {
	Room int64 `json:"room"`
	Call int64 `json:"call"`
	// Caller is the name the phone shows: the group's, or in a chat of two
	// the person's. Every state says it.
	Caller string `json:"caller,omitempty"`
	Video  bool   `json:"video,omitempty"`
	State  string `json:"state"`
	// But is the app session of the phone that answered or declined: it
	// knows, so its push is left out (never sent to the phone itself). iOS
	// makes an app show a call for every VoIP push, and one told of its own
	// answer showed a second incoming call over the call it was in.
	But string `json:"-"`
	// Between as in ChatMessage.
	Between bool `json:"-"`
	// Account as in Message, beside the call in the push.
	Account int64 `json:"-"`
}

var errNoVoIP = errors.New("apns: no VoIP topic (PUSH_APNS_VOIP_TOPIC)")

// SendCall delivers a call push to one iPhone's PushKit token: push type
// voip on the VoIP topic, so iOS wakes the app to report the call to
// CallKit even when it is closed. Never an alert: iOS shows the call.
func (a *APNs) SendCall(ctx context.Context, env, device string, c Call) error {
	if a.voipTopic == "" {
		return errNoVoIP
	}
	host, ok := a.hosts[env]
	if !ok {
		return errors.New("apns: unknown environment " + env)
	}
	body, err := json.Marshal(struct {
		APS     struct{} `json:"aps"`
		Call    Call     `json:"call"`
		Account int64    `json:"account"`
	}{Call: c, Account: c.Account})
	if err != nil {
		return err
	}
	return a.post(ctx, host, device, apnsHeaders{topic: a.voipTopic, pushType: "voip", priority: "10"}, body)
}

// callTTL: an FCM call message older than a ring is worth nothing.
const callTTL = "30s"

// SendCall delivers a call push to one Android device as a data message
// alone (the app shows the call through ConnectionService, not as a
// notification), at high priority so a phone in Doze wakes for it.
func (f *FCM) SendCall(ctx context.Context, device string, c Call) error {
	var msg struct {
		Message struct {
			Token   string            `json:"token"`
			Data    map[string]string `json:"data"`
			Android struct {
				Priority string `json:"priority"`
				TTL      string `json:"ttl"`
			} `json:"android"`
		} `json:"message"`
	}
	msg.Message.Token = device
	msg.Message.Data = map[string]string{"kind": "call", "room": strconv.FormatInt(c.Room, 10),
		"call": strconv.FormatInt(c.Call, 10), "caller": c.Caller, "video": strconv.FormatBool(c.Video), "state": c.State,
		"account": strconv.FormatInt(c.Account, 10)}
	msg.Message.Android.Priority, msg.Message.Android.TTL = "high", callTTL
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return f.post(ctx, body)
}

// Call queues a call push to people's VoIP tokens; it never waits (Talk
// calls it while answering a request).
func (s *Service) Call(users []int64, c Call) {
	for _, u := range users {
		s.enqueue(job{userID: u, call: &c}, "call")
	}
}

// SendCall delivers a call push to every live VoIP token of a person now
// (but those of the session c.But),
// and the call's state to their browsers (web.go, callMessage).
func (s *Service) SendCall(ctx context.Context, userID int64, c Call) (Report, error) {
	c.Account = userID
	r, err := s.send(ctx, userID, KindVoIP, "", func(d device) error {
		if c.But != "" && d.session == c.But || c.Between && !d.talkServers {
			return errLeftOut
		}
		if d.ios {
			return s.d.APNs.SendCall(ctx, d.env, d.token, c)
		}
		return s.d.FCM.SendCall(ctx, d.token, c)
	})
	m, o := callMessage(c)
	if _, werr := s.SendWeb(ctx, userID, []WebMessage{m}, o); err == nil {
		err = werr
	}
	return r, err
}
