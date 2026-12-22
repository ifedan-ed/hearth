package conferenceapi

import (
	"errors"
	"strings"
	"testing"
)

const (
	googleInfo = "openidconnect.googleapis.com/v1/userinfo"
	zoomInfo   = "api.zoom.us/v2/users/me"
	graphInfo  = "graph.microsoft.com/v1.0/me?$select=id,mail,userPrincipalName"
	graphOrg   = "graph.microsoft.com/v1.0/organization?$select=id"
	webexInfo  = "webexapis.com/v1/people/me"
)

func TestIdentity(t *testing.T) {
	const email = "organiser@example.org"
	for _, tc := range []struct {
		name  string
		want  Host
		steps []step
	}{
		{"Google", Host{GoogleMeet, "", "123", email}, []step{
			{"GET", googleInfo, "", 200, `{"sub":"123","email":"organiser@example.org","email_verified":true,"hd":"example.org"}`},
		}},
		{"Google unverified", Host{GoogleMeet, "", "123", ""}, []step{
			{"GET", googleInfo, "", 200, `{"sub":"123","email":"organiser@example.org","email_verified":false}`},
		}},
		{"Zoom", Host{Zoom, "org_1", "id-1", email}, []step{
			{"GET", zoomInfo, "", 200, `{"id":"id-1","account_id":"org_1","email":"organiser@example.org","status":"active"}`},
		}},
		{"Zoom invalid label", Host{Zoom, "org_1", "id-1", ""}, []step{
			{"GET", zoomInfo, "", 200, `{"id":"id-1","account_id":"org_1","email":"<organiser@example.org>"}`},
		}},
		{"Teams", Host{Teams, "org-1", "user-2", email}, []step{
			{"GET", graphInfo, "", 200, `{"id":"user-2","mail":"organiser@example.org","userPrincipalName":"guest@example.org"}`},
			{"GET", graphOrg, "", 200, `{"value":[{"id":"org-1"}]}`},
		}},
		{"Webex", Host{Webex, "Y2lzY29zcGFyazovL3VzL09SR0FOSVpBVElPTi8x", "Y2lzY29zcGFyazovL3VzL1BFT1BMRS8y", email}, []step{
			{"GET", webexInfo, "", 200, `{"id":"Y2lzY29zcGFyazovL3VzL1BFT1BMRS8y","orgId":"Y2lzY29zcGFyazovL3VzL09SR0FOSVpBVElPTi8x","emails":["organiser@example.org","other@example.org"],"displayName":"Organiser"}`},
		}},
		{"Teams no mailbox", Host{Teams, "org-1", "user-2", email}, []step{
			{"GET", graphInfo, "", 200, `{"id":"user-2","mail":null,"userPrincipalName":"organiser@example.org"}`},
			{"GET", graphOrg, "", 200, `{"value":[{"id":"org-1"}]}`},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := scripted(t, tc.steps...).Identity(t.Context(), tc.want.Provider, testGrant)
			if err != nil || got != tc.want {
				t.Fatalf("incorrect provider identity: %v", err)
			}
			renamed := got
			renamed.Email = "different@example.org"
			if !got.SameAccount(renamed) {
				t.Error("email change lost original account binding")
			}
			for _, other := range []Host{
				{got.Provider, got.OrganizationID + "a", got.UserID, got.Email},
				{got.Provider, got.OrganizationID, got.UserID + "a", got.Email},
				{"other", got.OrganizationID, got.UserID, got.Email},
			} {
				if got.SameAccount(other) {
					t.Error("matched unrelated account")
				}
			}
		})
	}
	for _, h := range []Host{{}, {Zoom, "", "user", email}, {Teams, "org", "", email}, {GoogleMeet, "org", "user", email},
		{Zoom, "org", "invalid value", email}, {"other", "org", "user", email}, {Webex, "", "user", email}, {Webex, "org", "", email}} {
		if h.SameAccount(h) {
			t.Error("matched incomplete account")
		}
	}
}

func TestIdentityFailure(t *testing.T) {
	me := step{"GET", graphInfo, "", 200, `{"id":"user-2","mail":"organiser@example.org"}`}
	for _, tc := range []struct {
		name  string
		p     Provider
		want  error
		steps []step
	}{
		{"unknown", "other", ErrUnsupported, nil},
		{"Google missing subject", GoogleMeet, ErrIdentity, []step{
			{"GET", googleInfo, "", 200, `{"email":"organiser@example.org","email_verified":true}`},
		}},
		{"Google echoed token", GoogleMeet, ErrIdentity, []step{
			{"GET", googleInfo, "", 200, `{"sub":"` + testGrant + `"}`},
		}},
		{"Zoom inactive", Zoom, ErrForbidden, []step{
			{"GET", zoomInfo, "", 200, `{"id":"user","account_id":"org","status":"inactive"}`},
		}},
		{"Zoom missing account", Zoom, ErrIdentity, []step{
			{"GET", zoomInfo, "", 200, `{"id":"user"}`},
		}},
		{"Teams missing ID", Teams, ErrIdentity, []step{
			{"GET", graphInfo, "", 200, `{"userPrincipalName":"organiser@example.org"}`},
		}},
		{"Teams expired", Teams, ErrAuth, []step{
			me, {"GET", graphOrg, "", 401, `{"error":"private"}`},
		}},
		{"Teams empty organization", Teams, ErrIdentity, []step{
			me, {"GET", graphOrg, "", 200, `{"value":[]}`},
		}},
		{"Teams duplicate ID", Teams, ErrIdentity, []step{
			me, {"GET", graphOrg, "", 200, `{"value":[{"id":"one","id":"two"}]}`},
		}},
		{"Teams two organizations", Teams, ErrIdentity, []step{
			me, {"GET", graphOrg, "", 200, `{"value":[{"id":"org1"},{"id":"org2"}]}`},
		}},
		{"Teams next page", Teams, ErrIdentity, []step{
			me, {"GET", graphOrg, "", 200, `{"value":[{"id":"org1"}],"@odata.nextLink":"https://private.example"}`},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := scripted(t, tc.steps...).Identity(t.Context(), tc.p, testGrant)
			if !errors.Is(err, tc.want) || h != (Host{}) || strings.Contains(err.Error(), "private") {
				t.Error("accepted incomplete identity or leaked provider response")
			}
		})
	}
}
