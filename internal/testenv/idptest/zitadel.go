package idptest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Zitadel's side. Its own login UI (v2, a separate container) is not run:
// a sign-in is done as that UI does it, with the login client's token
// through the Session API, so the test bed is one API container and its
// database. The admin calls use the instance owner's token.

func (p *IdP) bearer() string { return "Bearer " + p.admin }

// decode reads a JSON answer, refusing an error status.
func decode(res *http.Response, out any) error {
	if res.StatusCode >= 300 {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// zitadelLogin finishes the authorization request id as user: a session
// with the password checked, then the request linked to it, which gives
// the redirect back to the client.
func (p *IdP) zitadelLogin(id, user, pw string) (*url.URL, error) {
	if p.login == "" {
		return nil, errors.New("idptest: IDP_TEST_LOGIN_TOKEN is not set (Zitadel's login client)")
	}
	login := "Bearer " + p.login
	uid, err := p.zitadelUserID(user)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	var sess struct{ SessionID, SessionToken string }
	if err := p.try("POST", p.adminURL+"/v2/sessions", login, map[string]any{"checks": map[string]any{
		"user": map[string]any{"userId": uid}, "password": map[string]any{"password": pw}}}, &sess); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	var cb struct{ CallbackURL string }
	if err := p.try("POST", p.adminURL+"/v2/oidc/auth_requests/"+url.PathEscape(id), login,
		map[string]any{"session": map[string]any{"sessionId": sess.SessionID, "sessionToken": sess.SessionToken}}, &cb); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	u, err := url.Parse(cb.CallbackURL)
	if err != nil || cb.CallbackURL == "" {
		return nil, fmt.Errorf("idptest: Zitadel gave no callback: %q", cb.CallbackURL)
	}
	return u, nil
}

// zitadelUser is a person's user id, found by username.
func (p *IdP) zitadelUser(t testing.TB, user string) string {
	t.Helper()
	id, err := p.zitadelUserID(user)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (p *IdP) zitadelUserID(user string) (string, error) {
	var found struct {
		Result []struct{ UserID string }
	}
	if err := p.try("POST", p.adminURL+"/v2/users", p.bearer(), map[string]any{"queries": []any{map[string]any{
		"userNameQuery": map[string]any{"userName": user, "method": "TEXT_QUERY_METHOD_EQUALS"}}}}, &found); err != nil {
		return "", err
	}
	if len(found.Result) != 1 {
		return "", fmt.Errorf("idptest: Zitadel has %d people named %s", len(found.Result), user)
	}
	return found.Result[0].UserID, nil
}

// zitadelProject is the project "hearth" the client and roles are in.
func (p *IdP) zitadelProject(t testing.TB) string {
	t.Helper()
	var found struct {
		Result []struct{ ID, Name string }
	}
	p.do(t, "POST", p.adminURL+"/management/v1/projects/_search", p.bearer(), map[string]any{}, &found)
	for _, r := range found.Result {
		if r.Name == "hearth" {
			return r.ID
		}
	}
	t.Fatal("idptest: Zitadel has no project hearth")
	return ""
}

// zitadelApp is the client's application, with its OIDC configuration.
func (p *IdP) zitadelApp(t testing.TB, project string) (string, map[string]any) {
	t.Helper()
	var found struct {
		Result []struct {
			ID         string
			OIDCConfig map[string]any `json:"oidcConfig"`
		}
	}
	p.do(t, "POST", p.adminURL+"/management/v1/projects/"+project+"/apps/_search", p.bearer(), map[string]any{}, &found)
	for _, a := range found.Result {
		if a.OIDCConfig["clientId"] == p.ClientID {
			return a.ID, a.OIDCConfig
		}
	}
	t.Fatal("idptest: Zitadel has no app with the client id")
	return "", nil
}

// zitadelBackchannel turns back-channel logout on for the instance (a
// feature switch in v4) and sets the client's address.
func (p *IdP) zitadelBackchannel(t testing.TB, u string) {
	t.Helper()
	// "No changes" (COMMAND-Vigh1): it is on already.
	if err := p.try("PUT", p.adminURL+"/v2/features/instance", p.bearer(), map[string]any{"enableBackChannelLogout": true}, nil); err != nil &&
		!strings.Contains(err.Error(), "COMMAND-Vigh1") {
		t.Skipf("idptest: Zitadel would not turn back-channel logout on: %v", err)
	}
	project := p.zitadelProject(t)
	app, cfg := p.zitadelApp(t, project)
	keep := []string{"redirectUris", "responseTypes", "grantTypes", "appType", "authMethodType", "postLogoutRedirectUris",
		"devMode", "accessTokenType", "accessTokenRoleAssertion", "idTokenRoleAssertion", "idTokenUserinfoAssertion"}
	body := map[string]any{"backChannelLogoutUri": u}
	for _, k := range keep {
		if v, ok := cfg[k]; ok {
			body[k] = v
		}
	}
	if err := p.try("PUT", p.adminURL+"/management/v1/projects/"+project+"/apps/"+app+"/oidc_config", p.bearer(), body, nil); err != nil {
		t.Skipf("idptest: Zitadel took no back-channel logout address: %v", err)
	}
}

// zitadelLogout ends every session of the person (each ending sends the
// back-channel logout when the client has an address).
func (p *IdP) zitadelLogout(t testing.TB, user string) {
	t.Helper()
	var found struct {
		Sessions []struct{ ID string }
	}
	p.do(t, "POST", p.adminURL+"/v2/sessions/search", p.bearer(), map[string]any{"queries": []any{map[string]any{
		"userIdQuery": map[string]any{"id": p.zitadelUser(t, user)}}}}, &found)
	for _, s := range found.Sessions {
		p.do(t, "DELETE", p.adminURL+"/v2/sessions/"+s.ID, p.bearer(), map[string]any{}, nil)
	}
}

// zitadelRevokeRefresh: Zitadel's admin API has no call that takes back
// another person's refresh tokens alone (only their own, or the whole
// person deactivated), so tests of it skip there.
func (p *IdP) zitadelRevokeRefresh(t testing.TB, _ string) {
	t.Skip("idptest: Zitadel has no admin call that revokes one person's refresh tokens")
}

// zitadelRedirect adds a redirect URI to the client's application.
func (p *IdP) zitadelRedirect(t testing.TB, uri string) {
	t.Helper()
	project := p.zitadelProject(t)
	app, cfg := p.zitadelApp(t, project)
	keep := []string{"redirectUris", "responseTypes", "grantTypes", "appType", "authMethodType", "postLogoutRedirectUris",
		"devMode", "accessTokenType", "accessTokenRoleAssertion", "idTokenRoleAssertion", "idTokenUserinfoAssertion", "backChannelLogoutUri"}
	body := map[string]any{}
	for _, k := range keep {
		if v, ok := cfg[k]; ok {
			body[k] = v
		}
	}
	uris, _ := body["redirectUris"].([]any)
	body["redirectUris"] = append(uris, uri)
	p.do(t, "PUT", p.adminURL+"/management/v1/projects/"+project+"/apps/"+app+"/oidc_config", p.bearer(), body, nil)
}
