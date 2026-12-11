// Package mailtest checks the mails Hearth writes, for the tests of every
// package that writes one: Check holds a mail to the rules of the one
// design (both parts, links that work, nothing loaded from elsewhere),
// and Golden compares its parts with the files under testdata/mail.
//
// HEARTH_UPDATE_GOLDEN=1 writes the files instead of comparing (look at
// the diff before committing). Tests run on another machine (the test runner)
// whose files do not come back: a file that differs is also printed as
// one line, "GOLDEN <path> <base64>", which scripts/mail-golden.sh turns
// back into the file here. The design's screenshots are taken from the
// golden HTML files (web/e2e/mail-designs.spec.ts).
package mailtest

import (
	"encoding/base64"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"hearth/internal/mail"
)

// Golden checks msg (Check) and compares its text and HTML parts with
// testdata/mail/<name>.txt and .html in the calling package.
func Golden(t *testing.T, name string, msg mail.Message) {
	t.Helper()
	Check(t, name, msg)
	dir := filepath.Join("testdata", "mail")
	for ext, got := range map[string]string{".txt": "Subject: " + msg.Subject + "\n\n" + msg.Text, ".html": msg.HTML} {
		path := filepath.Join(dir, name+ext)
		if os.Getenv("HEARTH_UPDATE_GOLDEN") != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err == nil && string(want) == got {
			continue
		}
		wd, _ := os.Getwd()
		t.Errorf("%s%s differs from its golden file, or there is none (HEARTH_UPDATE_GOLDEN=1 rewrites it)", name, ext)
		t.Logf("GOLDEN %s %s", golden(wd, path), base64.StdEncoding.EncodeToString([]byte(got)))
	}
}

// golden is path from the module's root (internal/x/testdata/mail/y),
// as the GOLDEN line names it.
func golden(wd, path string) string {
	if i := strings.LastIndex(wd, "/internal/"); i >= 0 {
		return filepath.Join(wd[i+1:], path)
	}
	return path
}

var (
	hrefs = regexp.MustCompile(`href="([^"]*)"`)
	srcs  = regexp.MustCompile(`src="([^"]*)"`)
	// remote is anything that loads from elsewhere besides an image's src.
	remote = regexp.MustCompile(`(?i)<link|<script|url\(|@import`)
)

// Check holds msg to the design's rules: a subject on one line, a text
// part and an HTML part that parses, no template leftovers, every link an
// absolute https (or http for a local test address) URL that is also in
// the text part, every image one of the mail's own inline files, and
// nothing else loaded.
func Check(t *testing.T, name string, msg mail.Message) {
	t.Helper()
	if msg.Subject == "" || strings.ContainsAny(msg.Subject, "\r\n") {
		t.Errorf("%s: subject %q", name, msg.Subject)
	}
	if strings.TrimSpace(msg.Text) == "" || msg.HTML == "" {
		t.Fatalf("%s: a part is empty", name)
	}
	for _, part := range []string{msg.Text, msg.HTML} {
		if strings.Contains(part, "<no value>") || strings.Contains(part, "{{") || strings.Contains(part, "%!") {
			t.Errorf("%s: a template leftover", name)
		}
	}
	if _, err := html.Parse(strings.NewReader(msg.HTML)); err != nil {
		t.Errorf("%s: %v", name, err)
	}
	if len(msg.HTML) > 100_000 {
		t.Errorf("%s: %d bytes of HTML; Gmail clips mails over 102 KB", name, len(msg.HTML))
	}
	for _, m := range hrefs.FindAllStringSubmatch(msg.HTML, -1) {
		raw := html.UnescapeString(m[1])
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			t.Errorf("%s: a broken link %q", name, raw)
		}
		if !strings.Contains(msg.Text, raw) {
			t.Errorf("%s: the link %q is not in the text part", name, raw)
		}
	}
	cids := map[string]bool{}
	for _, a := range msg.Attachments {
		if a.ContentID != "" {
			cids["cid:"+a.ContentID] = true
		}
	}
	for _, m := range srcs.FindAllStringSubmatch(msg.HTML, -1) {
		if !cids[m[1]] {
			t.Errorf("%s: the image %q is not one of the mail's own", name, m[1])
		}
	}
	if remote.MatchString(msg.HTML) {
		t.Errorf("%s: the HTML loads something", name)
	}
}
