package sched

// Answer links in invitation mail for people without an account here:
// each link carries a signed token naming the organizer, the
// event and the attendee, and opens a small page. The page answers only
// on a button press (a POST): mail scanners open links on their own, and
// must not answer for anyone.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// answerToken is what an answer link says, signed.
type answerToken struct {
	Organizer int64  `json:"o"`
	UID       string `json:"u"`
	Attendee  string `json:"a"`
	Expires   int64  `json:"e"`
	// Object binds a booking guest's answer to the original event, even
	// after moving it to a different calendar.
	Object int64 `json:"i,omitempty"`
}

// linkLife is how long answer links work.
const linkLife = 400 * 24 * time.Hour

func (s *Service) sign(t answerToken) string {
	raw, _ := json.Marshal(t)
	m := hmac.New(sha256.New, s.linkKey)
	m.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

var errBadLink = errors.New("this answer link is not valid or has expired")

func (s *Service) verify(tok string) (answerToken, error) {
	body, sig, ok := strings.Cut(tok, ".")
	if !ok {
		return answerToken{}, errBadLink
	}
	raw, err1 := base64.RawURLEncoding.DecodeString(body)
	got, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil {
		return answerToken{}, errBadLink
	}
	m := hmac.New(sha256.New, s.linkKey)
	m.Write(raw)
	if !hmac.Equal(got, m.Sum(nil)[:18]) {
		return answerToken{}, errBadLink
	}
	var t answerToken
	if json.Unmarshal(raw, &t) != nil || s.now().Unix() > t.Expires {
		return answerToken{}, errBadLink
	}
	return t, nil
}

// answerLinks are the accept, maybe and decline links for an attendee.
func (s *Service) answerLinks(organizer int64, uid, attendee string, booking *bookingRef) (accept, tentative, decline string) {
	t := answerToken{Organizer: organizer, UID: uid, Attendee: attendee, Expires: s.now().Add(linkLife).Unix()}
	if booking != nil {
		t.Object = booking.Object
	}
	base := s.origin + "/p/answer/" + s.sign(t)
	return base + "?answer=accept", base + "?answer=tentative", base + "?answer=decline"
}

// replyCopies resolves a booking before looking at ordinary organiser
// copies. Older answer links and local replies carry only the UID. A
// private import can share that UID, and a writable shared calendar
// need not belong to the organiser.
func (s *Service) replyCopies(ctx context.Context, org pim.User, uid, attendee string, object int64) ([]pim.Object, *store.ApptBooking, error) {
	if strings.HasPrefix(uid, "appt-") {
		b, err := s.q.ApptBookingByUID(ctx, uid)
		if err != nil && !db.NotFound(err) {
			return nil, nil, err
		}
		if err == nil && b.OwnerID == org.ID {
			if b.CalendarID == nil || b.Status != "booked" || addr(b.Email) == attendee {
				return nil, nil, nil
			}
			coll, err := s.pim.Collection(ctx, org, *b.CalendarID)
			if err != nil || !coll.Writable {
				return nil, nil, err
			}
			cp, err := s.pim.Object(ctx, org, coll, b.EventUri)
			if err != nil || !pim.BookingAt(b, cp) || object != 0 && object != cp.ID {
				return nil, nil, err
			}
			return []pim.Object{cp}, &b, nil
		}
	}
	if object != 0 {
		return nil, nil, nil
	}
	copies, err := s.pim.CopiesOf(ctx, org.ID, uid)
	return copies, nil, err
}

// organizerCopy finds the organizer's event for a token.
func (s *Service) organizerCopy(ctx context.Context, t answerToken) (pim.User, pim.Object, *ical.Calendar, *store.ApptBooking, error) {
	org, err := s.pim.UserByID(ctx, t.Organizer)
	if err != nil {
		return pim.User{}, pim.Object{}, nil, nil, err
	}
	copies, b, err := s.replyCopies(ctx, org, t.UID, t.Attendee, t.Object)
	if err != nil {
		return pim.User{}, pim.Object{}, nil, nil, err
	}
	for _, cp := range copies {
		if cp.UID != t.UID {
			continue
		}
		cal, err := pim.ParseICS([]byte(cp.Data))
		if err != nil {
			continue
		}
		if r, _ := roleOf(org, cal); r == roleOrganizer {
			if _, ok := everyAttendee(cal)[t.Attendee]; ok {
				return org, cp, cal, b, nil
			}
		}
	}
	return pim.User{}, pim.Object{}, nil, nil, pim.ErrNotFound
}

// currentWords is an answer as the page shows it.
var currentWords = map[string]string{PartAccepted: "accepted", PartDeclined: "declined", PartTentative: "maybe"}

var answers = map[string]string{"accept": PartAccepted, "tentative": PartTentative, "decline": PartDeclined}

// serveAnswer is GET and POST /p/answer/{token}: the page, and the answer.
func (s *Service) serveAnswer(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	t, err := s.verify(tok)
	if err != nil {
		s.page(r.Context(), w, http.StatusNotFound, pageData{Title: "Link not valid", Message: "This answer link is not valid or has expired. Answer the organizer by mail instead."})
		return
	}
	ctx := r.Context()
	org, obj, cal, b, err := s.organizerCopy(ctx, t)
	if err != nil {
		s.page(r.Context(), w, http.StatusNotFound, pageData{Title: "Event not found", Message: "The organizer has deleted this event or removed you from it."})
		return
	}
	d := pageData{Title: titleOf(cal), When: whenText(cal, nil), Location: text(items(cal)[0], ical.PropLocation),
		Organizer: nameOf(org), Action: "/p/answer/" + tok}
	// The organiser's copy includes the visitor's name and can contain
	// private notes and contact details. Even older answer links must
	// display only the public fields, while a POST edits the full copy.
	if b != nil {
		d.Title = b.Title
		d.Location, _ = s.bookingPlace(*b)
		d.When = occurrenceText(pim.Occurrence{Start: b.StartsAt, End: b.EndsAt}, time.UTC)
	}
	if cancelled(cal) {
		d.Message = "This event was cancelled."
		s.page(r.Context(), w, http.StatusOK, d)
		return
	}
	// The answer so far, when there is one (not "needs action").
	for _, c := range items(cal) {
		if ridKey(c) == "" || d.Current == "" {
			if a := partstat(c, t.Attendee); a != PartNeedsAction && a != "" {
				d.Current = currentWords[a]
			}
		}
	}
	d.Pick = r.URL.Query().Get("answer")
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		a, ok := answers[r.PostFormValue("answer")]
		if !ok {
			http.Error(w, "unknown answer", http.StatusBadRequest)
			return
		}
		for _, c := range items(cal) {
			if _, in := attendeesOf(c)[t.Attendee]; in {
				setAnswer(c, t.Attendee, a)
			}
		}
		owner, coll, err := s.pim.Owner(ctx, obj.CollectionID)
		if err == nil {
			var data []byte
			if data, err = pim.EncodeICS(cal); err == nil {
				_, _, err = s.pim.PutObject(ctx, owner, coll, obj.URI, data, pim.Put{Origin: originScheduling, IfMatch: obj.ETag})
			}
		}
		if err != nil {
			s.log.WarnContext(ctx, "answer not saved", "err", err)
			d.Message = "Your answer could not be saved. Try again in a moment."
			s.page(r.Context(), w, http.StatusConflict, d)
			return
		}
		name := t.Attendee
		if p := everyAttendee(cal)[t.Attendee]; p != nil && p.Params.Get(ical.ParamCommonName) != "" {
			name = p.Params.Get(ical.ParamCommonName)
		}
		s.notify(ctx, org.ID, name+" "+answerWords(a)+" "+d.Title)
		d.Current, d.Done = currentWords[a], true
		d.Message = "Thank you. " + nameOf(org) + " can see your answer."
	}
	s.page(r.Context(), w, http.StatusOK, d)
}
