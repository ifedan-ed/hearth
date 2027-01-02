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
	"slices"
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
		class := pim.ClassOf(cal)
		for _, c := range cal.Children {
			switch c.Name {
			case ical.CompTimezone:
				id := text(c, ical.PropTimezoneID)
				if !zones[id] {
					zones[id] = true
					out.Children = append(out.Children, c)
				}
			case ical.CompEvent, ical.CompToDo, ical.CompJournal:
				if pc := forPublic(c, class); pc != nil {
					if pc.Props.Get(ical.PropDateTimeStamp) == nil {
						setStamp(pc, o.Modified) // some clients leave it out; a feed needs it
					}
					out.Children = append(out.Children, pc)
				}
			}
		}
	}
	s.neverEmpty(out)
	return out, nil
}

// neverEmpty: a calendar file holds at least one component (RFC 5545,
// 3.6). With no event to give, a time zone, so that a subscriber sees the
// calendar empty and not an error.
func (s *Service) neverEmpty(cal *ical.Calendar) {
	if len(cal.Children) == 0 {
		cal.Children = append(cal.Children, pim.VTimezone(time.UTC, s.now().Year()))
	}
}

// forPublic is a component as the public sees it, or nil. class is the
// whole resource's (pim.ClassOf), not the component's own.
func forPublic(c *ical.Component, class string) *ical.Component {
	if class == pim.ClassPrivate {
		return nil
	}
	stripAlarms(c)
	for _, n := range []string{ical.PropAttendee, ical.PropOrganizer, "X-MOZ-LASTACK", "X-MOZ-SNOOZE-TIME"} {
		c.Props.Del(n)
	}
	if class == pim.ClassConfidential {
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
			// One item that cannot be written is left out, not the calendar.
			cal.Children = slices.DeleteFunc(cal.Children, func(c *ical.Component) bool {
				one := newCalendar(nil, "")
				one.Children = []*ical.Component{c}
				_, err := pim.EncodeICS(one)
				return err != nil
			})
			s.neverEmpty(cal)
			data, err = pim.EncodeICS(cal)
		}
		if err != nil {
			http.Error(w, "calendar unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", `inline; filename="`+sanitizeFile(coll.Name)+`.ics"`)
		_, _ = w.Write(data)
		return
	}
	zone := pim.LoadZone(coll.TimeZone)
	if owner, err := s.pim.UserByID(ctx, coll.OwnerID); err == nil && zone == nil {
		zone = owner.PickedZone()
	}
	picked := zone != nil
	if !picked {
		zone = time.UTC
	}
	from := s.now().In(zone)
	from = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, zone)
	to := from.AddDate(0, 3, 0)
	found, err := s.pim.InRange(ctx, pim.User{}, coll, "", from, to)
	if err != nil {
		http.Error(w, "calendar unavailable", http.StatusInternalServerError)
		return
	}
	if !picked {
		// Nobody picked a zone: the one the events were made in, not UTC.
		zone = zoneOf(found)
	}
	type row struct {
		at   time.Time // in zone
		item dayItem
	}
	var rows []row
	for _, f := range found {
		class := f.Object.Class()
		for _, oc := range f.Occurrences {
			c := forPublic(oc.Component, class)
			if c == nil || oc.Start.IsZero() || c.Name != ical.CompEvent || over(c) {
				continue
			}
			at := oc.Start.In(zone)
			t := at.Format("15:04")
			if oc.AllDay {
				// Its own date, wherever one is. An hour on, as midnight
				// may be one the clocks skip (pim, dateText).
				t, at = "All day", oc.Start.Add(time.Hour)
				at = time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, zone).Add(time.Hour)
			}
			rows = append(rows, row{at: at, item: dayItem{Time: t, Title: text(c, ical.PropSummary), Location: text(c, ical.PropLocation)}})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	var days []dayGroup
	for _, x := range rows {
		d := x.at.Format("Monday 2 January 2006")
		if n := len(days); n == 0 || days[n-1].Day != d {
			days = append(days, dayGroup{Day: d})
		}
		days[len(days)-1].Items = append(days[len(days)-1].Items, x.item)
	}
	ics := s.origin + "/p/calendar/" + tok + ".ics"
	s.page(r.Context(), w, http.StatusOK, pageData{Title: coll.Name, Message: coll.Description, Events: days, Zone: zone.String(), ICS: ics,
		Webcal: template.URL("webcal://" + strings.TrimPrefix(strings.TrimPrefix(ics, "https://"), "http://"))})
}

// zoneOf is the time zone of the first event with a time of its own in one,
// else UTC.
func zoneOf(found []pim.Found) *time.Location {
	for _, f := range found {
		for _, oc := range f.Occurrences {
			if l := oc.Start.Location(); !oc.AllDay && !oc.Start.IsZero() && l != time.UTC && l != time.Local {
				return l
			}
		}
	}
	return time.UTC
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
