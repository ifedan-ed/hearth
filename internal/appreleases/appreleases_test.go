package appreleases

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRelease writes a made-up build and its index entry into dir.
func fakeRelease(t *testing.T, dir, platform, version string, build int, body []byte) Release {
	t.Helper()
	ext := map[string]string{Android: ".apk", IOS: ".ipa"}[platform]
	file := fmt.Sprintf("%s/hearth-%s-%d%s", platform, version, build, ext)
	if err := os.MkdirAll(filepath.Join(dir, platform), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), body, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return Release{Platform: platform, Version: version, Build: build, Commit: "abc1234", Date: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
		File: file, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)), BundleID: "com.maintainer.hearth"}
}

func writeIndex(t *testing.T, dir string, rs ...Release) {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"schema":1,"releases":[`)
	for i, r := range rs {
		if i > 0 {
			b.WriteString(",")
		}
		// An entry with no app is written as the script wrote them before
		// Talk (and is read as Hearth's).
		if r.App != "" {
			fmt.Fprintf(&b, `{"app":%q,`, r.App)
		} else {
			b.WriteString("{")
		}
		fmt.Fprintf(&b, `"platform":%q,"version":%q,"build":%d,"commit":%q,"date":%q,"file":%q,"sha256":%q,"size":%d,"signer":"AA:BB","bundleId":%q}`,
			r.Platform, r.Version, r.Build, r.Commit, r.Date.Format(time.RFC3339), r.File, r.SHA256, r.Size, r.BundleID)
	}
	b.WriteString("]}")
	// As the release script does: write beside, then rename over.
	tmp := filepath.Join(dir, ".index.json.tmp")
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "index.json")); err != nil {
		t.Fatal(err)
	}
}

func TestParseIndex(t *testing.T) {
	good := `{"platform":"android","version":"1.3.0","build":9,"commit":"abc","date":"2026-11-29T12:00:00Z","file":"android/hearth-1.3.0-9.apk","sha256":"` + strings.Repeat("ab", 32) + `","size":10}`
	// The desktop app's builds need no bundle id (only iOS's installer
	// does).
	desktop := `{"platform":"windows","version":"1","build":1,"file":"windows/a.msix","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`
	bad := []string{
		`{"platform":"symbian","version":"1","build":1,"file":"symbian/a.sis","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
		`{"platform":"windows","version":"1","build":1,"file":"linux/a.AppImage","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
		`{"platform":"android","version":"1","build":1,"file":"android/../index.json","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
		`{"platform":"android","version":"1","build":1,"file":"/etc/passwd","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
		`{"platform":"android","version":"1","build":1,"file":"ios/a.ipa","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
		`{"platform":"android","version":"1","build":1,"file":"android/a.apk","sha256":"zz","size":1}`,
		`{"platform":"ios","version":"1","build":1,"file":"ios/a.ipa","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`, // no bundleId
		`{"platform":"android","version":"1","build":0,"file":"android/a.apk","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
		`{"app":"mail","platform":"android","version":"1","build":1,"file":"android/a.apk","sha256":"` + strings.Repeat("ab", 32) + `","size":1}`,
	}
	list, dropped, err := ParseIndex([]byte(`{"schema":1,"releases":[` + good + "," + desktop + "," + strings.Join(bad, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || dropped != len(bad) || list[0].Build != 9 || list[0].Date.IsZero() || list[0].App != AppHearth || list[1].Platform != Windows {
		t.Fatalf("list %+v dropped %d", list, dropped)
	}
	if _, _, err := ParseIndex([]byte(`{"schema":2,"releases":[]}`)); err == nil {
		t.Fatal("schema 2 read")
	}
	if _, _, err := ParseIndex([]byte(`not json`)); err == nil {
		t.Fatal("garbage read")
	}
}

func TestSafePath(t *testing.T) {
	for p, want := range map[string]bool{
		"android/a.apk": true, "ios/x/y.ipa": true,
		"": false, ".": false, "..": false, "../a": false, "a/../../b": false, "a/./b": false, "/a": false,
		"a\\b": false, "a//b": false, "a/": false, "a\x00b": false,
	} {
		if SafePath(p) != want {
			t.Errorf("SafePath(%q) = %v", p, !want)
		}
	}
}

// Only a clean path inside a desktop platform's own folder is a desktop
// file: what a sync token may ask for.
func TestDesktopFile(t *testing.T) {
	for p, want := range map[string]bool{
		"windows/hearth-1.0.0-1.msix": true, "macos/hearth.dmg": true, "linux/x/hearth.AppImage": true,
		"android/a.apk": false, "ios/a.ipa": false, "windows": false, "windows/": false, "linux/../ios/a.ipa": false,
		"windows/../index.json": false, "../windows/a": false, "/linux/a": false, "macos//a": false, "update-linux.json": false,
		"Windows/a.msix": false, "linux\\a": false,
	} {
		if DesktopFile(p) != want {
			t.Errorf("DesktopFile(%q) = %v", p, !want)
		}
	}
	for p, want := range map[string]bool{Windows: true, MacOS: true, Linux: true, Android: false, IOS: false, "": false, "ipados": false} {
		if Desktop(p) != want {
			t.Errorf("Desktop(%q) = %v", p, !want)
		}
	}
}

func TestStoreMissingAndEmpty(t *testing.T) {
	for name, s := range map[string]*Store{"unset": New(""), "missing": New(filepath.Join(t.TempDir(), "none")), "empty": New(t.TempDir())} {
		list, err := s.Releases()
		if err != nil || len(list) != 0 {
			t.Fatalf("%s: %v %v", name, list, err)
		}
		if _, _, err := s.Manifest(Android); !errors.Is(err, ErrNone) {
			t.Fatalf("%s: manifest %v", name, err)
		}
		if _, err := s.Latest(AppHearth, IOS); !errors.Is(err, ErrNone) {
			t.Fatalf("%s: latest %v", name, err)
		}
	}
}

func TestStoreReadsNewIndexAndOpens(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	a9 := fakeRelease(t, dir, Android, "1.3.0", 9, []byte("apk nine"))
	writeIndex(t, dir, a9)
	if r, err := s.Latest(AppHearth, Android); err != nil || r.Build != 9 {
		t.Fatalf("latest %+v %v", r, err)
	}
	// A new release replaces the index; the next read sees it.
	a10 := fakeRelease(t, dir, Android, "1.3.1", 10, []byte("apk ten!"))
	i3 := fakeRelease(t, dir, IOS, "1.3.1", 4, []byte("ipa"))
	writeIndex(t, dir, a10, i3, a9)
	if r, err := s.Latest(AppHearth, Android); err != nil || r.Build != 10 {
		t.Fatalf("latest after replace %+v %v", r, err)
	}
	if r, err := s.Build(AppHearth, Android, 9); err != nil || r.Version != "1.3.0" {
		t.Fatalf("build 9 %+v %v", r, err)
	}
	if r, err := s.FindHash(mustHex(t, i3.SHA256)); err != nil || r.File != i3.File {
		t.Fatalf("by hash %+v %v", r, err)
	}
	r, err := s.Find(a9.File)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.Open(r)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if string(got) != "apk nine" {
		t.Fatalf("opened %q", got)
	}
	// Only listed paths: a traversal or any other file is never found.
	for _, p := range []string{"index.json", "../index.json", "android/../index.json", "update-android.json", "/etc/passwd", "android/other.apk"} {
		if _, err := s.Find(p); !errors.Is(err, ErrNone) {
			t.Fatalf("Find(%q) = %v", p, err)
		}
	}
	// A build being copied in (its size not yet the index's) is not served.
	if err := os.WriteFile(filepath.Join(dir, a10.File), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(a10); err == nil {
		t.Fatal("served a file of the wrong size")
	}
}

func TestStoreRefusesLinkOut(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	secret := []byte("not a build")
	if err := os.WriteFile(filepath.Join(outside, "secret"), secret, 0o644); err != nil {
		t.Fatal(err)
	}
	r := fakeRelease(t, dir, Android, "1.0.0", 1, secret)
	_ = os.Remove(filepath.Join(dir, r.File))
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, r.File)); err != nil {
		t.Fatal(err)
	}
	writeIndex(t, dir, r)
	if f, err := New(dir).Open(r); err == nil {
		f.Close()
		t.Fatal("followed a link out of the folder")
	}
}

func TestManifestExactBytes(t *testing.T) {
	dir := t.TempDir()
	// Odd spacing and key order on purpose: they must come back unchanged.
	raw := []byte(`{"schema":1,"platform":"android", "package":"com.maintainer.hearth","version":"1.3.0","build":9,"file":"android/hearth-1.3.0-9.apk","sha256":"00","size":1,"date":"2026-11-29T12:00:00Z"}` + "\n")
	sig := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 64))
	if err := os.WriteFile(filepath.Join(dir, "update-android.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update-android.json.sig"), []byte(sig+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New(dir)
	m, got, err := s.Manifest(Android)
	if err != nil || !bytes.Equal(m, raw) || got != sig {
		t.Fatalf("manifest %q sig %q err %v", m, got, err)
	}
	if _, _, err := s.Manifest(IOS); !errors.Is(err, ErrNone) {
		t.Fatalf("ios: %v", err)
	}
	// A desktop platform's manifest is read the same way.
	if err := os.WriteFile(filepath.Join(dir, "update-linux.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update-linux.json.sig"), []byte(sig), 0o644); err != nil {
		t.Fatal(err)
	}
	if m, got, err := s.Manifest(Linux); err != nil || !bytes.Equal(m, raw) || got != sig {
		t.Fatalf("linux manifest %q sig %q err %v", m, got, err)
	}
	if _, _, err := s.Manifest("../index"); !errors.Is(err, ErrNone) {
		t.Fatalf("odd platform: %v", err)
	}
	// A signature that is not 64 bytes is refused, never passed on.
	if err := os.WriteFile(filepath.Join(dir, "update-android.json.sig"), []byte("c2hvcnQ="), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Manifest(Android); err == nil || errors.Is(err, ErrNone) {
		t.Fatalf("short signature: %v", err)
	}
}

func TestTokens(t *testing.T) {
	tk, err := NewTokens(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	tk.now = func() time.Time { return now }
	r := Release{SHA256: strings.Repeat("cd", 32)}
	tok, ends, err := tk.Mint(r, TokenTTL)
	if err != nil || !ends.Equal(now.Add(TokenTTL)) {
		t.Fatal(err)
	}
	if sum, until, err := tk.Check(tok); err != nil || !until.Equal(ends) || hex.EncodeToString(sum) != r.SHA256 {
		t.Fatalf("check %x %v", sum, err)
	}
	// Tampered: every byte flipped in turn.
	raw, _ := base64.RawURLEncoding.DecodeString(tok)
	for i := range raw {
		b := bytes.Clone(raw)
		b[i] ^= 1
		if _, _, err := tk.Check(base64.RawURLEncoding.EncodeToString(b)); !errors.Is(err, ErrToken) {
			t.Fatalf("byte %d flipped: %v", i, err)
		}
	}
	for _, bad := range []string{"", "x", tok[:len(tok)-1], tok + "A", strings.ReplaceAll(tok, "-", "+")} {
		if _, _, err := tk.Check(bad); !errors.Is(err, ErrToken) && bad != tok {
			t.Fatalf("Check(%q) = %v", bad, err)
		}
	}
	// Another instance's key makes tokens this one refuses.
	other, _ := NewTokens(bytes.Repeat([]byte{2}, 32))
	other.now = tk.now
	if _, _, err := other.Check(tok); !errors.Is(err, ErrToken) {
		t.Fatalf("other key: %v", err)
	}
	// Expiry: good a second before, refused at TokenTTL.
	now = now.Add(TokenTTL - time.Second)
	if _, _, err := tk.Check(tok); err != nil {
		t.Fatalf("before expiry: %v", err)
	}
	now = now.Add(time.Second)
	if _, _, err := tk.Check(tok); !errors.Is(err, ErrToken) {
		t.Fatalf("at expiry: %v", err)
	}
	// A link that is over is told apart from a made-up one, and none can be
	// made for longer than a week.
	if _, _, err := tk.Check(tok); !errors.Is(err, ErrExpired) {
		t.Fatalf("over: %v", err)
	}
	for _, ttl := range []time.Duration{0, -time.Hour, MaxLinkTTL + time.Second} {
		if _, _, err := tk.Mint(r, ttl); err == nil {
			t.Fatalf("a link of %s made", ttl)
		}
	}
}

func TestInstallLinkAndPlist(t *testing.T) {
	if _, err := InstallLink("http://hearth.example/app-install/t/manifest.plist"); err == nil {
		t.Fatal("http accepted")
	}
	link, err := InstallLink("https://hearth.example/app-install/a-b_c/manifest.plist")
	if err != nil || link != "itms-services://?action=download-manifest&url=https%3A%2F%2Fhearth.example%2Fapp-install%2Fa-b_c%2Fmanifest.plist" {
		t.Fatalf("link %q %v", link, err)
	}
	p := Plist(Release{BundleID: "com.maintainer.hearth", Version: "1.3.0<&>"}, "https://h.example/app-install/t/Hearth.ipa?a=1&b=2", "Hearth")
	// It parses as XML and carries the escaped values back.
	dec := xml.NewDecoder(bytes.NewReader(p))
	var texts []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("plist is not XML: %v\n%s", err, p)
		}
		if c, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(c)) != "" {
			texts = append(texts, string(c))
		}
	}
	joined := strings.Join(texts, "|")
	for _, want := range []string{"software-package|url|https://h.example/app-install/t/Hearth.ipa?a=1&b=2", "bundle-identifier|com.maintainer.hearth", "bundle-version|1.3.0<&>", "title|Hearth"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("plist lacks %q: %s", want, joined)
		}
	}
}

func TestContentType(t *testing.T) {
	if ContentType("android/a.apk") != "application/vnd.android.package-archive" || ContentType("ios/a.ipa") != "application/octet-stream" {
		t.Fatal("content types")
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Hearth Talk's builds sit in the same index with their own numbers: each
// app's latest and numbered build is its own, and an entry with no app
// stays Hearth's, so a Talk build is never taken for Hearth's.
func TestStoreKeepsAppsApart(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	hearth := fakeRelease(t, dir, IOS, "1.5.1", 14, []byte("hearth ipa"))
	talk := fakeRelease(t, dir, IOS, "0.1.0", 1, []byte("talk ipa"))
	talk.App, talk.BundleID, talk.File = AppTalk, "com.maintainer.hearth.talk", "ios/talk-0.1.0-1.ipa"
	if err := os.WriteFile(filepath.Join(dir, talk.File), []byte("talk ipa"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Talk's build is the newest entry, and Hearth's has no app field.
	writeIndex(t, dir, talk, hearth)
	if r, err := s.Latest(AppHearth, IOS); err != nil || r.Build != 14 || r.App != AppHearth {
		t.Fatalf("hearth latest %+v %v", r, err)
	}
	if r, err := s.Latest(AppTalk, IOS); err != nil || r.BundleID != "com.maintainer.hearth.talk" {
		t.Fatalf("talk latest %+v %v", r, err)
	}
	if _, err := s.Build(AppHearth, IOS, 1); !errors.Is(err, ErrNone) {
		t.Fatalf("Talk's build 1 answered as Hearth's: %v", err)
	}
	if _, err := s.Latest(AppTalk, Android); !errors.Is(err, ErrNone) {
		t.Fatalf("talk android %v", err)
	}
	if Title(AppTalk) != "Hearth Talk" || Title(AppHearth) != "Hearth" {
		t.Fatal("titles")
	}
}
