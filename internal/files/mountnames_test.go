package files_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hearth/internal/files"
	"hearth/internal/shares"
)

// A mount's name (docs/sync-api.md section 4, changelog (o); the sync
// simulator's C2): the name a mount holds in a home folder is taken there
// for every write, and a mount never arrives on a name a home entry holds.

// mountEnv is a files env with Shares, for making and placing shares.
type mountEnv struct {
	*env
	sh *shares.Service
}

func newMountEnv(t *testing.T) *mountEnv {
	e := newEnv(t, nil)
	return &mountEnv{env: e, sh: shares.New(shares.Deps{Pool: e.pool, Files: e.svc, Log: slog.Default(), MasterKey: make([]byte, 32)})}
}

// byHand has u add received shares to their files by hand (Settings,
// Files), so a share waits for PlaceShare instead of being placed by the
// next request.
func (e *mountEnv) byHand(u files.User) {
	e.t.Helper()
	if _, err := e.sh.SetSettings(e.ctx, u, shares.ShareSettings{AddManually: true}); err != nil {
		e.t.Fatal(err)
	}
}

// share shares p of from with to, with every right but resharing, and
// gives the share's id and the shared entry's id.
func (e *mountEnv) share(from files.User, p string, to files.User) (int64, int64) {
	e.t.Helper()
	sh, err := e.sh.Create(e.ctx, from, shares.Request{Path: p, Type: shares.TypeUser, WithID: to.ID, Permissions: ptr(files.PermAll &^ files.PermShare)})
	if err != nil {
		e.t.Fatalf("share %s: %v", p, err)
	}
	return sh.ID, sh.FileID
}

// mountPoints are where u's mounts sit, by mount id, as the sync API
// lists them (built afresh, placing what has arrived).
func (e *mountEnv) mountPoints(u files.User) map[string]string {
	e.t.Helper()
	ms, err := e.svc.SyncMounts(e.ctx, u, false)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range ms {
		out[m.ID] = m.Point
	}
	return out
}

// refusedFor checks that err is 409 exists carrying the entry id.
func refusedFor(t *testing.T, what string, err error, id int64) {
	t.Helper()
	if !errors.Is(err, files.ErrExists) {
		t.Fatalf("%s: want exists, got %v", what, err)
	}
	ref, ok := files.RefusedOf(err)
	if !ok || ref.Entry == nil || ref.Entry.ID != id {
		t.Fatalf("%s: the refusal carries %+v, want entry %d", what, ref.Entry, id)
	}
}

