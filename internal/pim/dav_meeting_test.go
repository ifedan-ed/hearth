package pim

import (
	"strings"
	"testing"
)

// Use a normal validated write so property restoration cannot replace
// the DAV UID check or change what the web editor explicitly removed.
func TestDAVMeetingInvitation(t *testing.T) {
	const token = "aaaaaaaaaaaaaaaaaaaaaQ"
	const link = "https://hearth.example.org/meet/" + token
	const marker = PropTalkMeeting + ":" + token
	const url = "URL:" + link
	const location = "LOCATION:" + link
	const description = "DESCRIPTION:Notes\\nJoin via plugNmeet " + link
	const join = "URL:https://hearth.example.org/join/" + token
	const ordinary = "LOCATION:Office"
	const other = "URL:https://other.example.org/meet/" + token
	event := func(master, override string) []byte {
		const head = "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//test//EN\n"
		const begin = "BEGIN:VEVENT\nUID:planning\nDTSTAMP:20300101T010000Z\n"
		var data = head
		if override != "" {
			// A client can put the override before the series.
			data += begin + "RECURRENCE-ID:20300203T090000Z\nDTSTART:20300203T120000Z\n" + override + "\nEND:VEVENT\n"
		}
		data += begin + "DTSTART:20300202T090000Z\nRRULE:FREQ=DAILY;COUNT=3\n" + master + "\nEND:VEVENT\nEND:VCALENDAR\n"
		return []byte(strings.ReplaceAll(data, "\n", "\r\n"))
	}
	c := Collection{Kind: KindCalendar, Components: []string{CompEvent}}
	for _, tc := range []struct {
		name, saved, incoming, override string
		want                            bool
	}{
		{"same address", url, url, "", true},
		{"held by another service", join, join, "", true},
		{"the older address does not stand in", join, url, "", false},
		{"same location", location, location, "", true},
		{"moved into description", url, description, "", true},
		{"description only", description, "DESCRIPTION:Join via Zoom " + link, "", true},
		{"folded URL", description, "URL:https://hearth.example.org/meet/\n " + token, "", true},
		{"other origin", url, other, "", false},
		{"longer token", url, location + "z", "", false},
		{"URL in query", url, "DESCRIPTION:https://other.example.org/?go=" + link, "", false},
		{"URL in fragment", url, "LOCATION:https://other.example.org/#" + link, "", false},
		{"different token", url, "URL:https://hearth.example.org/meet/0123456789abcdefghijkA", "", false},
		{"no previous invitation", ordinary, url, "", false},
		{"removed invitation", url, ordinary, "", false},
		{"cleared marker", url, url + "\n" + PropTalkMeeting + ":", "", false},
		{"only the override retains the link", url, ordinary, location, false},
		{"override retains the marker", url, description, marker + "\n" + location, true},
		{"no marker on override", url, description, location, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := &Object{UID: "planning", Component: CompEvent, Data: string(event(marker+"\n"+tc.saved, ""))}
			w, err := (&Service{}).prepareWrite(t.Context(), User{}, c, "event.ics", old, event(tc.incoming, tc.override), Put{Origin: "dav"})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := MeetingOf(string(w.data))
			if tc.want && got != token || !tc.want && got != "" {
				t.Fatalf("master retains meeting = %t, want %t", got == token, tc.want)
			}
			if tc.override != "" {
				given := strings.Count(tc.override, PropTalkMeeting)
				if tc.want {
					given++
				}
				if strings.Count(string(w.data), PropTalkMeeting) != given {
					t.Fatal("an override gained or lost a private meeting field")
				}
			}
		})
	}
	old := &Object{UID: "planning", Component: CompEvent, Data: string(event(marker+"\n"+url, ""))}
	for _, tc := range []struct {
		name, origin, incoming string
		old                    *Object
	}{
		{"explicit web removal", "web", url, old},
		{"link pasted on a new event", "dav", url, nil},
		{"marker without invitation", "dav", marker, nil},
		{"marker for a different link", "dav", marker + "\n" + url + "z", nil},
		{"link pasted on an ordinary event", "dav", url, &Object{UID: "planning", Component: CompEvent, Data: string(event(ordinary, ""))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, err := (&Service{}).prepareWrite(t.Context(), User{}, c, "event.ics", tc.old, event(tc.incoming, ""), Put{Origin: tc.origin})
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := MeetingOf(string(w.data)); got != "" {
				t.Fatal("attached a copied link or defeated an explicit edit")
			}
		})
	}
}
