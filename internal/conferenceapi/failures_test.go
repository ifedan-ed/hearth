package conferenceapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreflightNeverDispatchesInvalidMutations(t *testing.T) {
	c, ctx := scripted(t), t.Context()
	for _, token := range []string{"", "literal space", "bad\r\nX-Test: value", strings.Repeat("x", 16385)} {
		if _, err := c.Create(ctx, GoogleMeet, token, Schedule{}); !errors.Is(err, ErrInvalid) {
			t.Error("unsafe OAuth credential accepted")
		}
	}
	for p, ids := range map[Provider][]string{
		Zoom:  {"", "0", "-1", "01", "1.0", "1e10", "9223372036854775808", "123/other"},
		Teams: {"", ".", "..", "a/../b", "/", "a%2fb", "a?b", "id#suffix", "https://example.test", "abc\r\n"},
	} {
		for _, id := range ids {
			if _, err := c.Update(ctx, p, testGrant, id, scheduled()); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s update accepted malformed ID", p)
			}
			if err := c.Delete(ctx, p, testGrant, id); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s deletion accepted malformed ID", p)
			}
		}
	}
	for _, name := range []string{"abc-mnop-xyz", "spaces/abc-mnop-xyz", "spaces/../other", "spaces/foo:other", "spaces/a?key"} {
		if err := c.EndActiveConference(ctx, testGrant, name); !errors.Is(err, ErrInvalid) {
			t.Error("Meet accepted a code or malformed resource name")
		}
	}
	for _, p := range []Provider{Zoom, Teams} {
		s := scheduled()
		s.EndsAt = s.StartsAt
		if _, err := c.Create(ctx, p, testGrant, s); !errors.Is(err, ErrInvalid) {
			t.Error("zero duration accepted")
		}
		s = scheduled()
		s.Title = "invalid\nline"
		if _, err := c.Create(ctx, p, testGrant, s); !errors.Is(err, ErrInvalid) {
			t.Error("invalid title accepted")
		}
	}
	s := scheduled()
	s.ExternalID = ""
	if _, err := c.Create(ctx, Teams, testGrant, s); !errors.Is(err, ErrInvalid) {
		t.Error("Teams accepted missing external ID")
	}
	s.EndsAt = s.StartsAt.Add(24*time.Hour + time.Second)
	if _, err := c.Create(ctx, Zoom, testGrant, s); !errors.Is(err, ErrInvalid) {
		t.Error("Zoom accepted an overlong meeting")
	}
	s.StartsAt, s.EndsAt = time.Now().Add(-time.Hour), time.Now()
	if _, err := c.Update(ctx, Zoom, testGrant, "123456789", s); !errors.Is(err, ErrInvalid) {
		t.Error("Zoom accepted a past start")
	}
	if _, err := c.Create(ctx, "other", testGrant, s); !errors.Is(err, ErrUnsupported) {
		t.Error("unknown provider accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Create(cancelled, GoogleMeet, testGrant, s); !errors.Is(err, context.Canceled) || errors.Is(err, ErrAmbiguous) {
		t.Error("already cancelled request should be known unsent")
	}
}

