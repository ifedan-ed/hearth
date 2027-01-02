package files_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/scan"
	"hearth/internal/scan/scantest"
)

// The virus scan in the background (checks.go, findings.go, rescan.go):
// uploads are everyone's at once, a check that finds something warns
// (the owner and the admins, a mark on the file) and holds nothing back;
// verdicts remembered; media and files over the size limit never sent;
// rescans under newer signatures; the modes switched at run time. Against the switchable
// stand-in clamd, which counts the scans it is asked for, or, with
// TEST_CLAMAV_ADDRESS (scripts/test-media.sh), through it to a real clamd
// set up as deploy/clamav sets it (the tests that need the stand-in's own
// answers skip there).

// bgEnv is a files service with a scanner, in background mode, two people
// sharing a folder, and what the scan told the rest of Hearth.
type bgEnv struct {
	*env
	clamd     *scantest.Clamd
	real      bool
	dan, eve  files.User
	mu        sync.Mutex
	detected  []files.Detection
	kicks     int
	adapter   clamdAdapter
	scanStart int64
}

// directAdapter reads the signature database's number every time (the
// app's adapter keeps it for a minute), so a test can raise it.
type directAdapter struct{ clamdAdapter }

func (d directAdapter) DBVersion(ctx context.Context) (int, error) { return d.s.DBVersion(ctx) }

func newBG(t *testing.T) *bgEnv {
	upstream := os.Getenv("TEST_CLAMAV_ADDRESS")
	c, err := scantest.Listen("127.0.0.1:0", upstream)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	s := scan.New(c.Addr(), 30*time.Second)
	w := scan.NewWatch(s, 5*time.Second, time.Second, slog.Default())
	ad := clamdAdapter{s, w}
	e := &bgEnv{env: newEnvOpts(t, directAdapter{ad}, files.Options{ScanRetry: time.Second}), clamd: c, real: upstream != "", adapter: ad}
	e.svc.SetScanHooks(func(context.Context, int64, int64) {
		e.mu.Lock()
		e.kicks++
		e.mu.Unlock()
	}, func(_ context.Context, d files.Detection) {
		e.mu.Lock()
		e.detected = append(e.detected, d)
		e.mu.Unlock()
	})
	e.setMode(files.ScanOff, 100<<20)
	e.dan, e.eve = e.user("dan"), e.user("eve")
	// Eve's home has something in it (copies go there).
	e.put(e.eve, "/hello.txt", []byte("eve's own"))
	e.setMode(files.ScanBackground, 100<<20)
	if _, err := e.svc.Mkdir(e.ctx, e.dan, "/Shared"); err != nil {
		t.Fatal(err)
	}
	sh, _ := e.svc.Stat(e.ctx, e.dan, "/Shared")
	if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: e.dan.ID, FileID: sh.ID, ShareType: "user", WithUserID: &e.eve.ID,
		Permissions: int32(files.PermAll)}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	return e
}

func (e *bgEnv) setMode(m files.ScanMode, max int64) {
	e.t.Helper()
	if err := e.svc.SetScanSettings(e.ctx, files.ScanSettings{Mode: m, MaxBytes: max}); err != nil {
		e.t.Fatal(err)
	}
}

// streams counts the scans clamd was asked for since the last call.
func (e *bgEnv) streams() int64 {
	n := e.clamd.Streams()
	d := n - e.scanStart
	e.scanStart = n
	return d
}

// drainRun is what drain did: files checked, and the first that got no
// verdict.
type drainRun struct {
	Checked int
	Err     error
}

// drain does what the scheduler's lanes do: every waiting file's check,
// once.
func (e *bgEnv) drain() drainRun {
	e.t.Helper()
	return drainWith(e.t, e.ctx, e.svc)
}

