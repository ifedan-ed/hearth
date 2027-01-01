package talk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/publink"
)

// Phone dial-in to meetings (docs/plans/talk-livekit.md, "Phone dial-in").
//
// A telephone provider's SIP trunk sends calls to the deployment's numbers
// to LiveKit's SIP service (livekit-sip). One dispatch rule, which Hearth
// keeps in LiveKit (EnsureDialIn), puts each caller alone in a waiting
// room of their own (DialRoomPrefix) under an identity that is a hash of
// their number, named "Phone" and its last four digits: the number itself
// never reaches LiveKit's rooms or Hearth. Hearth's dial-in agent
// (dialin/, a program of its own) joins that room, asks for the meeting's
// PIN and sends what the caller keyed in here (DialInPin). The right PIN
// makes the caller a guest of the meeting who knocks in its lobby like any
// other (lobby.go); the agent knocks for them every few seconds
// (DialInWait), and once someone lets them in it is handed a token for
// the meeting's call under the guest's identity, and carries the caller's
// voice into the call and the call's voices back. So the call sees a guest
// named "Phone ···1234", and webhooks, the sweep and the lobby need
// nothing of their own for phones.
//
// LiveKit's own PIN prompt is not used: it gives one try per call and
// never tells Hearth of a wrong one, so wrong tries could not be counted.
// The one control is here: each caller (by the hash of their number) has
// DialInTries PIN tries an hour; a withheld number is one caller.

// DialRoomPrefix starts the name of every dial-in waiting room
// ("hearth-dial_1234_<random>", LiveKit's individual dispatch).
const DialRoomPrefix = "hearth-dial"

// DialInSyncKind is the job that keeps LiveKit's SIP settings for
// dial-in as the deployment's (EnsureDialIn), each minute.
const DialInSyncKind = "talk.dialin_sync"

// dialInName names the trunk and the dispatch rule Hearth keeps in
// LiveKit, so it finds its own among any others.
const dialInName = "hearth-dialin"

// DialInTries and DialInWindow: PIN tries per caller.
const (
	DialInTries  = 10
	DialInWindow = time.Hour
)

// pinDigits is a PIN's length: a billion PINs for the meetings open at
// once, against DialInTries guesses an hour per number.
const pinDigits = 9

// ErrDialInOff: this server has no dial-in.
var ErrDialInOff = fault.New(404, "talk_dialin_off", "Dial-in is not on for this server")

// DialNumber is a number to dial in on, with what it is shown as
// (Administration > Talk, dialin_settings.go).
type DialNumber struct {
	Label  string `json:"label"`
	Number string `json:"number"`
}

// DialIn is how to join a meeting by phone: the numbers and the PIN.
type DialIn struct {
	Numbers []DialNumber `json:"numbers"`
	Pin     string       `json:"pin"`
}

// meetingPin gives a meeting's PIN, drawing one the first time: a new
// meeting, or one made before dial-in. "" for a meeting that ended.
func (s *Service) meetingPin(ctx context.Context, q *store.Queries, meeting int64) (string, error) {
	for range 8 {
		pin, err := q.TalkMeetingPin(ctx, store.TalkMeetingPinParams{MeetingID: meeting, Pin: newPin()})
		if err == nil {
			return pin, nil
		}
		if !db.NotFound(err) {
			return "", err
		}
		// Nothing: the PIN drawn is another open meeting's, two asked at
		// once, or the meeting ended. Ended is asked for once more below.
		if open, err := q.TalkMeetingOpen(ctx, meeting); err != nil || !open {
			return "", err
		}
	}
	return "", errors.New("talk: no free meeting PIN")
}

// newPin draws pinDigits random digits.
func newPin() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000_000))
	if err != nil {
		panic(err) // crypto/rand does not fail
	}
	return fmt.Sprintf("%0*d", pinDigits, n.Int64())
}

// dialInOf is the meeting's dial-in for its page and invitations; nil
// without dial-in or once it ended.
func (s *Service) dialInOf(ctx context.Context, q *store.Queries, meeting int64) (*DialIn, error) {
	set, err := s.dialIn(ctx)
	if err != nil || !set.On() {
		return nil, err
	}
	pin, err := s.meetingPin(ctx, q, meeting)
	if err != nil || pin == "" {
		return nil, err
	}
	return &DialIn{Numbers: set.Numbers, Pin: pin}, nil
}

