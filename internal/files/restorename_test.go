package files_test

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"testing"
	"time"

	"hearth/internal/files"

	// The zone database in the test binary, so Pacific/Kiritimati is
	// known wherever the tests run.
	_ "time/tzdata"
)

// The restored name (docs/sync-api.md section 4, changelogs (r) and (s)):
// "<stem> (restored YYYY-MM-DD HH.MM)<ext>", the extension split for files
// only, from the last dot when it is not the first character, the minute
// in UTC whatever zone the process runs in.

// farFromUTC is a zone fourteen hours ahead of UTC (Kiribati's Line
// Islands, the furthest from it).
var farFromUTC = time.FixedZone("UTC+14", 14*60*60)

// trashTaken puts p in the trash and makes something new at its name, so
// a restore of it must take its restored name; it gives the trash item.
func trashTaken(t *testing.T, e *env, u files.User, p string, dir bool) files.TrashItem {
	t.Helper()
	put := func() {
		if dir {
			if _, err := e.svc.Mkdir(e.ctx, u, p); err != nil {
				t.Fatalf("mkdir %s: %v", p, err)
			}
		} else {
			e.write(u, p, "content of "+p)
		}
	}
	put()
	if err := e.svc.Delete(e.ctx, u, p, nil); err != nil {
		t.Fatalf("delete %s: %v", p, err)
	}
	put()
	items, err := e.svc.Trash(e.ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.OriginalPath == p {
			return it
		}
	}
	t.Fatalf("%s is not in the trash: %+v", p, items)
	return files.TrashItem{}
}

// TestRestoredNameForm: each kind of name comes back in exactly the
// documented form, with the minute in UTC although the process's zone is
// fourteen hours ahead (the restore at 05.05 on 30 November there is
// 15.05 on 29 November in UTC). Seen to fail before the change: the
// minute was the clock's own zone's, "2026-11-30 05.05".
func TestRestoredNameForm(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.svc.SetClock(func() time.Time { return time.Date(2026, 11, 30, 5, 5, 30, 0, farFromUTC) })
	t.Cleanup(func() { e.svc.SetClock(nil) })

	for _, c := range []struct {
		name string
		dir  bool
		want string
	}{
		{"Notes.txt", false, "Notes (restored 2026-11-29 15.05).txt"},
		{"a.tar.gz", false, "a.tar (restored 2026-11-29 15.05).gz"},
		{".env", false, ".env (restored 2026-11-29 15.05)"},
		{"README", false, "README (restored 2026-11-29 15.05)"},
		{"Team.d", true, "Team.d (restored 2026-11-29 15.05)"},
	} {
		it := trashTaken(t, e, dan, "/"+c.name, c.dir)
		n, err := e.svc.RestoreTrash(e.ctx, dan, it.ID)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n.Name != c.want || n.Path != "/"+c.want || n.IsDir != c.dir {
			t.Fatalf("%s came back as %q at %q (dir %v), want %q", c.name, n.Name, n.Path, n.IsDir, c.want)
		}
	}
}

// TestRestoredNameRealClock: without the tests' clock, in a process whose
// TZ is Pacific/Kiritimati (UTC+14), the minute in the name is the UTC
// minute of the restore. Go reads TZ once at start, and time.Local may
// not be changed under the service's goroutines, so the test runs itself
// again in a process started with that TZ.
func TestRestoredNameRealClock(t *testing.T) {
	if os.Getenv("HEARTH_TEST_FAR_TZ") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRestoredNameRealClock$", "-test.count=1")
		cmd.Env = append(os.Environ(), "TZ=Pacific/Kiritimati", "HEARTH_TEST_FAR_TZ=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("in a UTC+14 process: %v\n%s", err, out)
		}
		return
	}
	if _, off := time.Now().Zone(); off != 14*60*60 {
		t.Fatalf("the process's zone is %d s from UTC, want +14 h", off)
	}
	e := newEnv(t, nil)
	dan := e.user("dan")
	it := trashTaken(t, e, dan, "/report.pdf", false)
	before := time.Now().UTC().Truncate(time.Minute)
	n, err := e.svc.RestoreTrash(e.ctx, dan, it.ID)
	after := time.Now().UTC().Truncate(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^report \(restored (\d{4}-\d\d-\d\d \d\d\.\d\d)\)\.pdf$`).FindStringSubmatch(n.Name)
	if m == nil {
		t.Fatalf("restored as %q", n.Name)
	}
	at, err := time.ParseInLocation("2006-01-02 15.04", m[1], time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if at.Before(before) || at.After(after) {
		t.Fatalf("minute %s, want the UTC minute of the restore (%s to %s)", m[1], before.Format(time.DateTime), after.Format(time.DateTime))
	}
}

// TestRestoredNameTakenToo: a second restore of a same-named item within
// the same minute finds its own name and its restored name both held; it
// is refused 409 exists with no details, nothing changes (the item stays
// in the trash), and no third name is tried.
func TestRestoredNameTakenToo(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.svc.SetClock(func() time.Time { return time.Date(2026, 11, 29, 14, 5, 0, 0, time.UTC) })
	t.Cleanup(func() { e.svc.SetClock(nil) })

	first := trashTaken(t, e, dan, "/Notes.txt", false)
	if n, err := e.svc.RestoreTrash(e.ctx, dan, first.ID); err != nil || n.Name != "Notes (restored 2026-11-29 14.05).txt" {
		t.Fatalf("first restore: %+v %v", n, err)
	}
	second := trashTaken(t, e, dan, "/Notes.txt", false)
	_, err := e.svc.RestoreTrash(e.ctx, dan, second.ID)
	if !is(err, files.ErrExists) {
		t.Fatalf("second restore: want exists, got %v", err)
	}
	if ref, ok := files.RefusedOf(err); ok && ref.Entry != nil {
		t.Fatalf("the refusal names %+v; it carries no details", ref.Entry)
	}
	// Still in the trash, and the folder holds exactly the two names.
	items, err := e.svc.Trash(e.ctx, dan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(items, func(it files.TrashItem) bool { return it.ID == second.ID }) {
		t.Fatalf("the refused item left the trash: %+v", items)
	}
	_, kids, err := e.svc.List(e.ctx, dan, "/")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, k := range kids {
		names = append(names, k.Name)
	}
	slices.Sort(names)
	if want := []string{"Notes (restored 2026-11-29 14.05).txt", "Notes.txt"}; !slices.Equal(names, want) {
		t.Fatalf("the folder holds %q, want %q", names, want)
	}
}
