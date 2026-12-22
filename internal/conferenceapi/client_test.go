package conferenceapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testGrant = "test-grant_6F.8a9"
	meetLink  = "https://meet.google.com/abc-mnop-xyz"
	zoomLink  = "https://us02web.zoom.us/j/9007199254740993?pwd=visitor.1"
	webexLink = "https://example.webex.com/example/j.php?MTID=m0123456789abcdef0123456789abcdef"
	teamsLink = "https://teams.microsoft.com/l/meetup-join/19%3ameeting_abc%40thread.v2/0?context=%7B%22Tid%22%3A%22tenant%22%2C%22Oid%22%3A%22user%22%7D"
)

// Keep production URLs, host headers, deadlines and redirect handling intact.
// The only possible network destination in these tests is the loopback server.
func tlsClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	c := New()
	tr := c.http.Transport.(*http.Transport)
	if tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.MinVersion < tls.VersionTLS12 ||
		c.http.Timeout <= 0 || c.http.Timeout > 10*time.Second {
		t.Fatal("unsafe conference transport")
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	tr.TLSClientConfig.RootCAs = roots
	tr.TLSClientConfig.ServerName = "127.0.0.1"
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		switch address {
		case "meet.googleapis.com:443", "api.zoom.us:443", "graph.microsoft.com:443",
			"oauth2.googleapis.com:443", "openidconnect.googleapis.com:443", "zoom.us:443", "login.microsoftonline.com:443", "webexapis.com:443":
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}
		t.Error("unexpected conference destination")
		return nil, errors.New("unexpected conference destination")
	}
	t.Cleanup(c.http.CloseIdleConnections)
	return c
}

type step struct {
	method, target, request string
	status                  int
	response                string
}