// MeetingDialIn is the line that tells invitations how to join a meeting
// by phone ("" without dial-in, or for a token that is no open meeting).
func (s *Service) MeetingDialIn(ctx context.Context, token string) string {
	if set, err := s.dialIn(ctx); err != nil || !set.On() {
		return ""
	}
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil || meetingProvider(m) != "" {
		return ""
	}
	d, err := s.dialInOf(ctx, q, m.ID)
	if err != nil || d == nil {
		if err != nil {
			s.d.Log.Warn("talk: meeting's PIN not given", "err", err)
		}
		return ""
	}
	return DialInLine(*d)
}

// DialInLine is a meeting's dial-in as one line of text: "Join by phone:
// +1 555 0100 (United States) or ..., PIN 123 456 789 then #".
func DialInLine(d DialIn) string {
	nums := make([]string, len(d.Numbers))
	for i, n := range d.Numbers {
		nums[i] = n.Number + " (" + n.Label + ")"
	}
	return "Join by phone: " + strings.Join(nums, " or ") + ", PIN " + GroupPin(d.Pin) + " then #"
}

// GroupPin writes a PIN in threes, as it is read aloud.
func GroupPin(pin string) string {
	var b strings.Builder
	for i, r := range pin {
		if i > 0 && i%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// What the dial-in agent is told about a caller (DialInPin, DialInWait).
const (
	// DialWrong: not a PIN of an open meeting; the caller may try again.
	DialWrong = "wrong"
	// DialBlocked: the caller used up their tries; the agent says so
	// and hangs up.
	DialBlocked = "blocked"
	// DialWaiting: in the meeting's lobby, waiting to be let in.
	DialWaiting = "waiting"
	// DialLetIn: let in (or the door is open): Join carries the call.
	DialLetIn = "in"
	// DialRefused: someone in the meeting turned them away.
	DialRefused = "refused"
	// DialEnded: the meeting is over (or the waiting room is not one
	// Hearth knows).
	DialEnded = "ended"
)

// DialInReply is the agent's answer about a caller: the state, and with
// DialLetIn the call to join as the caller's guest.
type DialInReply struct {
	State string   `json:"state"`
	Join  *Joining `json:"join,omitempty"`
}

// DialInRequest is what the agent sends about a caller: the waiting room
// and the identity LiveKit gave them, the name it shows ("Phone 1234"),
// and the digits keyed in (DialInPin only).
type DialInRequest struct {
	Room     string `json:"room"`
	Identity string `json:"identity"`
	Name     string `json:"name"`
	Pin      string `json:"pin,omitempty"`
}

// readDialIn checks a request of the dial-in agent (signed with LiveKit's
// key pair, as webhooks are) and reads it.
func (s *Service) readDialIn(ctx context.Context, auth string, body []byte) (DialInRequest, error) {
	if set, err := s.dialIn(ctx); err != nil {
		return DialInRequest{}, err
	} else if !set.On() {
		return DialInRequest{}, ErrDialInOff
	}
	if !s.d.LiveKit.signed(auth, body) {
		return DialInRequest{}, ErrBadHook
	}
	var r DialInRequest
	if err := json.Unmarshal(body, &r); err != nil || !strings.HasPrefix(r.Room, DialRoomPrefix+"_") || len(r.Room) > 200 ||
		!strings.HasPrefix(r.Identity, "sip_") || len(r.Identity) > 68 {
		return DialInRequest{}, fault.Invalid("talk_bad_dialin", "Not a dial-in caller")
	}
	return r, nil
}

// DialInPin is the agent sending the PIN a caller keyed in. The caller's
// try counts first (DialInTries an hour); a PIN of an open meeting makes
// them that meeting's guest, named by their number's last digits, who
// knocks in its lobby, or comes straight in when the door is open.
func (s *Service) DialInPin(ctx context.Context, auth string, body []byte) (DialInReply, error) {
	r, err := s.readDialIn(ctx, auth, body)
	if err != nil {
		return DialInReply{}, err
	}
	ok, err := publink.NewLimiterOf(s.d.KV, "talkdialin", DialInTries, DialInWindow).Allow(ctx, r.Identity)
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: dial-in try not counted", "err", err)
	}
	if !ok {
		return DialInReply{State: DialBlocked}, nil
	}
	q := store.New(s.d.Pool)
	m, err := q.TalkMeetingByPin(ctx, r.Pin)
	if db.NotFound(err) || (err == nil && m.RoomID == nil) {
		return DialInReply{State: DialWrong}, nil
	}
	if err != nil {
		return DialInReply{}, err
	}
	name := PhoneName(r.Name)
	var guest int64
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// A phone guest has no token of its own: the hash is of random
		// bytes nobody holds, so no browser can be them.
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		g, err := q.TalkGuestAdd(ctx, store.TalkGuestAddParams{RoomID: *m.RoomID, Name: name, TokenHash: guestHash(string(raw)), Link: m.Token})
		if err != nil {
			return err
		}
		guest = g.ID
		return q.TalkDialInAdd(ctx, store.TalkDialInAddParams{RoomID: *m.RoomID, Identity: r.Identity, GuestID: guest, WaitRoom: r.Room})
	})
	if err != nil {
		return DialInReply{}, err
	}
	return s.dialInKnock(ctx, m.Token, Visitor{Guest: guest, Name: name})
}