func drainWith(t *testing.T, ctx context.Context, svc *files.Service) drainRun {
	t.Helper()
	waiting, err := svc.PendingChecks(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var run drainRun
	for _, p := range waiting {
		if err := svc.CheckFile(ctx, p.FileID); err != nil {
			if run.Err == nil {
				run.Err = err
			}
			continue
		}
		run.Checked++
	}
	return run
}

func (e *bgEnv) put(u files.User, p string, body []byte) files.Node {
	e.t.Helper()
	n, _, err := e.svc.Write(e.ctx, u, p, bytes.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		e.t.Fatalf("write %s: %v", p, err)
	}
	return n
}

func (e *bgEnv) readErr(u files.User, p string) error {
	r, _, err := e.svc.Read(e.ctx, u, p, 0, -1)
	if err == nil {
		r.Close()
	}
	return err
}

// listed finds a name in a listing.
func listed(nodes []files.Node, name string) (files.Node, bool) {
	for _, n := range nodes {
		if n.Name == name {
			return n, true
		}
	}
	return files.Node{}, false
}

func photo(t *testing.T) []byte {
	m := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			m.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x + y), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pending counts the files waiting for their check.
func (e *bgEnv) pending() int {
	e.t.Helper()
	p, err := e.svc.PendingChecks(e.ctx, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(p)
}

// Every route serves a file whose check is pending, at once, to everyone
// who may read it; the check, when it passes, changes nothing anyone sees.
func TestBackgroundServesAtOnce(t *testing.T) {
	e := newBG(t)
	doc := []byte("a document dan just wrote " + time.Now().String())
	e.put(e.dan, "/Shared/report.txt", doc)
	if e.pending() != 1 || e.streams() != 0 {
		t.Fatal("not queued for the background, or scanned while accepting")
	}
	sh, _ := e.svc.Stat(e.ctx, e.dan, "/Shared")
	pub, _, err := e.svc.ScopedUser(e.ctx, e.dan, sh.ID, files.PermRead)
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		for who, u := range map[string]files.User{"dan": e.dan, "eve": e.eve} {
			if got := e.read(u, "/Shared/report.txt"); got != string(doc) {
				t.Errorf("%s, %s read %q", when, who, got)
			}
		}
		if got := e.read(pub, "/report.txt"); got != string(doc) {
			t.Errorf("%s, the link read %q", when, got)
		}
		if _, list, err := e.svc.List(e.ctx, pub, "/"); err != nil || len(list) != 1 {
			t.Errorf("%s, the link's listing: %+v %v", when, list, err)
		}
		var zb bytes.Buffer
		if err := e.svc.Zip(e.ctx, e.eve, []string{"/Shared"}, &zb, nil); err != nil || !zipHas(t, zb.Bytes(), "report.txt") {
			t.Errorf("%s, eve's zip: %v", when, err)
		}
		if _, _, err := e.svc.Read(e.ctx, e.eve, "/Shared/report.txt", 0, -1); err != nil {
			t.Errorf("%s, eve's read: %v", when, err)
		}
	}
	check("before the check")
	if err := copyErr(e, e.eve, "/Shared/report.txt", "/mine.txt"); err != nil {
		t.Fatalf("eve's copy before the check: %v", err)
	}
	before, _ := e.svc.Stat(e.ctx, e.eve, "/Shared")
	if run := e.drain(); run.Checked < 1 || run.Err != nil {
		t.Fatalf("checks: %+v", run)
	}
	check("after the check")
	if after, _ := e.svc.Stat(e.ctx, e.eve, "/Shared"); after.ETag != before.ETag {
		t.Fatal("a passing check changed the folder's tag")
	}
	if n, _ := e.svc.Stat(e.ctx, e.eve, "/Shared/report.txt"); n.Virus != nil {
		t.Fatal("a clean file is marked")
	}
}

func previewErr(e *bgEnv, u files.User, p string) error {
	_, _, _, err := e.svc.Preview(e.ctx, u, p, 64, 64)
	return err
}

func copyErr(e *bgEnv, u files.User, from, to string) error {
	_, _, err := e.svc.Copy(e.ctx, u, from, to, false, nil)
	return err
}

func zipHas(t *testing.T, b []byte, name string) bool {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, name) {
			return true
		}
	}
	return false
}

