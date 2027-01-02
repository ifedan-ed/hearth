package conferenceapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

const (
	testState   = "fresh_state_for_a_single_session_M9q"
	testCode    = "one-time/+code?="
	testRefresh = "first/refresh+token="
)

func testConfig(p Provider) OAuthConfig {
	return OAuthConfig{
		Provider: p, ClientID: "test-client", ClientSecret: "private-secret",
		RedirectURL: "https://hearth.example/oauth/" + string(p) + "/callback",
	}
}

func TestOAuthFlow(t *testing.T) {
	const meetScope = "https://www.googleapis.com/auth/meetings.space.created"
	const zoomScopes = "meeting:write:meeting meeting:update:meeting meeting:delete:meeting user:read:user"
	const teamsBase = "login.microsoftonline.com/organizations/oauth2/v2.0/"
	for _, tc := range []struct {
		p                                       Provider
		auth, token, requestScope, grantedScope string
	}{
		{GoogleMeet, "accounts.google.com/o/oauth2/v2/auth", "oauth2.googleapis.com/token",
			meetScope + " openid email", "openid https://www.googleapis.com/auth/userinfo.email " + meetScope},
		{Zoom, "zoom.us/oauth/authorize", "zoom.us/oauth/token", zoomScopes, zoomScopes},
		{Teams, teamsBase + "authorize", teamsBase + "token", "OnlineMeetings.ReadWrite User.Read offline_access",
			"https://graph.microsoft.com/User.Read https://graph.microsoft.com/OnlineMeetings.ReadWrite"},
		{Webex, "webexapis.com/v1/authorize", "webexapis.com/v1/access_token",
			"meeting:schedules_write meeting:schedules_read spark:people_read",
			"spark:people_read meeting:schedules_read meeting:schedules_write"},
	} {
		t.Run(string(tc.p), func(t *testing.T) {
			cfg := testConfig(tc.p)
			auth, err := cfg.Authorize(testState)
			if err != nil {
				t.Fatal(err)
			}
			want := url.Values{
				"client_id": {cfg.ClientID}, "response_type": {"code"}, "state": {testState},
				"redirect_uri": {cfg.RedirectURL}, "scope": {tc.requestScope},
			}
			if tc.p == GoogleMeet {
				want.Set("access_type", "offline")
				want.Set("prompt", "consent")
			}
			if tc.p != Zoom {
				other, err := cfg.Authorize(testState + "2")
				if err != nil || len(auth.Verifier) < 43 || auth.Verifier == other.Verifier {
					t.Fatal("expected independent PKCE verifiers")
				}
				want.Set("code_challenge", oauth2.S256ChallengeFromVerifier(auth.Verifier))
				want.Set("code_challenge_method", "S256")
			} else if auth.Verifier != "" {
				t.Fatal("unexpected public client flow")
			}
			if auth.URL != "https://"+tc.auth+"?"+want.Encode() {
				t.Fatal("unexpected authorization request")
			}

			var calls atomic.Int32
			c := tlsClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.TLS == nil || r.Method != "POST" || r.Host+r.RequestURI != tc.token ||
					r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
					t.Error("unsafe token request")
				}
				form := url.Values{}
				if tc.p == Zoom {
					id, secret, ok := r.BasicAuth()
					if !ok || id != cfg.ClientID || secret != cfg.ClientSecret {
						t.Error("expected confidential client authentication")
					}
				} else {
					if r.Header.Get("Authorization") != "" {
						t.Error("unexpected authorization header")
					}
					form.Set("client_id", cfg.ClientID)
					form.Set("client_secret", cfg.ClientSecret)
				}
				response := map[string]any{"token_type": "bearer", "expires_in": 3600}
				if tc.p == Webex {
					// Webex's documented reply names no token type.
					delete(response, "token_type")
				}
				switch calls.Add(1) {
				case 1:
					form.Set("grant_type", "authorization_code")
					form.Set("redirect_uri", cfg.RedirectURL)
					form.Set("code", testCode)
					if auth.Verifier != "" {
						form.Set("code_verifier", auth.Verifier)
					}
					response["access_token"], response["refresh_token"] = testGrant, testRefresh
					response["scope"] = tc.grantedScope
				case 2:
					form.Set("grant_type", "refresh_token")
					form.Set("refresh_token", testRefresh)
					response["access_token"] = "new-grant"
					if tc.p != GoogleMeet {
						response["refresh_token"] = "rotated"
					}
				default:
					t.Error("unexpected repeated token exchange")
				}
				if !reflect.DeepEqual(form, r.PostForm) {
					t.Error("unexpected credentials or form fields")
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(response)
			})
			// A client attached to an outer context cannot receive credentials.
			ctx := context.WithValue(t.Context(), oauth2.HTTPClient, scripted(t).http)
			before := time.Now()
			first, err := c.Exchange(ctx, cfg, testCode, auth.Verifier)
			if err != nil || first.AccessToken != testGrant || first.RefreshToken != testRefresh ||
				first.Expiry.Before(before.Add(time.Hour)) || first.Expiry.After(time.Now().Add(time.Hour)) {
				t.Fatalf("exchange failed: %v", err)
			}
			next, err := c.Refresh(ctx, cfg, first.RefreshToken)
			wantRefresh := "rotated"
			if tc.p == GoogleMeet {
				wantRefresh = testRefresh
			}
			if err != nil || calls.Load() != 2 || next.AccessToken != "new-grant" || next.RefreshToken != wantRefresh {
				t.Fatalf("refresh failed: %v", err)
			}
		})
	}
}

func TestOAuthFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"expired", 400, `{"error":"invalid_grant","error_description":"private"}`, ErrAuth},
		{"scope", 400, `{"error":"invalid_scope"}`, ErrForbidden},
		{"consent", 200, `{"error":"consent_required"}`, ErrAuth},
		{"unauthorized", 401, "private", ErrAuth},
		{"disabled", 403, "private", ErrForbidden},
		{"limited", 429, "private", ErrRateLimited},
		{"redirect", 307, "private", ErrAmbiguous},
		{"server", 500, `{"error":"invalid_grant"}`, ErrAmbiguous},
		{"malformed", 200, "private", ErrAmbiguous},
		{"oversize", 200, strings.Repeat(" ", maxReply) + `{"access_token":"private"}`, ErrAmbiguous},
		{"incorrect type", 200, `{"access_token":"private","token_type":"mac","expires_in":3600}`, ErrAmbiguous},
		{"missing lifetime", 200, `{"access_token":"private","token_type":"Bearer"}`, ErrAmbiguous},
		{"invalid bearer", 200, `{"access_token":"private\r\n","token_type":"Bearer","expires_in":3600}`, ErrAmbiguous},
		{"partial scope", 200, `{"access_token":"private","token_type":"Bearer","expires_in":3600,"scope":"user:read:user"}`, ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := tlsClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "90")
				w.Header().Set("Location", "https://zoom.us/private")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			result, err := c.Refresh(t.Context(), testConfig(Zoom), testRefresh)
			if !errors.Is(err, tc.want) || calls.Load() != 1 || result != (Tokens{}) ||
				strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), testRefresh) {
				t.Fatal("unexpected token error, leaked credentials or repeated request")
			}
			if tc.status == 429 && RetryAfter(err) != 90*time.Second {
				t.Fatal("missing backoff")
			}
		})
	}
}

// A connection that was never made is told apart from a reply that was
// lost: only then is the old refresh token known to be good still.
func TestOAuthNotSent(t *testing.T) {
	c := tlsClient(t, func(http.ResponseWriter, *http.Request) { t.Error("a request arrived") })
	c.http.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "private"}}
	}
	if _, err := c.Refresh(t.Context(), testConfig(Zoom), testRefresh); !errors.Is(err, ErrNotDispatched) || errors.Is(err, ErrAmbiguous) ||
		strings.Contains(err.Error(), "private") {
		t.Fatalf("a request that was not sent: %v", err)
	}
	// Broken after it was opened: the outcome is unknown.
	c = tlsClient(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	if _, err := c.Refresh(t.Context(), testConfig(Zoom), testRefresh); !errors.Is(err, ErrAmbiguous) || errors.Is(err, ErrNotDispatched) {
		t.Fatalf("a lost reply: %v", err)
	}
}