func scripted(t *testing.T, steps ...step) *Client {
	t.Helper()
	var calls atomic.Int32
	t.Cleanup(func() {
		if got := int(calls.Load()); got != len(steps) {
			t.Errorf("got %d provider requests, want %d", got, len(steps))
		}
	})
	return tlsClient(t, func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(steps) {
			t.Error("unexpected provider request")
			w.WriteHeader(500)
			return
		}
		s := steps[i]
		if r.TLS == nil || r.Method != s.method || r.Host+r.RequestURI != s.target ||
			r.Header.Get("Authorization") != "Bearer "+testGrant || r.Header.Get("Accept") != "application/json" {
			t.Errorf("request %d reached wrong route or used wrong headers", i)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(body), testGrant) {
			t.Errorf("request %d sent an invalid body", i)
		}
		if s.request == "" {
			if len(body) != 0 || r.Header.Get("Content-Type") != "" {
				t.Errorf("request %d should have no body", i)
			}
		} else {
			var got, want any
			if r.Header.Get("Content-Type") != "application/json" || json.Unmarshal(body, &got) != nil ||
				json.Unmarshal([]byte(s.request), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("request %d JSON differs from expected schedule", i)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(s.status)
		if s.response != "" {
			_, _ = io.WriteString(w, s.response)
		}
	})
}

func scheduled() Schedule {
	start := time.Date(2099, 7, 4, 10, 0, 0, 0, time.FixedZone("local", 7200))
	return Schedule{Title: " Reise 東京 ", ExternalID: "occurrence-42", StartsAt: start, EndsAt: start.Add(30*time.Minute + time.Second)}
}

func TestDelegatedScopes(t *testing.T) {
	for p, want := range map[Provider][]string{
		GoogleMeet: {"https://www.googleapis.com/auth/meetings.space.created"},
		Zoom:       {"meeting:write:meeting", "meeting:update:meeting", "meeting:delete:meeting"},
		Teams:      {"OnlineMeetings.ReadWrite"},
		Webex:      {"meeting:schedules_write", "meeting:schedules_read"},
		"other":    nil,
	} {
		scopes := Scopes(p)
		if !slices.Equal(scopes, want) {
			t.Errorf("unexpected delegated scopes for %s", p)
		}
		if len(scopes) > 0 {
			scopes[0] = "changed"
			if !slices.Equal(Scopes(p), want) {
				t.Error("caller could mutate shared scopes")
			}
		}
	}
}

func TestGoogleMeetSpace(t *testing.T) {
	c := scripted(t,
		step{"POST", "meet.googleapis.com/v2/spaces", `{"config":{"accessType":"RESTRICTED"}}`, 200,
			`{"name":"spaces/jQCFfuBOdN5z","meetingCode":"abc-mnop-xyz","meetingUri":"` + meetLink + `"}`},
		step{"POST", "meet.googleapis.com/v2/spaces/jQCFfuBOdN5z:endActiveConference", "", 200, "{}"},
	)
	ctx := t.Context()
	m, err := c.Create(ctx, GoogleMeet, testGrant, scheduled())
	if err != nil || m != (Meeting{ID: "spaces/jQCFfuBOdN5z", JoinURL: meetLink}) {
		t.Fatalf("create space failed: %v", err)
	}
	if _, err := c.Update(ctx, GoogleMeet, testGrant, m.ID, scheduled()); !errors.Is(err, ErrUnsupported) {
		t.Error("accepted a calendar update for a Meet space")
	}
	if err := c.Delete(ctx, GoogleMeet, testGrant, m.ID); !errors.Is(err, ErrUnsupported) {
		t.Error("accepted deletion of a Meet space")
	}
	if err := c.EndActiveConference(ctx, testGrant, m.ID); err != nil {
		t.Fatal(err)
	}
}

func TestZoomScheduledMeeting(t *testing.T) {
	const id = "9007199254740993"
	const target = "api.zoom.us/v2/meetings/" + id
	c := scripted(t,
		step{"POST", "api.zoom.us/v2/users/me/meetings",
			`{"topic":"Reise 東京","type":2,"duration":31,"timezone":"UTC","start_time":"2099-07-04T08:00:00Z",
			"settings":{"join_before_host":false,"use_pmi":false,"waiting_room":true,"auto_recording":"none"}}`, 201,
			`{"id":9007199254740993,"uuid":"irrelevant","join_url":"` + zoomLink + `","start_url":"https://zoom.us/s/9007199254740993?zak=host"}`},
		step{"PATCH", target, `{"topic":"Moved","duration":60,"timezone":"UTC","start_time":"2099-07-04T09:00:00Z"}`, 204, ""},
		step{"DELETE", target, "", 204, ""},
	)
	ctx, s := t.Context(), scheduled()
	m, err := c.Create(ctx, Zoom, testGrant, s)
	if err != nil || m != (Meeting{ID: id, JoinURL: zoomLink}) {
		t.Fatalf("create Zoom meeting failed: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", m, m), "visitor") {
		t.Error("diagnostics exposed guest passcode")
	}
	s.Title, s.StartsAt, s.EndsAt = "Moved", s.StartsAt.Add(time.Hour), s.StartsAt.Add(2*time.Hour)
	if updated, err := c.Update(ctx, Zoom, testGrant, m.ID, s); err != nil || updated != (Meeting{ID: id}) {
		t.Fatalf("Zoom update failed: %v", err)
	}
	if err := c.Delete(ctx, Zoom, testGrant, m.ID); err != nil {
		t.Fatal(err)
	}
}

func TestTeamsCreateOrGet(t *testing.T) {
	const id = "MSox+/opaque=="
	const target = "graph.microsoft.com/v1.0/me/onlineMeetings/"
	const create = `{"externalId":"occurrence-42","subject":"Reise 東京","startDateTime":"2099-07-04T08:00:00Z","endDateTime":"2099-07-04T08:30:01Z"}`
	const response = `{"externalId":"occurrence-42","id":"MSox+/opaque==","joinWebUrl":"` + teamsLink + `"}`
	const moved = "https://teams.microsoft.com/meet/1234567890123?p=guest"
	c := scripted(t,
		step{"POST", target + "createOrGet", create, 201, response},
		step{"POST", target + "createOrGet", create, 200, response},
		step{"PATCH", target + "MSox+%2Fopaque==",
			`{"subject":"Moved","startDateTime":"2099-07-04T09:00:00Z","endDateTime":"2099-07-04T10:00:00Z"}`, 200,
			`{"id":"MSox+/opaque==","joinWebUrl":"` + moved + `"}`},
		step{"DELETE", target + "MSox+%2Fopaque==", "", 204, ""},
	)
	ctx, s := t.Context(), scheduled()
	for _, existing := range []bool{false, true} {
		m, err := c.Create(ctx, Teams, testGrant, s)
		if err != nil || m != (Meeting{ID: id, JoinURL: teamsLink, Existing: existing}) {
			t.Fatalf("Teams createOrGet failed: %v", err)
		}
	}
	s.Title, s.StartsAt, s.EndsAt = "Moved", s.StartsAt.Add(time.Hour), s.StartsAt.Add(2*time.Hour)
	if m, err := c.Update(ctx, Teams, testGrant, id, s); err != nil || m != (Meeting{ID: id, JoinURL: moved}) {
		t.Fatalf("Teams update failed: %v", err)
	}
	if err := c.Delete(ctx, Teams, testGrant, id); err != nil {
		t.Fatal(err)
	}
}

func TestWebexScheduledMeeting(t *testing.T) {
	const id = "870f51ff287b41be84648412901e0402"
	const target = "webexapis.com/v1/meetings/" + id
	const moved = "https://example.webex.com/example/j.php?MTID=mffffffffffffffffffffffffffffffff"
	c := scripted(t,
		step{"POST", "webexapis.com/v1/meetings",
			`{"title":"Reise 東京","timezone":"UTC","start":"2099-07-04T08:00:00Z","end":"2099-07-04T08:30:01Z",
			"enabledAutoRecordMeeting":false,"enabledJoinBeforeHost":false,"allowAnyUserToBeCoHost":false}`, 200,
			`{"id":"` + id + `","meetingType":"meetingSeries","title":"Reise 東京","password":"guest1","hostKey":"123456","webLink":"` + webexLink + `"}`},
		step{"PATCH", target, `{"title":"Moved","timezone":"UTC","start":"2099-07-04T09:00:00Z","end":"2099-07-04T10:00:00Z"}`, 200,
			`{"id":"` + id + `","meetingType":"meetingSeries","webLink":"` + moved + `"}`},
		step{"DELETE", target, "", 204, ""},
	)
	ctx, s := t.Context(), scheduled()
	m, err := c.Create(ctx, Webex, testGrant, s)
	if err != nil || m != (Meeting{ID: id, JoinURL: webexLink}) {
		t.Fatalf("create Webex meeting failed: %v", err)
	}
	s.Title, s.StartsAt, s.EndsAt = "Moved", s.StartsAt.Add(time.Hour), s.StartsAt.Add(2*time.Hour)
	if updated, err := c.Update(ctx, Webex, testGrant, m.ID, s); err != nil || updated != (Meeting{ID: id, JoinURL: moved}) {
		t.Fatalf("Webex update failed: %v", err)
	}
	if err := c.Delete(ctx, Webex, testGrant, m.ID); err != nil {
		t.Fatal(err)
	}
	// A series' occurrence, or an id that is not a series', is never sent.
	for _, other := range []string{id + "_I_204", "../people/me", ""} {
		if _, err := c.Update(ctx, Webex, testGrant, other, s); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted Webex id %q", other)
		}
	}
}