// EICAR, plain and disguised: accepted, readable by everyone before and
// after the check; the check warns (owner and admins, the audit log, a
// mark everyone who sees the file sees) and holds nothing back; admins
// delete or ignore; the owner deletes their own.
func TestBackgroundWarns(t *testing.T) {
	e := newBG(t)
	jpg := photo(t)
	cases := map[string][]byte{
		"/Shared/eicar.com":   []byte(scantest.EICAR),
		"/Shared/holiday.jpg": []byte(scantest.EICAR), // EICAR named as a picture
		// A picture with an archive after it: not a picture by its
		// structure, so it is scanned, and the archive's content found.
		"/Shared/polyglot.jpg":      append(append([]byte{}, jpg...), zipped(t, "run.com", scantest.EICAR)...),
		"/Shared/inside-a-zip.docx": zipped(t, "word/document.xml", scantest.EICAR),
	}
	for p, body := range cases {
		e.put(e.dan, p, body)
		if err := e.readErr(e.eve, p); err != nil {
			t.Fatalf("%s not readable before its check: %v", p, err)
		}
	}
	e.drain()
	if e.real {
		// A real clamd does not look for an archive after a picture's
		// end (measured, 1.4.7): what matters is that it was sent.
		delete(cases, "/Shared/polyglot.jpg")
	}
	if len(e.detected) != len(cases) {
		t.Fatalf("detections: %+v", e.detected)
	}
	for _, d := range e.detected {
		if d.OwnerID == nil || *d.OwnerID != e.dan.ID {
			t.Fatalf("the owner not told: %+v", d)
		}
	}
	for p := range cases {
		for who, u := range map[string]files.User{"dan": e.dan, "eve": e.eve} {
			if err := e.readErr(u, p); err != nil {
				t.Errorf("%s read %s after the finding: %v", who, p, err)
			}
		}
	}
	_, danList, _ := e.svc.List(e.ctx, e.dan, "/Shared")
	_, eveList, _ := e.svc.List(e.ctx, e.eve, "/Shared")
	for _, list := range [][]files.Node{danList, eveList} {
		if n, ok := listed(list, "eicar.com"); !ok || n.Virus == nil || !strings.Contains(n.Virus.Signature, "Eicar") {
			t.Fatalf("no mark: %+v", list)
		}
	}
	rows, err := e.q.ListAudit(e.ctx, store.ListAuditParams{Lim: 50})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, r := range rows {
		if r.Action == audit.VirusFound {
			found++
		}
	}
	if found != len(cases) {
		t.Fatalf("audited findings: %d", found)
	}
	fs, err := e.svc.Findings(e.ctx)
	if err != nil || len(fs) != len(cases) {
		t.Fatalf("findings: %+v %v", fs, err)
	}
	byName := map[string]files.Finding{}
	for _, f := range fs {
		byName[f.Name] = f
	}
	admin := audit.Actor{Name: "test"}
	// Ignore: the mark goes; the same content again does not warn again.
	if err := e.svc.IgnoreFinding(e.ctx, admin, byName["holiday.jpg"].ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.svc.Stat(e.ctx, e.eve, "/Shared/holiday.jpg"); n.Virus != nil {
		t.Fatal("an ignored finding still marks the file")
	}
	// Delete: the file goes to the trash (Maintainer), its finding leaves the
	// admins' list while it is there, and a restore brings both back.
	if err := e.svc.DeleteFinding(e.ctx, admin, byName["inside-a-zip.docx"].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Stat(e.ctx, e.dan, "/Shared/inside-a-zip.docx"); !is(err, files.ErrNotFound) {
		t.Fatalf("deleted file still there: %v", err)
	}
	tr, _ := e.svc.Trash(e.ctx, e.dan)
	if len(tr) != 1 || tr[0].Name != "inside-a-zip.docx" || !tr[0].Virus {
		t.Fatalf("the trash: %+v", tr)
	}
	if fs, _ := e.svc.Findings(e.ctx); len(fs) != len(cases)-2 {
		t.Fatalf("a trashed file's finding still listed: %+v", fs)
	}
	if _, err := e.svc.RestoreTrash(e.ctx, e.dan, tr[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.Stat(e.ctx, e.eve, "/Shared/inside-a-zip.docx"); err != nil || n.Virus == nil {
		t.Fatalf("restored without its mark: %+v %v", n, err)
	}
	if fs, _ := e.svc.Findings(e.ctx); len(fs) != len(cases)-1 {
		t.Fatalf("a restored file's finding not listed again: %+v", fs)
	}
	// The owner's own Delete, from the file's details: the ordinary delete.
	n, _ := e.svc.Stat(e.ctx, e.dan, "/Shared/eicar.com")
	if err := e.svc.DeleteOwnFinding(e.ctx, e.dan, "/Shared/eicar.com", n.Virus.FindingID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Stat(e.ctx, e.dan, "/Shared/eicar.com"); !is(err, files.ErrNotFound) {
		t.Fatalf("the owner's delete: %v", err)
	}
	// Deleting it from the trash removes it and its finding for good.
	tr, _ = e.svc.Trash(e.ctx, e.dan)
	if len(tr) != 1 {
		t.Fatalf("the trash: %+v", tr)
	}
	if err := e.svc.DeleteTrash(e.ctx, e.dan, tr[0].ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM scan_findings f JOIN fs_entries e ON e.id = f.file_id WHERE e.name = 'eicar.com'").Scan(&left); err != nil || left != 0 {
		t.Fatalf("a purged file's finding left: %d %v", left, err)
	}
	// A content known infected, written again: accepted, readable, warned
	// at once, nothing sent to clamd.
	e.streams()
	e.detected = nil
	e.put(e.eve, "/again.com", []byte(scantest.EICAR+"\n"))
	e.drain()
	e.streams()
	e.put(e.eve, "/again2.com", []byte(scantest.EICAR+"\n"))
	if e.streams() != 0 || e.readErr(e.eve, "/again2.com") != nil {
		t.Fatal("a known content was scanned again or held")
	}
	if n, _ := e.svc.Stat(e.ctx, e.eve, "/again2.com"); n.Virus == nil && !e.real {
		t.Fatal("a known infected content not marked at once")
	}
	// The ignored content written again: no new warning.
	e.detected = nil
	e.put(e.eve, "/holiday-again.jpg", []byte(scantest.EICAR))
	e.drain()
	if len(e.detected) != 0 {
		t.Fatalf("an ignored content warned again: %+v", e.detected)
	}
}

func zipped(t *testing.T, name, body string) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create(name)
	_, _ = w.Write([]byte(body))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// What is never sent to clamd: pictures by content, files over the limit,
// contents already judged (copies, re-uploads, restored versions).
func TestNotSentToTheScanner(t *testing.T) {
	e := newBG(t)
	jpg := photo(t)
	e.streams()
	e.put(e.dan, "/Shared/photo.jpg", jpg)
	e.put(e.dan, "/Shared/renamed.bin", jpg)
	if e.pending() != 0 {
		t.Fatal("a photo was queued")
	}
	e.setMode(files.ScanBackground, 1<<20)
	big := bytes.Repeat([]byte("not a picture, just long. "), 50_000)
	e.put(e.dan, "/Shared/long.txt", big)
	if e.pending() != 0 || e.streams() != 0 {
		t.Fatal("media or a long file went to the scanner")
	}
	// Not remembered as clean: under a larger limit it is scanned.
	e.setMode(files.ScanBackground, 100<<20)
	e.put(e.dan, "/Shared/long2.txt", big)
	if e.pending() != 1 {
		t.Fatal("the long file was taken as known")
	}
	e.drain()
	if e.streams() != 1 {
		t.Fatal("not scanned under the larger limit")
	}
	// Remembered: a copy, a re-upload, a restored version.
	doc := []byte("a letter " + time.Now().String())
	e.put(e.dan, "/Shared/letter.txt", doc)
	e.drain()
	e.streams()
	e.put(e.eve, "/again.txt", doc)
	if e.pending() != 0 {
		t.Fatal("a re-upload was queued")
	}
	if err := copyErr(e, e.dan, "/Shared/letter.txt", "/letter copy.txt"); err != nil {
		t.Fatal(err)
	}
	e.put(e.dan, "/Shared/letter.txt", []byte("a newer letter "+time.Now().String()))
	e.drain()
	vs, err := e.svc.Versions(e.ctx, e.dan, "/Shared/letter.txt")
	if err != nil || len(vs) == 0 {
		t.Fatalf("versions: %+v %v", vs, err)
	}
	e.streams()
	if _, err := e.svc.RestoreVersion(e.ctx, e.dan, "/Shared/letter.txt", vs[0].ID); err != nil {
		t.Fatal(err)
	}
	if e.pending() != 0 || e.streams() != 0 {
		t.Fatal("a remembered content was scanned again")
	}
}

// A detection after acceptance, by newer signatures: every file with the
// content is warned of; once ignored, the same signature does not warn
// again; a new signature does.
func TestRescanUnderNewSignatures(t *testing.T) {
	e := newBG(t)
	if e.real {
		t.Skip("needs the stand-in's own signatures")
	}
	body := []byte("harmless yesterday: NEW-THREAT-2026 OTHER-2027 " + time.Now().String())
	e.put(e.dan, "/Shared/a.txt", body)
	e.drain()
	if err := copyErr(e, e.dan, "/Shared/a.txt", "/b.txt"); err != nil {
		t.Fatal(err)
	}
	if due, err := e.svc.RescanDue(e.ctx, 100); err != nil || len(due) != 0 {
		t.Fatalf("due, same database: %d %v", len(due), err)
	}
	e.clamd.AddSignature("Test.NewThreat", "NEW-THREAT-2026")
	e.clamd.SetDB(2)
	due, err := e.svc.RescanDue(e.ctx, 100)
	if err != nil || len(due) != 1 {
		t.Fatalf("due after the update: %d %v", len(due), err)
	}
	// Storage that cannot be read for a moment is no verdict: the content
	// stays among those to check again. (A folder in the file's place is
	// an error that is not "not found".)
	for _, p := range []string{"Shared/a.txt", "b.txt"} {
		full := filepath.Join(e.root, home(e.dan, p))
		if err := errors.Join(os.Rename(full, full+".away"), os.Mkdir(full, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.Rescan(e.ctx, due[0]); err == nil {
		t.Error("a rescan that read nothing answered well")
	}
	if _, err := e.q.Verdict(e.ctx, due[0]); err != nil {
		t.Errorf("the verdict after a rescan that read nothing: %v", err)
	}
	for _, p := range []string{"Shared/a.txt", "b.txt"} {
		full := filepath.Join(e.root, home(e.dan, p))
		if err := errors.Join(os.Remove(full), os.Rename(full+".away", full)); err != nil {
			t.Fatal(err)
		}
	}
	if found, err := e.svc.Rescan(e.ctx, due[0]); err != nil || !found {
		t.Fatalf("rescan: %v %v", found, err)
	}
	for _, p := range []string{"/Shared/a.txt", "/b.txt"} {
		n, err := e.svc.Stat(e.ctx, e.dan, p)
		if err != nil || n.Virus == nil || e.readErr(e.dan, p) != nil {
			t.Errorf("%s after the rescan: %+v %v", p, n, err)
		}
	}
	if len(e.detected) != 2 || e.detected[0].FoundBy != "rescan" {
		t.Fatalf("detections: %+v", e.detected)
	}
	fs, _ := e.svc.Findings(e.ctx)
	for _, f := range fs {
		if err := e.svc.IgnoreFinding(e.ctx, audit.Actor{Name: "test"}, f.ID); err != nil {
			t.Fatal(err)
		}
	}
	// The same signature again: quiet.
	e.detected = nil
	e.clamd.SetDB(3)
	if due, _ = e.svc.RescanDue(e.ctx, 100); len(due) == 1 {
		_, _ = e.svc.Rescan(e.ctx, due[0])
	}
	if len(e.detected) != 0 {
		t.Fatalf("an ignored signature warned again: %+v", e.detected)
	}
}

// The scanner away: the check waits and retries; the file is everyone's
// meanwhile. A new service on the same database (a restart) finds what
// waits.
func TestScannerAwayAndRestart(t *testing.T) {
	e := newBG(t)
	e.clamd.Set(false)
	e.put(e.dan, "/Shared/waits.txt", []byte("written while clamd is away "+time.Now().String()))
	if run := e.drain(); run.Err == nil {
		t.Fatalf("a check without clamd gave a verdict: %+v", run)
	}
	if err := e.readErr(e.eve, "/Shared/waits.txt"); err != nil {
		t.Fatalf("held while clamd is away: %v", err)
	}
	e.clamd.Set(true)
	again := files.New(files.Deps{Pool: e.pool, Primary: e.svc.Primary(), Log: slog.Default(), Scanner: directAdapter{e.adapter},
		Locks: e.svc.Locks(), Options: files.Options{ScanRetry: time.Second}})
	if run := drainWith(t, e.ctx, again); run.Err != nil || run.Checked != 1 {
		t.Fatalf("after the restart: %+v", run)
	}
}

// clamd's limits hit: no warning, remembered under this database only.
func TestLimitsHit(t *testing.T) {
	e := newBG(t)
	if e.real {
		t.Skip("the stand-in's marker; the real clamd's limits are in internal/scan TestRealClamdLimits")
	}
	body := []byte("an archive too deep: " + scantest.LimitsMarker + time.Now().String())
	e.put(e.dan, "/Shared/deep.zip", body)
	e.drain()
	if len(e.detected) != 0 {
		t.Fatal("a limits-hit file was taken for a virus")
	}
	e.put(e.eve, "/deep-again.zip", body)
	if e.pending() != 0 {
		t.Fatal("same database: not remembered")
	}
	e.clamd.SetDB(3)
	e.put(e.eve, "/deep-third.zip", body)
	if e.pending() != 1 {
		t.Fatal("newer database: a limits-hit verdict stood in for a scan")
	}
}

// The modes switched at run time; strict mode as before.
func TestModesAtRunTime(t *testing.T) {
	e := newBG(t)
	e.put(e.dan, "/Shared/waits.txt", []byte("waiting "+time.Now().String()))
	e.setMode(files.ScanOff, 100<<20)
	if e.pending() != 0 {
		t.Fatal("turning scanning off left checks waiting")
	}
	e.put(e.dan, "/Shared/off.txt", []byte(scantest.EICAR))
	if e.pending() != 0 {
		t.Fatal("off: queued")
	}
	e.setMode(files.ScanStrict, 100<<20)
	if _, _, err := e.svc.Write(e.ctx, e.dan, "/Shared/strict.com", strings.NewReader(scantest.EICAR), -1, files.WriteOptions{}); !is(err, files.ErrInfected) {
		t.Fatalf("strict: %v", err)
	}
	e.put(e.dan, "/Shared/strict.txt", []byte("clean, strict "+time.Now().String()))
	if err := e.readErr(e.eve, "/Shared/strict.txt"); err != nil {
		t.Fatal(err)
	}
	e.streams()
	e.put(e.dan, "/Shared/strict.jpg", photo(t))
	e.put(e.dan, "/strict-again.txt", []byte(e.read(e.dan, "/Shared/strict.txt")))
	if e.streams() != 0 {
		t.Fatal("strict mode scanned media or a known content")
	}
}

// A file dropped through a link: its folder's owner has it at once.
func TestAnonymousDrop(t *testing.T) {
	e := newBG(t)
	if _, err := e.svc.Mkdir(e.ctx, e.dan, "/Drop"); err != nil {
		t.Fatal(err)
	}
	d, _ := e.svc.Stat(e.ctx, e.dan, "/Drop")
	link, _, err := e.svc.ScopedUser(e.ctx, e.dan, d.ID, files.PermCreate)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(e.ctx, link, "/from-a-stranger.pdf", strings.NewReader("%PDF-1.7 from someone "+time.Now().String()), -1, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := e.readErr(e.dan, "/Drop/from-a-stranger.pdf"); err != nil {
		t.Fatal(err)
	}
}

// A content replaced before its check is checked all the same, as the
// old version it now is; a finding follows its bytes into the version.
func TestVersionsChecked(t *testing.T) {
	e := newBG(t)
	e.put(e.dan, "/Shared/v.txt", []byte(scantest.EICAR))
	e.put(e.dan, "/Shared/v.txt", []byte("clean now "+time.Now().String()))
	if run := e.drain(); run.Err != nil {
		t.Fatalf("%+v", run)
	}
	if e.streams() != 2 {
		t.Fatal("both contents not scanned")
	}
	if n, _ := e.svc.Stat(e.ctx, e.dan, "/Shared/v.txt"); n.Virus != nil {
		t.Fatal("the clean content is marked")
	}
	fs, _ := e.svc.Findings(e.ctx)
	if len(fs) != 1 || !fs[0].Version {
		t.Fatalf("the old version's finding: %+v", fs)
	}
	vs, _ := e.svc.Versions(e.ctx, e.eve, "/Shared/v.txt")
	if _, _, r, err := e.svc.ReadVersion(e.ctx, e.eve, "/Shared/v.txt", vs[0].ID); err != nil {
		t.Fatalf("the version is readable: %v", err)
	} else {
		r.Close()
	}
	if err := e.svc.DeleteFinding(e.ctx, audit.Actor{Name: "test"}, fs[0].ID); err != nil {
		t.Fatal(err)
	}
	if vs, _ := e.svc.Versions(e.ctx, e.eve, "/Shared/v.txt"); len(vs) != 0 {
		t.Fatalf("the version still listed: %+v", vs)
	}
	if got := e.read(e.dan, "/Shared/v.txt"); !strings.HasPrefix(got, "clean now") {
		t.Fatalf("deleting the version touched the file: %q", got)
	}
}