func TestRejectUnsafeGuestLinks(t *testing.T) {
	const zoom = "https://zoom.us/j/123456789"
	const teams = "https://teams.microsoft.com/meet/123456789"
	for _, tc := range []struct {
		p     Provider
		id    string
		links []string
	}{
		{GoogleMeet, "spaces/jQCFfuBOdN5z", []string{
			"http://meet.google.com/abc-mnop-xyz", "https://other.meet.google.com/abc-mnop-xyz",
			meetLink + "?authuser=1", meetLink + "#host", meetLink + "/extra",
		}},
		{Zoom, "123456789", []string{
			"https://zoom.us/s/123456789", "https://zoom.us/j/987654321",
			"https://zoom.us.evil.test/j/123456789", "https://fakezoom.us/j/123456789",
			"https://zoom.us@evil.test/j/123456789", "https://user@zoom.us/j/123456789",
			"https://zoom.us:444/j/123456789", "https://zoom.us/j%2f123456789",
			zoom + "?zak=host", zoom + "?pwd=visitor&zak=host", zoom + "?pwd=visitor%26zak%3Dhost",
			zoom + "?pwd=x&pwd=y", zoom + "?pwd=bad%0dvalue", zoom + "?%7Aak=x", zoom + "#token",
		}},
		{Webex, "0123456789abcdef0123456789abcdef", []string{
			"http://example.webex.com/example/j.php?MTID=m0123456789abcdef0123456789abcdef",
			"https://example.webex.com.evil.test/example/j.php?MTID=m0123456789abcdef0123456789abcdef",
			"https://example.webex.com/other/j.php?MTID=m0123456789abcdef0123456789abcdef",
			"https://example.webex.com/example/m.php?MTID=m0123456789abcdef0123456789abcdef",
			"https://webex.com/webex/j.php?MTID=m0123456789abcdef0123456789abcdef",
			"https://user@example.webex.com/example/j.php?MTID=m0123456789abcdef0123456789abcdef",
			webexLink + "&host=1", webexLink + "#x", "https://example.webex.com/example/j.php?MTID=host",
			"https://example.webex.com/example/j.php?MTID=m0123456789abcdef0123456789abcdef&MTID=m0123456789abcdef0123456789abcdef",
		}},
		{Teams, "MSox", []string{
			teams, teams + "?p=x&token=y", teams + "?p=x&p=y", teams + "?p=x#",
			"https://teams.microsoft.com@evil.test/meet/123?p=p", "https://teams.live.com/meet/123?p=p",
			"https://teams.microsoft.com/l/meetup-join/../../other", teamsLink + "&redirect=other",
			"https://teams.microsoft.com/l/meetup-join/19%3ameeting_abc%40thread.v2/0?context=broken",
		}},
	} {
		for i, link := range tc.links {
			if ValidJoinURL(tc.p, tc.id, link) {
				t.Errorf("%s link %d accepted", tc.p, i)
			}
		}
	}
	if !ValidJoinURL(Zoom, "123456789", zoom) || !ValidJoinURL(Teams, "id_19:meeting_abc@thread.skype", teamsLink) ||
		!ValidJoinURL(Webex, "0123456789abcdef0123456789abcdef", webexLink) {
		t.Error("valid guest link rejected")
	}
}

func TestAmbiguousCreationNeverPublishesOrRetries(t *testing.T) {
	for _, tc := range []struct {
		name         string
		p            Provider
		status       int
		response, id string
	}{
		{"missing-link", Zoom, 201, `{"id":123,"start_url":"https://zoom.us/s/123?zak=host"}`, "123"},
		{"host-path", Zoom, 201, `{"id":123,"join_url":"https://zoom.us/s/123?zak=host"}`, "123"},
		{"same-as-start", Zoom, 201, `{"id":123,"join_url":"https://zoom.us/j/123","start_url":"https://zoom.us/j/123"}`, "123"},
		{"reflected-grant", Zoom, 201, `{"id":123,"join_url":"https://zoom.us/j/123?pwd=%74est-grant_6F.8a9"}`, "123"},
		{"personal", Zoom, 201, `{"id":123,"join_url":"https://zoom.us/j/123","settings":{"use_pmi":true}}`, ""},
		{"personal-id", Zoom, 201, `{"id":123,"pmi":"123","join_url":"https://zoom.us/j/123"}`, ""},
		{"personal-number", Zoom, 201, `{"id":123,"pmi":123,"join_url":"https://zoom.us/j/123"}`, ""},
		{"recurring", Zoom, 201, `{"id":123,"join_url":"https://zoom.us/j/123","type":8}`, ""},
		{"duplicate-field", Zoom, 201, `{"id":123,"id":456,"join_url":"https://zoom.us/j/456"}`, ""},
		{"truncated", Zoom, 201, `{"id":123`, ""},
		{"unexpected-status", Zoom, 200, `{"id":123,"join_url":"https://zoom.us/j/123"}`, ""},
		{"extra-json", GoogleMeet, 200, `{"name":"spaces/abc","meetingUri":"` + meetLink + `"}{}`, ""},
		{"oversize", GoogleMeet, 200, `{"extra":"` + strings.Repeat("a", maxReply) + `"}`, ""},
		{"wrong-code", GoogleMeet, 200, `{"name":"spaces/abc","meetingUri":"` + meetLink + `","meetingCode":"aaa-bbbb-ccc"}`, "spaces/abc"},
		{"wrong-external-id", Teams, 200, `{"id":"MSox","externalId":"another","joinWebUrl":"` + teamsLink + `"}`, ""},
		{"unusable-link", Teams, 201, `{"id":"MSox","joinUrl":"` + teamsLink + `"}`, "MSox"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := tlsClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.response)
			})
			m, err := c.Create(t.Context(), tc.p, testGrant, scheduled())
			if !errors.Is(err, ErrAmbiguous) || m.ID != tc.id || m.JoinURL != "" || calls.Load() != 1 {
				t.Error("unsafe or malformed create result failed to stay pending")
			}
		})
	}
}