// TestMountNameRefusesEveryWrite: Carol's "Team" is placed by Ada in her
// folder Projects, which Ada shares with Bob. Bob's tree has no mount
// there (the mount is Ada's), so his writes reach Ada's folder itself:
// each verb under "Team" is refused with Carol's folder, and changes
// nothing; another case of the letters is another name. Ada's own
// restore from the trash takes its "restored" name instead.
func TestMountNameRefusesEveryWrite(t *testing.T) {
	e := newMountEnv(t)
	ada, bob, carol := e.user("ada"), e.user("bob"), e.user("carol")
	for _, p := range []string{"/Team", "/Caf\u00e9"} {
		if _, err := e.svc.Mkdir(e.ctx, carol, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.Mkdir(e.ctx, ada, "/Projects"); err != nil {
		t.Fatal(err)
	}
	e.write(ada, "/Projects/Team", "ada's own file, to be trashed")
	projects, _ := e.share(ada, "/Projects", bob)
	if _, err := e.svc.PlaceShare(e.ctx, bob, projects); err != nil {
		t.Fatal(err)
	}
	team, teamID := e.share(carol, "/Team", ada)
	cafe, cafeID := e.share(carol, "/Caf\u00e9", ada)
	for _, c := range []struct {
		id   int64
		name string
	}{{team, "Team"}, {cafe, "Caf\u00e9"}} {
		id, name := c.id, c.name
		if _, err := e.svc.PlaceShare(e.ctx, ada, id); err != nil {
			t.Fatal(err)
		}
		if name == "Team" {
			// Ada's own file holds the name until it goes to the trash.
			if _, _, err := e.svc.Move(e.ctx, ada, "/Team", "/Projects/Team", false, nil); !errors.Is(err, files.ErrExists) {
				t.Fatalf("a share's top moved onto ada's own file: %v", err)
			}
			if err := e.svc.Delete(e.ctx, ada, "/Projects/Team", nil); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := e.svc.Move(e.ctx, ada, "/"+name, "/Projects/"+name, false, nil); err != nil {
			t.Fatalf("move %s's top into Projects: %v", name, err)
		}
	}

	e.write(bob, "/x.txt", "bob's")
	e.write(bob, "/Projects/old.txt", "in ada's folder")
	if _, err := e.svc.Mkdir(e.ctx, bob, "/Dir"); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.Mkdir(e.ctx, bob, "/Projects/Team")
	refusedFor(t, "mkdir", err, teamID)
	_, _, err = e.svc.Write(e.ctx, bob, "/Projects/Team", strings.NewReader("x"), 1, files.WriteOptions{})
	refusedFor(t, "create", err, teamID)
	_, _, err = e.svc.Move(e.ctx, bob, "/x.txt", "/Projects/Team", false, nil)
	refusedFor(t, "move", err, teamID)
	_, _, err = e.svc.Move(e.ctx, bob, "/Projects/old.txt", "/Projects/Team", false, nil)
	refusedFor(t, "rename", err, teamID)
	_, _, err = e.svc.Copy(e.ctx, bob, "/x.txt", "/Projects/Team", false, nil)
	refusedFor(t, "copy a file", err, teamID)
	_, _, err = e.svc.Copy(e.ctx, bob, "/Dir", "/Projects/Team", false, nil)
	refusedFor(t, "copy a folder", err, teamID)
	// A name sent in another normalisation (NFD, as WebDAV from a Mac
	// sends it) is normalised by the door and meets the mount's NFC name.
	_, err = e.svc.Mkdir(e.ctx, bob, "/Projects/Cafe\u0301")
	refusedFor(t, "mkdir in NFD", err, cafeID)
	// Nothing was made by any of them.
	if _, kids, err := e.svc.List(e.ctx, ada, "/Projects"); err != nil {
		t.Fatal(err)
	} else if len(kids) != 3 {
		t.Fatalf("ada's Projects: %+v", kids)
	}
	// Another case of the letters is another name (section 13).
	if _, err := e.svc.Mkdir(e.ctx, bob, "/Projects/team"); err != nil {
		t.Fatalf("team beside Team: %v", err)
	}

	// Ada's file comes back from the trash beside the mount, not under it.
	items, err := e.svc.Trash(e.ctx, ada)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash: %+v %v", items, err)
	}
	n, err := e.svc.RestoreTrash(e.ctx, ada, items[0].ID)
	if err != nil || !strings.HasPrefix(n.Path, "/Projects/Team (restored ") {
		t.Fatalf("restored to %q: %v", n.Path, err)
	}
	if n, err := e.svc.Stat(e.ctx, ada, "/Projects/Team"); err != nil || n.ID != teamID {
		t.Fatalf("Team is no longer carol's: %+v %v", n, err)
	}
}

// TestMountArrivalRace is the simulator's C2: Ada adds a share "Team" to
// her files while a device makes the folder "Team" at her top, at the
// same moment, many times. Exactly one wins each time: the mkdir and the
// share at "Team (2)", or the share and a mkdir refused with the share's
// root. Run once without holds (WithoutHolds), both win: the home folder
// and the mount end up at one path, or the share is answered at a path
// the next read of the table has moved it from. That is the fault this
// guards against, and the test checks it is seen.
func TestMountArrivalRace(t *testing.T) {
	rounds := 30
	if n, err := strconv.Atoi(os.Getenv("FILES_RACE_ROUNDS")); err == nil && n > 0 {
		rounds = n
	}
	for _, protected := range []bool{true, false} {
		t.Run(fmt.Sprintf("holds=%v", protected), func(t *testing.T) {
			e := newMountEnv(t)
			if !protected {
				e.svc.WithoutHolds()
			}
			ada, carol := e.user("ada"), e.user("carol")
			// The share waits for Add to My files, so the placing and the
			// mkdir meet (placed at once, the Stat below would place it).
			e.byHand(ada)
			faults, mkdirWon, shareWon := 0, 0, 0
			for i := range rounds {
				name := "Team" + strconv.Itoa(i)
				if _, err := e.svc.Mkdir(e.ctx, carol, "/"+name); err != nil {
					t.Fatal(err)
				}
				id, rootID := e.share(carol, "/"+name, ada)
				// Ada's table is cached without the share, as a device's
				// request finds it.
				if _, err := e.svc.Stat(e.ctx, ada, "/"); err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				var mkErr, placeErr error
				var placed files.Node
				wg.Add(2)
				go func() { defer wg.Done(); _, mkErr = e.svc.Mkdir(context.Background(), ada, "/"+name) }()
				go func() { defer wg.Done(); placed, placeErr = e.svc.PlaceShare(context.Background(), ada, id) }()
				wg.Wait()
				if placeErr != nil {
					t.Fatalf("round %d: place: %v", i, placeErr)
				}
				// The truth, from the rows: a home entry at the name, and
				// the share's recorded place.
				var homeAt bool
				if err := e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM fs_entries WHERE storage_key = $1 AND path = $2)`,
					"home:"+strconv.FormatInt(ada.ID, 10), name).Scan(&homeAt); err != nil {
					t.Fatal(err)
				}
				var point string
				if err := e.pool.QueryRow(e.ctx, `SELECT path FROM share_mounts WHERE share_id = $1 AND user_id = $2`, id, ada.ID).Scan(&point); err != nil {
					t.Fatal(err)
				}
				// One of the two outcomes, or a fault: both at one path, or a
				// placing answer that is not where the share is (the table
				// moved it on afterwards, having found the collision).
				ref, _ := files.RefusedOf(mkErr)
				switch {
				case mkErr == nil && homeAt && point == name+" (2)" && placed.Path == "/"+name+" (2)":
					mkdirWon++
				case errors.Is(mkErr, files.ErrExists) && ref.Entry != nil && ref.Entry.ID == rootID && !homeAt && point == name && placed.Path == "/"+name:
					shareWon++
				default:
					faults++
					if protected {
						t.Errorf("round %d: mkdir %v, home has it %v, the share at %q (answered %q)", i, mkErr, homeAt, point, placed.Path)
					}
				}
			}
			t.Logf("holds %v: %d rounds, the mkdir won %d, the share %d, faults %d", protected, rounds, mkdirWon, shareWon, faults)
			if !protected && faults == 0 {
				t.Fatal("without holds no round went wrong: the test does not reach the race")
			}
		})
	}
}

// TestMountArrivalNumbering: mounts that arrive where Ada's own folder
// "Team" is take the next free numbered name, in arrival order: two
// shares, a space's library, an external storage; moving a share's top
// onto her folder is refused with the folder; a share recorded on her
// folder's name before this rule (the old data) moves on at the next read
// of the mount table, and a name keeps its extension when numbered.
func TestMountArrivalNumbering(t *testing.T) {
	e := newMountEnv(t)
	ada, carol := e.user("ada"), e.user("carol")
	own, err := e.svc.Mkdir(e.ctx, ada, "/Team")
	if err != nil {
		t.Fatal(err)
	}
	e.write(ada, "/Notes.txt", "ada's")
	if _, err := e.svc.Mkdir(e.ctx, carol, "/Team"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mkdir(e.ctx, carol, "/Other/Team"); err == nil {
		t.Fatal("made a folder in a folder that does not exist")
	}
	if _, err := e.svc.Mkdir(e.ctx, carol, "/Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mkdir(e.ctx, carol, "/Other/Team"); err != nil {
		t.Fatal(err)
	}
	e.write(carol, "/Notes.txt", "carol's")

	first, _ := e.share(carol, "/Team", ada)
	second, _ := e.share(carol, "/Other/Team", ada)
	notes, _ := e.share(carol, "/Notes.txt", ada)
	for _, c := range []struct {
		id   int64
		want string
	}{{first, "/Team (2)"}, {second, "/Team (3)"}, {notes, "/Notes (2).txt"}} {
		n, err := e.svc.PlaceShare(e.ctx, ada, c.id)
		if err != nil || n.Path != c.want {
			t.Fatalf("share %d placed at %q, want %q: %v", c.id, n.Path, c.want, err)
		}
	}
	// A library and an external storage named Team arrive next.
	// A space's library, for as long as libraryOn says so.
	libraryOn := true
	e.svc.SetHooks("tf", nil, nil, func(_ context.Context, u files.User) ([]files.LibraryMount, error) {
		if !libraryOn || u.ID != ada.ID {
			return nil, nil
		}
		return []files.LibraryMount{{Name: "Team", Key: "tf:41", Perm: files.PermAll, Limit: -1}}, nil
	})
	var extID int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO external_mounts (owner_id, name, kind) VALUES ($1, 'Team', 'local') RETURNING id`, ada.ID).Scan(&extID); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	points := e.mountPoints(ada)
	if points["team:41"] != "Team (4)" || points["external:"+strconv.FormatInt(extID, 10)] != "Team (5)" {
		t.Fatalf("ada's mounts: %v", points)
	}
	// Their places are kept: read again, nothing moves.
	if again := e.mountPoints(ada); fmt.Sprint(again) != fmt.Sprint(points) {
		t.Fatalf("moved on a second read: %v, then %v", points, again)
	}

	// Moving a share's top onto her own folder: refused with the folder.
	_, _, err = e.svc.Move(e.ctx, ada, "/Team (2)", "/Team", false, nil)
	refusedFor(t, "a share's top moved onto ada's folder", err, own.ID)
	// Onto another mount's name: refused too.
	if _, _, err := e.svc.Move(e.ctx, ada, "/Team (2)", "/Team (4)", false, nil); !errors.Is(err, files.ErrExists) {
		t.Fatalf("a share's top moved onto the library: %v", err)
	}
	// Onto a free name: made.
	if _, _, err := e.svc.Move(e.ctx, ada, "/Team (2)", "/Crew", false, nil); err != nil {
		t.Fatal(err)
	}

	// Old data: a share recorded on her folder's name. The table moves it
	// to the next free name rather than shadow the folder.
	if _, err := e.pool.Exec(e.ctx, `UPDATE share_mounts SET path = 'Team' WHERE share_id = $1 AND user_id = $2`, first, ada.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	if p := e.mountPoints(ada)["share:"+strconv.FormatInt(first, 10)]; p != "Team (2)" {
		t.Fatalf("the share on ada's folder's name is now at %q", p)
	}
	if n, err := e.svc.Stat(e.ctx, ada, "/Team"); err != nil || n.ID != own.ID {
		t.Fatalf("/Team is not ada's folder: %+v %v", n, err)
	}

	// The library leaves: its place is given up and the name is free.
	libraryOn = false
	e.svc.Invalidate()
	if _, ok := e.mountPoints(ada)["team:41"]; ok {
		t.Fatal("the library is still there")
	}
	var kept int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mount_points WHERE user_id = $1 AND storage_key = 'tf:41'`, ada.ID).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("the library's place is kept: %d %v", kept, err)
	}
	if _, err := e.svc.Mkdir(e.ctx, ada, "/Team (4)"); err != nil {
		t.Fatalf("the library's old name: %v", err)
	}
}

// TestMountNaming: the names a mount is placed under. A number goes before
// the last extension, never into a name that is only an extension; a
// mount's name is kept in NFC, without separators, never empty.
func TestMountNaming(t *testing.T) {
	for _, c := range []struct {
		name string
		i    int
		want string
	}{
		{"Team", 1, "Team"}, {"Team", 2, "Team (2)"}, {"Notes.txt", 3, "Notes (3).txt"},
		{"site.tar.gz", 2, "site.tar (2).gz"}, {".profile", 2, ".profile (2)"}, {"Team (2)", 2, "Team (2) (2)"},
	} {
		if got := files.NumberedName(c.name, c.i); got != c.want {
			t.Errorf("NumberedName(%q, %d) = %q, want %q", c.name, c.i, got, c.want)
		}
	}
	for in, want := range map[string]string{
		"Cafe\u0301": "Caf\u00e9", " Team ": " Team ", "   ": "Mounted folder", "a/b": "a-b", `a\b`: "a-b", "": "Mounted folder", "..": "Mounted folder",
		".htaccess": "Mounted folder", "Team": "Team", "team": "team",
	} {
		if got := files.MountName(in); got != want {
			t.Errorf("MountName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestMountPlacedOnce: two tables of one person built at once (a request
// and the jobs process both finding a new mount) place it once, at its
// name. Before placeMount read the mount's own record in its hold, the
// second went on to "Name (2)" and recorded it there, so a write to the
// first name answered 404 (found by a test of access taken from a space,
// 2026-11-30). Shown failing with that read taken out: about
// half the rounds put the share at "Name (2)".
func TestMountPlacedOnce(t *testing.T) {
	rounds := 30
	if n, err := strconv.Atoi(os.Getenv("FILES_RACE_ROUNDS")); err == nil && n > 0 {
		rounds = n
	}
	e := newMountEnv(t)
	ada, carol := e.user("ada"), e.user("carol")
	for i := range rounds {
		name := "Place" + strconv.Itoa(i)
		if _, err := e.svc.Mkdir(e.ctx, carol, "/"+name); err != nil {
			t.Fatal(err)
		}
		id, _ := e.share(carol, "/"+name, ada)
		// Placed when first seen, as shares made before step S6 are.
		if _, err := e.pool.Exec(e.ctx, `UPDATE shares SET auto_place = true WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		e.svc.Invalidate(ada.ID)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j := range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); _, errs[j] = e.svc.SyncMounts(context.Background(), ada, false) }()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		var point string
		if err := e.pool.QueryRow(e.ctx, `SELECT path FROM share_mounts WHERE share_id = $1 AND user_id = $2`, id, ada.ID).Scan(&point); err != nil {
			t.Fatal(err)
		}
		if strings.Trim(point, "/") != name {
			t.Fatalf("round %d: the share is at %q, not %q", i, point, name)
		}
		e.svc.Invalidate(ada.ID)
		if _, err := e.svc.Stat(e.ctx, ada, "/"+name); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
}

// TestOneFolderByTwoWays: with a folder and one inside it both shared,
// moving or copying something over the folder it is in, or onto itself
// through the other share, is refused and changes nothing.
func TestOneFolderByTwoWays(t *testing.T) {
	e := newMountEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	for _, d := range []string{"/X", "/X/sub", "/X/sub/child"} {
		if _, err := e.svc.Mkdir(e.ctx, ada, d); err != nil {
			t.Fatal(err)
		}
	}
	e.write(ada, "/X/sub/child/a.txt", "kept")
	e.byHand(bob)
	for _, p := range []string{"/X", "/X/sub"} {
		id, _ := e.share(ada, p, bob)
		if _, err := e.svc.PlaceShare(e.ctx, bob, id); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.Invalidate(bob.ID)
	for _, c := range []struct {
		from, to string
		want     error
	}{
		{"/sub/child", "/X/sub", files.ErrOntoParent},
		{"/sub/child", "/X/sub/child", files.ErrForbidden},
		{"/sub/child", "/X/sub/child/in", files.ErrIntoItself},
	} {
		if _, _, err := e.svc.Move(e.ctx, bob, c.from, c.to, true, nil); !is(err, c.want) {
			t.Errorf("move %s to %s: %v", c.from, c.to, err)
		}
		if _, _, err := e.svc.Copy(e.ctx, bob, c.from, c.to, true, nil); !is(err, c.want) {
			t.Errorf("copy %s to %s: %v", c.from, c.to, err)
		}
	}
	if got := e.read(ada, "/X/sub/child/a.txt"); got != "kept" {
		t.Fatalf("after the refusals: %q", got)
	}
}
