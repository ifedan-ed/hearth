package caldav

// POST: sharing a calendar or address book the ways clients ask for it
// (oc:share, CalendarServer's cs:share, the share-resource
// draft), publishing a calendar, and free/busy through the scheduling
// outbox (RFC 6638 5).

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

func (h *Handler) post(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	if r.kind == kOutbox {
		return h.outbox(req)
	}
	if r.kind != kCal && r.kind != kBook {
		return errNotAllowed
	}
	body, err := parse(req.r.Body)
	if err != nil {
		return err
	}
	if body == nil {
		return errBadXML
	}
	switch body.name {
	case name{nsOC, "share"}, name{nsCS, "share"}:
		return h.share(req, r, body)
	case name{nsDAV, "share-resource"}:
		return h.shareResource(req, r, body)
	case name{nsCS, "publish-calendar"}, name{nsOC, "publish-calendar"}:
		if _, err := h.pim.Publish(req.ctx, req.u, r.coll.ID, true); err != nil {
			return err
		}
		req.w.WriteHeader(http.StatusAccepted)
		return nil
	case name{nsCS, "unpublish-calendar"}, name{nsOC, "unpublish-calendar"}:
		if _, err := h.pim.Publish(req.ctx, req.u, r.coll.ID, false); err != nil {
			return err
		}
		req.w.WriteHeader(http.StatusOK)
		return nil
	}
	return errBadXML
}

// sharee reads who an href names: a person, a group or a team.
func (h *Handler) sharee(req *request, raw string) (string, int64, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "principal:")
	if strings.HasPrefix(strings.ToLower(s), "mailto:") {
		u, err := h.q.FindUserByLogin(req.ctx, s[7:])
		if err != nil || u.DisabledAt != nil {
			return "", 0, errNoSharee
		}
		return "user", u.ID, nil
	}
	if p, ok := h.hrefPath(s); ok {
		s = p
	}
	s = strings.Trim(strings.TrimPrefix(strings.TrimPrefix(s, Base), "/"), "/")
	parts := strings.Split(s, "/")
	if len(parts) != 3 || parts[0] != "principals" {
		return "", 0, errNoSharee
	}
	switch parts[1] {
	case "users":
		u, err := h.userNamed(req.ctx, parts[2])
		if err != nil {
			return "", 0, errNoSharee
		}
		return "user", u.ID, nil
	case "groups":
		id, _, err := h.groupNamed(req.ctx, parts[2])
		if err != nil {
			return "", 0, errNoSharee
		}
		return "group", id, nil
	case "circles", "teams":
		id, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return "", 0, errNoSharee
		}
		return "team", id, nil
	}
	return "", 0, errNoSharee
}

var errNoSharee = pre(403, "<d:recipient-exists/>")