func TestTeamsUpdateRejectsDifferentMeeting(t *testing.T) {
	c := scripted(t, step{"PATCH", "graph.microsoft.com/v1.0/me/onlineMeetings/original",
		`{"subject":"Reise 東京","startDateTime":"2099-07-04T08:00:00Z","endDateTime":"2099-07-04T08:30:01Z"}`, 200,
		`{"externalId":"occurrence-42","id":"different","joinWebUrl":"` + teamsLink + `"}`})
	m, err := c.Update(t.Context(), Teams, testGrant, "original", scheduled())
	if !errors.Is(err, ErrAmbiguous) || m != (Meeting{}) {
		t.Error("updated occurrence took another meeting's ID or join URL")
	}
}

func TestProviderErrorHandling(t *testing.T) {
	for status, want := range map[int]error{
		302: ErrAmbiguous, 307: ErrAmbiguous, 400: ErrRejected, 401: ErrAuth, 403: ErrForbidden,
		404: ErrNotFound, 408: ErrAmbiguous, 429: ErrRateLimited, 500: ErrAmbiguous, 503: ErrAmbiguous,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			c := tlsClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "https://api.zoom.us/secret-redirect")
				w.Header().Set("Retry-After", "90")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "secret-body "+testGrant)
			})
			m, err := c.Create(t.Context(), Zoom, testGrant, scheduled())
			if !errors.Is(err, want) || m != (Meeting{}) || calls.Load() != 1 {
				t.Fatalf("unexpected result for HTTP %d", status)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), testGrant) {
				t.Error("provider error disclosed response data")
			}
			if status == 429 {
				if RetryAfter(fmt.Errorf("booking: %w", err)) != 90*time.Second {
					t.Error("lost provider retry delay")
				}
			} else if RetryAfter(err) != 0 {
				t.Error("rate limit attached to a different error")
			}
		})
	}
	if got := retryDelay(time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)); got < 59*time.Minute || got > time.Hour {
		t.Error("HTTP-date retry delay lost")
	}
	for _, bad := range []string{"", "-2", "99999999999999999999", "invalid"} {
		if retryDelay(bad) != 0 {
			t.Error("invalid retry delay accepted")
		}
	}
}

func TestCancellationAfterDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	c := tlsClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("cancelled request stayed open")
		}
	})
	m, err := c.Create(ctx, GoogleMeet, testGrant, scheduled())
	if m != (Meeting{}) || !errors.Is(err, context.Canceled) || !errors.Is(err, ErrAmbiguous) || calls.Load() != 1 {
		t.Error("lost cancellation or retried a possibly successful create")
	}
}

func TestConcurrentGrantsStaySeparate(t *testing.T) {
	var calls atomic.Int32
	c := tlsClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		id := strings.TrimPrefix(r.URL.Path, "/v2/meetings/")
		if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer grant-"+id {
			t.Error("mixed delegated grants")
		}
		w.WriteHeader(204)
	})
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			id := fmt.Sprint(123456789 + i)
			if err := c.Delete(t.Context(), Zoom, "grant-"+id, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 12 {
		t.Error("unexpected concurrent call count")
	}
}