// DialInWait is the agent knocking for a waiting caller, every few
// seconds: still waiting, let in (with the call to join), turned away, or
// the meeting gone.
func (s *Service) DialInWait(ctx context.Context, auth string, body []byte) (DialInReply, error) {
	r, err := s.readDialIn(ctx, auth, body)
	if err != nil {
		return DialInReply{}, err
	}
	w, err := store.New(s.d.Pool).TalkDialInWaiting(ctx, store.TalkDialInWaitingParams{WaitRoom: r.Room, Identity: r.Identity})
	if db.NotFound(err) {
		return DialInReply{State: DialEnded}, nil
	}
	if err != nil {
		return DialInReply{}, err
	}
	return s.dialInKnock(ctx, w.Token, Visitor{Guest: w.GuestID, Name: w.Name})
}

// dialInKnock knocks for a phone guest, as the waiting page does for a
// browser's (MeetingCall): the call to join once they may.
func (s *Service) dialInKnock(ctx context.Context, token string, v Visitor) (DialInReply, error) {
	j, err := s.MeetingCall(ctx, token, v, false)
	switch {
	case err == nil:
		return DialInReply{State: DialLetIn, Join: &j}, nil
	case errors.Is(err, ErrLobby):
		return DialInReply{State: DialWaiting}, nil
	case errors.Is(err, ErrTurnedAway), errors.Is(err, ErrLocked):
		return DialInReply{State: DialRefused}, nil
	case errors.Is(err, ErrMeetingEnded), errors.Is(err, ErrNoMeeting):
		return DialInReply{State: DialEnded}, nil
	}
	return DialInReply{}, err
}

// PhoneName is how a phone caller is shown: "Phone ···1234" from the
// name LiveKit's SIP service gives them ("Phone 1234", the last four
// digits of their number), or "Phone" when it gave none.
func PhoneName(lk string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, lk)
	if n := utf8.RuneCountInString(digits); n > 4 {
		digits = digits[n-4:]
	}
	if digits == "" {
		return "Phone"
	}
	return "Phone ···" + digits
}

// EnsureDialIn keeps LiveKit's SIP settings as the deployment's: one
// inbound trunk for the numbers that takes calls only from the provider's
// addresses, and one dispatch rule that puts each caller alone in a
// waiting room under a hash of their number. Run by the job
// DialInSyncKind each minute, so a LiveKit whose Redis was emptied
// is set up again and a changed number or address is taken. An empty
// settings row asks to remove the trunk, even after a restart. No row
// means off with nothing to remove, so LiveKit need not offer SIP.
func (s *Service) EnsureDialIn(ctx context.Context) error {
	if s.d.LiveKit == nil {
		return nil
	}
	// Bound the whole reconciliation, including waiting for the row.
	// Each LiveKit request otherwise gets a separate timeout.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Only the settings writer and this job lock the row. Keep the
	// lock through the bounded LiveKit calls so an older job cannot
	// remove a newly enabled trunk or put back one just disabled.
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		row, err := q.TalkDialInForSync(ctx)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		set, err := decodeDialIn(row.Numbers, row.TrunkAddresses)
		if err != nil {
			return err
		}
		if set.On() {
			return s.syncSIP(ctx, &sipTrunk{Name: dialInName, Numbers: dialNumbers(set.Numbers), AllowedAddresses: set.TrunkAddresses})
		}
		if err := s.syncSIP(ctx, nil); err != nil {
			return err
		}
		return q.TalkDialInCleared(ctx)
	})
}

