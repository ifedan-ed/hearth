package httpapi_test

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crypto/sha256"

	"hearth/internal/appreleases"
	"hearth/internal/config"
)

// The links an operator sends (hearth releases link): Install for an
// iPhone, the file for Android, plain words when it is over, and nothing
// kept by a cache, a search engine or the next site.
func TestAppLink(t *testing.T) {
	dir, builds, _ := releasesDir(t)
	e := newEnv(t, func(c *config.Config) {
		c.AppReleasesDir = dir
		u := *c.PublicURL
		u.Scheme = "https"
		c.PublicURL = &u
	})
	tokens, err := appreleases.NewTokens(e.cfg.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	link := func(file string, ttl time.Duration) (string, time.Time) {
		sum := sha256.Sum256(builds[file])
		token, ends, err := tokens.Mint(appreleases.Release{SHA256: hex.EncodeToString(sum[:])}, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return e.base + appreleases.LinkPath + token, ends
	}
	private := func(h interface{ Get(string) string }) {
		t.Helper()
		if h.Get("Cache-Control") != "no-store" || !strings.Contains(h.Get("X-Robots-Tag"), "noindex") || h.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("headers: %q %q %q", h.Get("Cache-Control"), h.Get("X-Robots-Tag"), h.Get("Referrer-Policy"))
		}
	}

	ios, ends := link("ios/talk-0.1.0-1.ipa", 7*24*time.Hour)
	res, body := bareGet(t, ios)
	page := string(body)
	for _, want := range []string{"<h1>Hearth Talk</h1>", "Version 0.1.0 (1)", ends.Format("2 January 2006 at 15:04 UTC"),
		`href="itms-services://?action=download-manifest&amp;url=https%3A%2F%2F`, `content="noindex, nofollow"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the page:\n%s", want, page)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); res.StatusCode != 200 || !strings.HasPrefix(csp, "default-src 'none'; style-src 'sha256-") || strings.Contains(page, "<script") {
		t.Errorf("page: %d %s", res.StatusCode, csp)
	}
	private(res.Header)
	// iOS's own installer goes on with the same token.
	if res, _ := bareGet(t, ios+"/manifest.plist"); res.StatusCode != 200 {
		t.Errorf("manifest: %d", res.StatusCode)
	} else {
		private(res.Header)
	}

	android, _ := link("android/hearth-1.2.0-8.apk", time.Hour)
	res, body = bareGet(t, android)
	if res.StatusCode != 200 || string(body) != "old apk" || res.Header.Get("Content-Type") != "application/vnd.android.package-archive" ||
		!strings.Contains(res.Header.Get("Content-Disposition"), "attachment") || !strings.Contains(res.Header.Get("Content-Disposition"), "hearth-1.2.0-8.apk") {
		t.Errorf("apk: %d %s %v", res.StatusCode, body, res.Header)
	}
	private(res.Header)

	over, _ := link("ios/hearth-1.3.0-9.ipa", time.Nanosecond)
	time.Sleep(time.Second)
	for u, want := range map[string]struct {
		status int
		text   string
	}{
		over:                     {410, "This link has ended"},
		android[:len(android)-3]: {404, "This link does not work"},
		e.base + appreleases.LinkPath + "nothing": {404, "This link does not work"},
	} {
		res, body := bareGet(t, u)
		if res.StatusCode != want.status || !strings.Contains(string(body), want.text) || strings.Contains(string(body), "Install") {
			t.Errorf("%s: %d %s", want.text, res.StatusCode, body)
		}
		private(res.Header)
	}

	// Each link is asked so often at most, whoever asks; another one is
	// not held up by it.
	last := 0
	for range 61 {
		res, _ := bareGet(t, android)
		last = res.StatusCode
	}
	if last != 429 {
		t.Errorf("the 62nd request: %d", last)
	}
	if res, _ := bareGet(t, ios); res.StatusCode != 200 {
		t.Errorf("another link meanwhile: %d", res.StatusCode)
	}

	// A build taken out of the folder ends its links.
	_ = os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"schema":1,"releases":[]}`), 0o600)
	if res, body := bareGet(t, ios); res.StatusCode != 410 || !strings.Contains(string(body), "This link has ended") {
		t.Errorf("removed build: %d", res.StatusCode)
	}
}