// TestWebexRefusesRecurringOrOther: a reply that is a recurring series,
// one occurrence or another meeting is never bound to an occurrence.
func TestWebexRefusesRecurringOrOther(t *testing.T) {
	const id = "870f51ff287b41be84648412901e0402"
	for _, reply := range []string{
		`{"id":"` + id + `","meetingType":"meetingSeries","recurrence":"FREQ=DAILY","webLink":"` + webexLink + `"}`,
		`{"id":"` + id + `_I_1","meetingType":"scheduledMeeting","webLink":"` + webexLink + `"}`,
		`{"id":"` + id + `","meetingType":"meeting","webLink":"` + webexLink + `"}`,
	} {
		c := scripted(t, step{"POST", "webexapis.com/v1/meetings", `{"title":"Reise 東京","timezone":"UTC","start":"2099-07-04T08:00:00Z","end":"2099-07-04T08:30:01Z",
			"enabledAutoRecordMeeting":false,"enabledJoinBeforeHost":false,"allowAnyUserToBeCoHost":false}`, 200, reply})
		if m, err := c.Create(t.Context(), Webex, testGrant, scheduled()); !errors.Is(err, ErrAmbiguous) || m.JoinURL != "" {
			t.Errorf("accepted %s", reply)
		}
	}
}
