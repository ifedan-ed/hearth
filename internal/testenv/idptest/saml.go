package idptest

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Keycloak as a SAML identity provider (docs/plans/organisations.md,
// section 16): the same throwaway container and realm, with a SAML client
// for Hearth made from Hearth's own service provider metadata, as an
// admin of a real organisation would import it.

// SAMLMetadataURL is the realm's SAML identity provider metadata.
func (p *IdP) SAMLMetadataURL() string { return p.adminURL + "/realms/hearth/protocol/saml/descriptor" }

// SAMLOptions are the SAML client's switches.
type SAMLOptions struct {
	// Encrypt: Keycloak encrypts assertions to Hearth's key.
	Encrypt bool
}

// SAMLClient makes (or makes again) Keycloak's SAML client for Hearth
// from Hearth's metadata: assertions signed, a persistent NameID, and the
// attributes uid, mail, displayName and groups (group names, not paths).
func (p *IdP) SAMLClient(t testing.TB, spMetadata []byte, o SAMLOptions) {
	t.Helper()
	if p.Kind != Keycloak {
		t.Skip("SAML is tested against Keycloak")
	}
	tok := p.keycloakToken(t)
	// Keycloak's own reading of the metadata (client-description-converter)
	// gives the client its addresses and Hearth's certificates.
	req, _ := http.NewRequest("POST", p.keycloakAdmin()+"/client-description-converter", bytes.NewReader(spMetadata))
	req.Header.Set("Authorization", tok)
	req.Header.Set("Content-Type", "text/plain")
	res, err := p.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := decode(res, &c); err != nil {
		t.Fatalf("idptest: Keycloak read no client from the metadata: %v", err)
	}
	id, _ := c["clientId"].(string)
	var old []struct{ ID string }
	p.do(t, "GET", p.keycloakAdmin()+"/clients?clientId="+url.QueryEscape(id), tok, nil, &old)
	for _, o := range old {
		p.do(t, "DELETE", p.keycloakAdmin()+"/clients/"+o.ID, tok, nil, nil)
	}
	attrs, _ := c["attributes"].(map[string]any)
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrs["saml.assertion.signature"] = "true"
	attrs["saml.server.signature"] = "true"
	attrs["saml.signature.algorithm"] = "RSA_SHA256"
	attrs["saml.client.signature"] = "true"
	attrs["saml_force_name_id_format"] = "true"
	attrs["saml_name_id_format"] = "persistent"
	attrs["saml.encrypt"] = fmt.Sprint(o.Encrypt)
	if !o.Encrypt {
		delete(attrs, "saml.encryption.certificate")
	}
	c["attributes"] = attrs
	c["enabled"] = true
	c["frontchannelLogout"] = true
	prop := func(name, attr, property string) map[string]any {
		return map[string]any{"name": name, "protocol": "saml", "protocolMapper": "saml-user-property-mapper",
			"config": map[string]any{"user.attribute": property, "attribute.name": attr, "friendly.name": attr,
				"attribute.nameformat": "Basic"}}
	}
	c["protocolMappers"] = []any{
		prop("uid", "uid", "username"),
		prop("mail", "mail", "email"),
		prop("displayName", "displayName", "firstName"),
		map[string]any{"name": "groups", "protocol": "saml", "protocolMapper": "saml-group-membership-mapper",
			"config": map[string]any{"attribute.name": "groups", "friendly.name": "groups", "attribute.nameformat": "Basic",
				"full.path": "false", "single": "true"}},
	}
	p.do(t, "POST", p.keycloakAdmin()+"/clients", tok, c, nil)
}

// SAMLBrowser is a person's browser at the provider: its cookies stay,
// so a later sign-out at the provider is the same session's.
type SAMLBrowser struct {
	p *IdP
	c *http.Client
}

// Browser is a new browser (its own cookies).
func (p *IdP) Browser() *SAMLBrowser {
	jar, _ := cookiejar.New(nil)
	return &SAMLBrowser{p: p, c: &http.Client{Jar: jar, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// postForm is the auto-submitting form a SAML page carries (Keycloak's
// answer, its logout request or response): where it posts, and its
// fields.
var (
	formTag   = regexp.MustCompile(`(?is)<form[^>]*method="post"[^>]*action="([^"]+)"|<form[^>]*action="([^"]+)"[^>]*method="post"`)
	formInput = regexp.MustCompile(`(?is)<input[^>]*name="(SAMLResponse|SAMLRequest|RelayState)"[^>]*value="([^"]*)"`)
)

// samlForm reads a page's SAML form; ok false when there is none.
func samlForm(page []byte) (string, url.Values, bool) {
	m := formTag.FindSubmatch(page)
	if m == nil {
		return "", nil, false
	}
	action := string(m[1]) + string(m[2])
	v := url.Values{}
	for _, in := range formInput.FindAllSubmatch(page, -1) {
		v.Set(string(in[1]), html.UnescapeString(string(in[2])))
	}
	if v.Get("SAMLResponse") == "" && v.Get("SAMLRequest") == "" {
		return "", nil, false
	}
	return html.UnescapeString(action), v, true
}

// Login signs user in at the provider from Hearth's redirect to it
// (authnURL) and returns what the browser would post to Hearth's ACS: the
// address and the form.
func (b *SAMLBrowser) Login(t testing.TB, authnURL, user, password string) (string, url.Values) {
	t.Helper()
	to, form, err := b.follow(authnURL, user, password)
	if err != nil {
		t.Fatal(err)
	}
	if form == nil {
		t.Fatalf("idptest: the provider sent the browser to %s with no answer", to)
	}
	return to, form
}

// Follow goes to u at the provider (a logout request, say) and returns
// where it sends the browser back: an address (the redirect binding) or a
// form to post (the POST binding).
func (b *SAMLBrowser) Follow(t testing.TB, u string) (string, url.Values) {
	t.Helper()
	to, form, err := b.follow(u, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return to, form
}

// TryFollow is Follow returning trouble (a login form where a session
// was expected) as an error.
func (b *SAMLBrowser) TryFollow(u string) (string, url.Values, error) { return b.follow(u, "", "") }

// follow walks the provider's pages from u, signing in with user when its
// login form comes, until the browser is sent away from the provider.
func (b *SAMLBrowser) follow(u, user, password string) (string, url.Values, error) {
	iss, _ := url.Parse(b.p.Issuer)
	next, _ := url.Parse(u)
	var res *http.Response
	var err error
	for range 20 {
		if res == nil {
			if res, err = b.c.Get(next.String()); err != nil {
				return "", nil, err
			}
		}
		page, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		res.Body.Close()
		switch {
		case res.StatusCode >= 300 && res.StatusCode < 400:
			loc, err := res.Request.URL.Parse(res.Header.Get("Location"))
			if err != nil {
				return "", nil, err
			}
			if loc.Host != iss.Host {
				return loc.String(), nil, nil
			}
			next, res = loc, nil
		case res.StatusCode == http.StatusOK:
			if os.Getenv("IDP_TEST_DUMP") != "" {
				_ = os.WriteFile(os.Getenv("IDP_TEST_DUMP"), page, 0o600)
			}
			if action, form, ok := samlForm(page); ok {
				return action, form, nil
			}
			if user == "" {
				return "", nil, fmt.Errorf("idptest: a page with no SAML form at %s: %.300s", res.Request.URL, page)
			}
			if res, err = keycloakPost(b.c, res.Request.URL, page, user, password); err != nil {
				return "", nil, err
			}
			user = "" // once: the login form again is a refusal
		default:
			return "", nil, fmt.Errorf("idptest: %s answered %d: %.300s", res.Request.URL, res.StatusCode, page)
		}
	}
	return "", nil, errors.New("idptest: too many redirects")
}

// PostBack posts a provider's form (from Login or Follow) to where it
// goes, as the page would, without following the answer; it returns the
// answer's Location.
func PostBack(t testing.TB, c *http.Client, action string, form url.Values) string {
	t.Helper()
	req, _ := http.NewRequest("POST", action, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.Header.Get("Location")
}