// syncSIP makes Hearth's SIP settings in LiveKit the trunk wanted and its
// dispatch rule, or none of either (want nil). Others' trunks and rules
// (another name) are left alone.
func (s *Service) syncSIP(ctx context.Context, want *sipTrunk) error {
	lk := s.d.LiveKit
	var trunks struct {
		Items []sipTrunk `json:"items"`
	}
	if err := lk.sip(ctx, "ListSIPInboundTrunk", map[string]any{}, &trunks); err != nil {
		return err
	}
	var rules struct {
		Items []sipRule `json:"items"`
	}
	if err := lk.sip(ctx, "ListSIPDispatchRule", map[string]any{}, &rules); err != nil {
		return err
	}
	trunk := ""
	for _, t := range trunks.Items {
		if t.Name != dialInName {
			continue
		}
		if trunk == "" && want != nil && t.same(*want) {
			trunk = t.ID
			continue
		}
		if err := lk.sip(ctx, "DeleteSIPTrunk", map[string]string{"sip_trunk_id": t.ID}, nil); err != nil {
			return err
		}
	}
	if trunk == "" && want != nil {
		var made sipTrunk
		if err := lk.sip(ctx, "CreateSIPInboundTrunk", map[string]any{"trunk": want}, &made); err != nil {
			return err
		}
		trunk = made.ID
	}
	rule := ""
	for _, r := range rules.Items {
		if r.Name != dialInName {
			continue
		}
		if rule == "" && want != nil && r.fits(trunk) {
			rule = r.ID
			continue
		}
		if err := lk.sip(ctx, "DeleteSIPDispatchRule", map[string]string{"sip_dispatch_rule_id": r.ID}, nil); err != nil {
			return err
		}
	}
	if rule != "" || want == nil {
		return nil
	}
	return lk.sip(ctx, "CreateSIPDispatchRule", map[string]any{"dispatch_rule": map[string]any{
		"name": dialInName, "trunk_ids": []string{trunk}, "hide_phone_number": true,
		"rule": map[string]any{"dispatch_rule_individual": map[string]any{"room_prefix": DialRoomPrefix}},
	}}, nil)
}

// dialNumbers are the numbers as the trunk lists them.
func dialNumbers(ns []DialNumber) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Number
	}
	return out
}

// sipTrunk is the part of LiveKit's SIPInboundTrunkInfo Hearth sets.
type sipTrunk struct {
	ID               string   `json:"sip_trunk_id,omitempty"`
	Name             string   `json:"name"`
	Numbers          []string `json:"numbers"`
	AllowedAddresses []string `json:"allowed_addresses"`
}

// same: the trunk takes exactly these numbers from these addresses.
func (t sipTrunk) same(w sipTrunk) bool {
	return sameStrings(t.Numbers, w.Numbers) && sameStrings(t.AllowedAddresses, w.AllowedAddresses)
}

// sipRule is the part of LiveKit's SIPDispatchRuleInfo Hearth reads.
type sipRule struct {
	ID              string   `json:"sip_dispatch_rule_id"`
	Name            string   `json:"name"`
	TrunkIDs        []string `json:"trunk_ids"`
	HidePhoneNumber bool     `json:"hide_phone_number"`
	Rule            struct {
		Individual *struct {
			RoomPrefix string `json:"room_prefix"`
			Pin        string `json:"pin"`
		} `json:"dispatch_rule_individual"`
	} `json:"rule"`
}

// fits: the rule is Hearth's for this trunk, as EnsureDialIn makes it.
func (r sipRule) fits(trunk string) bool {
	i := r.Rule.Individual
	return slices.Equal(r.TrunkIDs, []string{trunk}) && r.HidePhoneNumber && i != nil && i.RoomPrefix == DialRoomPrefix && i.Pin == ""
}

func sameStrings(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// sip calls one method of LiveKit's SIP service with an admin token for
// it, reading the answer into out (nil: none wanted).
func (l *LiveKit) sip(ctx context.Context, method string, in, out any) error {
	body, err := l.call(ctx, "livekit.SIP/"+method, lkClaims{SIP: &sipGrant{Admin: true}}, in)
	if err != nil || out == nil {
		return err
	}
	if body == nil {
		return fmt.Errorf("livekit: %s: not found", method)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("livekit: %s: %w", method, err)
	}
	return nil
}
