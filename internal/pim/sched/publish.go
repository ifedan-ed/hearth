package sched

// Published calendars: a calendar its owner gave a public address shows
// as a feed (/p/calendar/<token>.ics, for any calendar app to subscribe
// to) and a page (/p/calendar/<token>). Both leave out what is not for
// the public: private events entirely, the details of confidential ones
// (they show as "Busy"), and every event's attendees, organizer and
// reminders.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// publicCalendar merges a collection's objects into one VCALENDAR fit for
// the public.
func (s *Service) publicCalendar(ctx context.Context, coll pim.Collection) (*ical.Calendar, error) {
	objs, err := s.pim.Objects(ctx, pim.User{}, coll)
	if err != nil {
		return nil, err
	}
	out := newCalendar(nil, "")
	out.Props.SetText("X-WR-CALNAME", coll.Name)
	if coll.Description != "" {
		out.Props.SetText("X-WR-CALDESC", coll.Description)
	}
	// How often subscribers should look again (RFC 7986, and Outlook's).
	ri := ical.NewProp("REFRESH-INTERVAL")
	ri.Params.Set(ical.ParamValue, "DURATION")
	ri.Value = "PT1H"
	out.Props.Set(ri)
	ttl := ical.NewProp("X-PUBLISHED-TTL")
	ttl.Value = "PT1H"
	out.Props.Set(ttl)
	zones := map[string]bool{}
	for _, o := range objs {
		cal, err := pim.ParseICS([]byte(o.Data))
		if err != nil {
			continue
		}
		for _, c := range cal.Children {
			switch c.Name {
			case ical.CompTimezone:
				id := text(c, ical.PropTimezoneID)
				if !zones[id] {
					zones[id] = true
					out.Children = append(out.Children, c)
				}
			case ical.CompEvent, ical.CompToDo, ical.CompJournal:
				if pc := forPublic(c); pc != nil {
					out.Children = append(out.Children, pc)
				}
			}
		}
	}
	if len(out.Children) == 0 {
		// A calendar file holds at least one component (RFC 5545, 3.6):
		// with no event to give, a time zone, so that a subscriber sees
		// the calendar empty and not an error.
		out.Children = append(out.Children, pim.VTimezone(time.UTC, s.now().Year()))
	}
	return out, nil
}

// forPublic is a component as the public sees it, or nil.
func forPublic(c *ical.Component) *ical.Component {
	class := strings.ToUpper(text(c, ical.PropClass))
	if class == "PRIVATE" {
		return nil
	}
	stripAlarms(c)
	for _, n := range []string{ical.PropAttendee, ical.PropOrganizer, "X-MOZ-LASTACK", "X-MOZ-SNOOZE-TIME"} {
		c.Props.Del(n)
	}
	if class == "CONFIDENTIAL" {
		pim.BusyOnly(c)
	}
	return c
}

// servePublished answers /p/calendar/<token>(.ics).
func (s *Service) servePublished(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	feed := strings.HasSuffix(tok, ".ics")
	tok = strings.TrimSuffix(tok, ".ics")
	ctx := r.Context()
	coll, err := s.pim.Published(ctx, tok)
	if err != nil {
		s.page(r.Context(), w, http.StatusNotFound, pageData{Title: "Calendar not found", Message: "This calendar is not published, or its address changed."})
		return
	}
	if feed {
		// The ETag follows the calendar's sync token: any change makes a new one.
		etag := `"` + strconv.FormatInt(coll.ID, 36) + "-" + strconv.FormatInt(coll.SyncToken, 36) + "-" + shortHash(coll.Name+coll.Description) + `"`
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "public, max-age=300")
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		cal, err := s.publicCalendar(ctx, coll)
		if err != nil {
			http.Error(w, "calendar unavailable", http.StatusInternalServerError)
			return
		}
		data, err := pim.EncodeICS(cal)
		if err != nil {
			http.Error(w, "calendar unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", `inline; filename="`+sanitizeFile(coll.Name)+`.ics"`)
		_, _ = w.Write(data)
		return
	}
	zone := time.UTC
	if owner, err := s.pim.UserByID(ctx, coll.OwnerID); err == nil && owner.Zone != nil {
		zone = coll.Zone(owner.Zone)
	}
	from := s.now().In(zone)
	from = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, zone)
	to := from.AddDate(0, 3, 0)
	found, err := s.pim.InRange(ctx, pim.User{}, coll, "", from, to)
	if err != nil {
		http.Error(w, "calendar unavailable", http.StatusInternalServerError)
		return
	}
	type row struct {
		at   time.Time
		item dayItem
	}
	var rows []row
	for _, f := range found {
		for _, oc := range f.Occurrences {
			c := forPublic(oc.Component)
			if c == nil || oc.Start.IsZero() || c.Name != ical.CompEvent {
				continue
			}
			t := "All day"
			if !oc.AllDay {
				t = oc.Start.In(zone).Format("15:04")
			}
			rows = append(rows, row{at: oc.Start, item: dayItem{Time: t, Title: text(c, ical.PropSummary), Location: text(c, ical.PropLocation)}})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	var days []dayGroup
	for _, x := range rows {
		d := x.at.In(zone).Format("Monday 2 January 2006")
		if n := len(days); n == 0 || days[n-1].Day != d {
			days = append(days, dayGroup{Day: d})
		}
		days[len(days)-1].Items = append(days[len(days)-1].Items, x.item)
	}
	ics := s.origin + "/p/calendar/" + tok + ".ics"
	s.page(r.Context(), w, http.StatusOK, pageData{Title: coll.Name, Message: coll.Description, Events: days, ICS: ics,
		Webcal: template.URL("webcal://" + strings.TrimPrefix(strings.TrimPrefix(ics, "https://"), "http://"))})
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:4])
}

// sanitizeFile keeps a name safe in a header.
func sanitizeFile(name string) string {
	var b bytes.Buffer
	for _, r := range name {
		if r < 0x20 || r == '"' || r == '\\' || r > 0x7e {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return "calendar"
	}
	return b.String()
}