// share handles oc:share and cs:share: <set> adds or changes, <remove>
// takes away.
func (h *Handler) share(req *request, r res, body *node) error {
	ns := body.name.ns
	for _, set := range body.all(ns, "set") {
		typ, id, err := h.sharee(req, set.child(nsDAV, "href").textOr())
		if err != nil {
			return err
		}
		writable := set.child(ns, "read-write") != nil
		if _, err := h.pim.ShareWith(req.ctx, req.u, r.coll.ID, typ, id, writable); err != nil {
			return shareErr(err)
		}
	}
	for _, rm := range body.all(ns, "remove") {
		typ, id, err := h.sharee(req, rm.child(nsDAV, "href").textOr())
		if err != nil {
			return err
		}
		if err := h.unshare(req, r, typ, id); err != nil {
			return err
		}
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

// shareResource handles the share-resource draft (DAV:sharee with
// share-access read, read-write or no-access).
func (h *Handler) shareResource(req *request, r res, body *node) error {
	for _, s := range body.all(nsDAV, "sharee") {
		typ, id, err := h.sharee(req, s.child(nsDAV, "href").textOr())
		if err != nil {
			return err
		}
		acc := s.child(nsDAV, "share-access")
		switch {
		case acc.child(nsDAV, "no-access") != nil:
			err = h.unshare(req, r, typ, id)
		case acc.child(nsDAV, "read-write") != nil:
			_, err = h.pim.ShareWith(req.ctx, req.u, r.coll.ID, typ, id, true)
		default:
			_, err = h.pim.ShareWith(req.ctx, req.u, r.coll.ID, typ, id, false)
		}
		if err != nil {
			return shareErr(err)
		}
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func shareErr(err error) error {
	if errors.Is(err, pim.ErrForbidden) || errors.Is(err, pim.ErrNotFound) {
		return needPrivileges("", "share")
	}
	return err
}

func (h *Handler) unshare(req *request, r res, typ string, id int64) error {
	shares, err := h.pim.Shares(req.ctx, req.u, r.coll.ID)
	if err != nil {
		return shareErr(err)
	}
	for _, s := range shares {
		if s.Type == typ && s.WithID == id {
			return h.pim.Unshare(req.ctx, req.u, r.coll.ID, s.ID)
		}
	}
	return nil
}

// outbox answers a POST of a VFREEBUSY request to the scheduling outbox:
// each attendee's busy time, when they are someone here.
func (h *Handler) outbox(req *request) error {
	ct, _, _ := mime.ParseMediaType(req.r.Header.Get("Content-Type"))
	if ct != "" && ct != "text/calendar" {
		return pre(403, "<cal:supported-calendar-data/>")
	}
	data, err := io.ReadAll(io.LimitReader(req.r.Body, 1<<20))
	if err != nil {
		return err
	}
	cal, err := pim.ParseICS(data)
	if err != nil {
		return pre(400, "<cal:valid-calendar-data/>")
	}
	if m := cal.Props.Get(ical.PropMethod); m == nil || !strings.EqualFold(m.Value, "REQUEST") {
		// Hearth schedules implicitly (a PUT with attendees); only free/busy
		// is asked through the outbox.
		return pre(403, "<cal:valid-scheduling-message/>")
	}
	var fb *ical.Component
	for _, c := range cal.Children {
		if c.Name == ical.CompFreeBusy {
			fb = c
		}
	}
	if fb == nil {
		return pre(403, "<cal:valid-scheduling-message/>")
	}
	org := fb.Props.Get(ical.PropOrganizer)
	if org == nil || !h.isMe(req, org.Value) {
		return pre(403, "<cal:organizer-allowed/>")
	}
	from, err1 := time.Parse("20060102T150405Z", propValue(fb, ical.PropDateTimeStart))
	to, err2 := time.Parse("20060102T150405Z", propValue(fb, ical.PropDateTimeEnd))
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > 2*366*24*time.Hour {
		return pre(403, "<cal:valid-calendar-data/>")
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n<cal:schedule-response " + rootNS + ">")
	asked := map[string]bool{}
	for _, a := range fb.Props[ical.PropAttendee] {
		email := strings.TrimPrefix(strings.ToLower(a.Value), "mailto:")
		if asked[email] {
			continue // named twice, answered once
		}
		asked[email] = true
		b.WriteString("<cal:response><cal:recipient>" + hrefEl(a.Value) + "</cal:recipient>")
		who, ok, err := h.pim.LocalUser(req.ctx, email)
		if err != nil || !ok {
			b.WriteString("<cal:request-status>3.7;Invalid calendar user</cal:request-status></cal:response>")
			continue
		}
		busy, err := h.pim.FreeBusy(req.ctx, who, from, to)
		if err != nil {
			b.WriteString("<cal:request-status>5.1;Service unavailable</cal:request-status></cal:response>")
			continue
		}
		b.WriteString("<cal:request-status>2.0;Success</cal:request-status><cal:calendar-data>" +
			esc(vfreebusy(busy, from, to, "REPLY", org.Value, a.Value)) + "</cal:calendar-data></cal:response>")
	}
	b.WriteString("</cal:schedule-response>")
	req.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	req.w.WriteHeader(http.StatusOK)
	_, err = io.WriteString(req.w, b.String())
	return err
}

func propValue(c *ical.Component, n string) string {
	if p := c.Props.Get(n); p != nil {
		return p.Value
	}
	return ""
}

// isMe says whether a calendar user address is the asker's.
func (h *Handler) isMe(req *request, addr string) bool {
	a := strings.ToLower(strings.TrimSpace(addr))
	if strings.HasPrefix(a, "mailto:") && h.pim.Addressed(req.ctx, req.u).Is(a) {
		return true // their account's address or their own mailbox's
	}
	if p, ok := h.hrefPath(addr); ok && strings.EqualFold(strings.TrimSuffix(p, "/"), strings.TrimSuffix(principalHref(req.u.Username), "/")) {
		return true
	}
	return false
}
