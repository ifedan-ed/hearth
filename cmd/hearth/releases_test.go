package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/appreleases"
	"hearth/internal/config"
)

func TestReleaseLink(t *testing.T) {
	dir := t.TempDir()
	index := `{"schema":1,"releases":[
		{"platform":"ios","version":"1.4.0","build":12,"date":"2026-12-01T00:00:00Z","file":"ios/hearth-12.ipa","sha256":"` + strings.Repeat("ab", 32) + `","size":3,"bundleId":"com.example"},
		{"platform":"ios","version":"1.3.0","build":9,"date":"2026-11-01T00:00:00Z","file":"ios/hearth-9.ipa","sha256":"` + strings.Repeat("cd", 32) + `","size":3,"bundleId":"com.example"}]}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("https://cloud.example.com")
	cfg := &config.Config{PublicURL: u, AppReleasesDir: dir, MasterKey: bytes.Repeat([]byte{7}, 32)}
	tokens, _ := appreleases.NewTokens(cfg.MasterKey)
	var (
		kept   appreleases.Release
		until  time.Time
		refuse error
	)
	link := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := releaseLink(cfg, args, func(r appreleases.Release, ends time.Time) error {
			if out.Len() > 0 {
				t.Error("the link printed before it was recorded")
			}
			kept, until = r, ends
			return refuse
		}, &out)
		return out.String(), err
	}

	for _, c := range []struct {
		args []string
		sum  string
		days int
	}{
		{[]string{"--app", "hearth", "--platform", "ios"}, "ab", 7},
		{[]string{"--app", "hearth", "--platform", "ios", "--build", "9", "--days", "2"}, "cd", 2},
	} {
		out, err := link(c.args...)
		if err != nil {
			t.Fatal(err)
		}
		_, token, ok := strings.Cut(strings.TrimSpace(out), "https://cloud.example.com/app-install/")
		sum, ends, err := tokens.Check(token)
		if !ok || err != nil || hex.EncodeToString(sum) != strings.Repeat(c.sum, 32) {
			t.Fatalf("%v: %s (%v)", c.args, out, err)
		}
		if left := time.Until(ends).Hours() / 24; left > float64(c.days) || left < float64(c.days)-0.01 {
			t.Errorf("%v: ends in %.2f days", c.args, left)
		}
		// The audit log's entry: the build and the end, not the link.
		target, details := linkEntry(kept, until)
		entry := fmt.Sprint(target, details)
		if kept.SHA256 != strings.Repeat(c.sum, 32) || !until.Equal(ends) || strings.Contains(entry, token) || strings.Contains(entry, "app-install") ||
			details["platform"] != "ios" || details["version"] != kept.Version || details["ends"] != ends.Format(time.RFC3339) {
			t.Errorf("%v: recorded %s", c.args, entry)
		}
	}
	refuse = errors.New("no database")
	if out, err := link("--app", "hearth", "--platform", "ios"); err == nil || out != "" {
		t.Errorf("a link handed out without its entry: %q", out)
	}
	refuse = nil

	for _, args := range [][]string{
		{}, {"--app", "hearth"}, {"--app", "mail", "--platform", "ios"}, {"--app", "hearth", "--platform", "windows"},
		{"--app", "talk", "--platform", "ios"}, {"--app", "hearth", "--platform", "ios", "--build", "5"},
		{"--app", "hearth", "--platform", "ios", "--days", "8"}, {"--app", "hearth", "--platform", "ios", "--days", "0"},
	} {
		if out, err := link(args...); err == nil {
			t.Errorf("%v: %s", args, out)
		}
	}
	u.Scheme = "http"
	if _, err := link("--app", "hearth", "--platform", "ios"); err == nil {
		t.Error("a link made for a server not on https")
	}
}