func TestOAuthRequiresOfflineGrant(t *testing.T) {
	c := tlsClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"private","token_type":"Bearer","expires_in":3600}`)
	})
	result, err := c.Exchange(t.Context(), testConfig(Zoom), testCode, "")
	if !errors.Is(err, ErrAuth) || result != (Tokens{}) {
		t.Fatal("accepted a connection without offline access")
	}
}

func TestOAuthPreflight(t *testing.T) {
	cfg := testConfig(GoogleMeet)
	c := scripted(t)
	ctx := t.Context()
	for _, state := range []string{"", "short", testState + "?", testState + "\n", strings.Repeat("a", 257)} {
		if _, err := cfg.Authorize(state); !errors.Is(err, ErrInvalid) {
			t.Error("accepted invalid state")
		}
	}
	for _, redirect := range []string{"http://example.org/cb", "https://user@org.example/cb", "https:///cb",
		"https://example.org/?code=x", "https://example.org/#app", "https://example.org:90000/path"} {
		bad := cfg
		bad.RedirectURL = redirect
		if _, err := bad.Authorize(testState); !errors.Is(err, ErrInvalid) {
			t.Error("accepted invalid redirect")
		}
	}
	bad := cfg
	bad.ClientSecret = bad.ClientID
	if _, err := bad.Authorize(testState); !errors.Is(err, ErrInvalid) {
		t.Error("exposed a client secret as the public client ID")
	}
	bad.ClientSecret = ""
	if _, err := c.Refresh(ctx, bad, testRefresh); !errors.Is(err, ErrInvalid) {
		t.Error("accepted incomplete client registration")
	}
	if _, err := c.Refresh(ctx, testConfig("other"), testRefresh); !errors.Is(err, ErrUnsupported) {
		t.Error("accepted unknown provider")
	}
	for _, item := range []struct {
		p              Provider
		code, verifier string
	}{
		{GoogleMeet, testCode, ""}, {Teams, testCode, "short"}, {Teams, testCode, strings.Repeat("x", 129)},
		{Zoom, testCode, strings.Repeat("x", 43)}, {Zoom, "", ""}, {Zoom, testCode + "\n", ""},
	} {
		if _, err := c.Exchange(ctx, testConfig(item.p), item.code, item.verifier); !errors.Is(err, ErrInvalid) {
			t.Error("accepted invalid exchange parameters")
		}
	}
	if _, err := c.Refresh(ctx, cfg, testRefresh+"\n"); !errors.Is(err, ErrInvalid) {
		t.Error("accepted invalid refresh")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Exchange(cancelled, testConfig(Zoom), testCode, ""); !errors.Is(err, context.Canceled) {
		t.Error("accepted cancelled exchange")
	}
	if _, err := c.Refresh(cancelled, cfg, testRefresh); !errors.Is(err, context.Canceled) {
		t.Error("accepted cancelled refresh")
	}
}

func TestOAuthRedaction(t *testing.T) {
	cfg := testConfig(GoogleMeet)
	auth, err := cfg.Authorize(testState)
	if err != nil {
		t.Fatal(err)
	}
	tokens := Tokens{AccessToken: testGrant, RefreshToken: testRefresh}
	for _, item := range []any{cfg, &cfg, auth, &auth, tokens, &tokens} {
		data, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		rendered := fmt.Sprintf("%+v %#v %s", item, item, data)
		for _, secret := range []string{cfg.ClientSecret, testState, auth.Verifier, testGrant, testRefresh} {
			if strings.Contains(rendered, secret) {
				t.Fatal("rendered private OAuth data")
			}
		}
	}
}
