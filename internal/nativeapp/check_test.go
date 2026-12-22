package nativeapp

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A server as people run one: on its own port, below a sub-domain, behind a
// proxy that keeps /.well-known for itself. The check asks for the files on
// port 443 whatever port the server is on.
func TestCheck(t *testing.T) {
	json := func(b string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(b))
		}
	}
	const links, apple, native = "/.well-known/assetlinks.json", "/.well-known/apple-app-site-association", "/api/v1/apps/native"
	good := map[string]http.HandlerFunc{links: json(string(AssetLinks())), apple: json(string(AppleAppSiteAssociation())),
		native: json(`{"api":1,"webSignin":{"passkeys":true}}`)}
	with := func(path string, h http.HandlerFunc) map[string]http.HandlerFunc {
		m := map[string]http.HandlerFunc{}
		for k, v := range good {
			m[k] = v
		}
		m[path] = h
		return m
	}
	for _, c := range []struct {
		name, origin string
		routes       map[string]http.HandlerFunc
		// ok is each finding in order: address, page, Android, Apple.
		ok      string
		problem string
	}{
		{"all right", "https://hearth.example.com", good, "yyyy", ""},
		{"its own port", "https://files.home.example.com:8443", good, "yyyy", ""},
		{"a proxy's 404", "https://hearth.example.com", with(links, http.NotFound), "yyny", "it answers 404"},
		{"a proxy's redirect", "https://hearth.example.com", with(links, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://www.example.com/", http.StatusFound)
		}), "yyny", "redirects to https://www.example.com/"},
		{"another app's file", "https://hearth.example.com", with(links, json(`[]`)), "yyny", "something other than Hearth"},
		{"a page for everything", "https://hearth.example.com", with(links, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
		}), "yyny", "not application/json"},
		{"an older Hearth", "https://hearth.example.com", with(native, json(`{"api":1}`)), "ynyy", "not this version"},
		{"an IP address", "https://192.0.2.4", good, "nyyy", "need a host name"},
	} {
		mux := http.NewServeMux()
		for path, h := range c.routes {
			mux.HandleFunc(path, h)
		}
		srv := httptest.NewTLSServer(mux)
		origin, _ := url.Parse(c.origin)
		asked := map[string]bool{}
		client := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			// Every address is the test's server; which was asked is kept.
			Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // the test's own server
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					asked[addr] = true
					return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
				}},
		}
		got, problems := "", ""
		for _, f := range Check(t.Context(), client, origin) {
			if f.OK {
				got += "y"
			} else {
				got += "n"
				problems += f.Problem
			}
		}
		srv.Close()
		if got != c.ok || !strings.Contains(problems, c.problem) {
			t.Errorf("%s: %s (%s), want %s with %q", c.name, got, problems, c.ok, c.problem)
		}
		if !asked[origin.Hostname()+":443"] {
			t.Errorf("%s: port 443 was not asked: %v", c.name, asked)
		}
	}
}
