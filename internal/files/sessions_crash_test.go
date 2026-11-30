package files_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
)

// An upload session's finish killed at every step (docs/sync-api.md 10.5,
// E5; docs/sync-server.md section 11), on local disk and S3, with crash
// _test.go's harness: the child finishes a session the parent started and
// filled, and dies at one point. Afterwards, recovered by a restart or by
// the next finish alone, the file is made exactly once (the tree is as a
// finish without a kill leaves it, one version, one number), the session
// answers that file to every later finish, and a kill before the write's
// intent leaves the session open, whole, finished by the next finish.

// The session the crash tests finish: a.txt's content replaced, or new.txt
// made (one chunk: the body is under the least chunk size).
const crashSession = "u_crash00001"

func init() {
	crashOps["sessionreplace"] = func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, err := s.FinishSession(ctx, u, crashSession)
		return err
	}
	crashOps["sessioncreate"] = crashOps["sessionreplace"]
	crashOps["sessionchunk"] = func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		body := []byte("new content!")
		_, err := s.PutSessionChunk(ctx, u, crashSession, 1, strings.NewReader(string(body)), int64(len(body)), sum(body))
		return err
	}
}

var sessionCrashPoints = map[string][]string{
	"sessionreplace": {"session:join", "write:judged", "write:intent", "write:kept", "write:shown", "write:recorded", "session:joined"},
	"sessioncreate":  {"session:join", "write:judged", "write:intent", "write:shown", "write:recorded", "session:joined"},
}

// startCrashSession starts and fills the session of op in w (chunks: put
// its one chunk too).
func (w *crashWorld) startCrashSession(op string, chunks bool) {
	w.t.Helper()
	body := []byte("new content!")
	in := files.SessionStart{ID: crashSession, Size: int64(len(body)), Hash: sum(body), ChunkSize: mib, MTime: crashNew}
	if op == "sessionreplace" {
		a, err := w.svc.Stat(w.ctx, w.u, "/a.txt")
		if err != nil {
			w.t.Fatal(err)
		}
		in.Target, in.IfMatch = files.Target{File: a.ID}, a.ETag
	} else {
		root, err := w.svc.Stat(w.ctx, w.u, "/")
		if err != nil {
			w.t.Fatal(err)
		}
		in.Target, in.IfNoneMatch = files.Target{Parent: root.ID, Name: "new.txt"}, true
	}
	if _, _, err := w.svc.StartSession(w.ctx, w.u, in); err != nil {
		w.t.Fatal(err)
	}
	if chunks {
		if _, err := w.svc.PutSessionChunk(w.ctx, w.u, crashSession, 1, strings.NewReader(string(body)), int64(len(body)), sum(body)); err != nil {
			w.t.Fatal(err)
		}
	}
}

// crashLease is the dead child's finish lease: short, so that the
// restarted service finds it run out after waiting it out (leases are
// timed by the database's clock, which a test cannot move).
const crashLease = time.Second

// killSession kills op at the point with the short lease, and waits until
// that lease has run out.
func (w *crashWorld) killSession(op, at string, lease time.Duration) {
	w.t.Helper()
	w.killJob(crashJob{Op: op, At: at, Lease: lease})
	time.Sleep(lease + 100*time.Millisecond)
}

func TestCrashSession(t *testing.T) {
	for _, kind := range crashKinds() {
		for op, points := range sessionCrashPoints {
			ref := newCrashWorld(t, kind)
			ref.startCrashSession(op, true)
			done, err := ref.svc.FinishSession(ref.ctx, ref.u, crashSession)
			if err != nil {
				t.Fatalf("%s: %v", op, err)
			}
			after := ref.mustState(op + " without a crash")
			for _, at := range points {
				for _, how := range []string{"restart", "next finish"} {
					t.Run(kind+"/"+op+"/"+at+"/"+how, func(t *testing.T) {
						w := newCrashWorld(t, kind)
						w.startCrashSession(op, true)
						w.killSession(op, at, crashLease)
						restarted := crashService(t, w.pool, w.store)
						if how == "restart" {
							if _, err := restarted.Recover(w.ctx); err != nil {
								t.Fatalf("recover: %v", err)
							}
						}
						first, err := restarted.FinishSession(w.ctx, w.u, crashSession)
						if err != nil || first.Pending {
							t.Fatalf("the finish after the kill: %+v %v", first, err)
						}
						if first.Done.Created != done.Done.Created || !bytesEq(first.Done.Row.ContentHash, done.Done.Row.ContentHash) {
							t.Fatalf("finished as %+v, without a kill %+v", first.Done.Row, done.Done.Row)
						}
						got := w.mustState("after " + how)
						sameTree(t, "the file made once, as without a kill", got, after, false, kind == "local")
						again, err := restarted.FinishSession(w.ctx, w.u, crashSession)
						if err != nil || again.Done.Row.Etag != first.Done.Row.Etag || again.Done.Row.ChangeSeq != first.Done.Row.ChangeSeq {
							t.Fatalf("a finish asked again: %+v %v", again.Done.Row, err)
						}
						if n, err := restarted.Recover(w.ctx); err != nil || n != 0 {
							t.Errorf("a later recovery finished %d operations (%v)", n, err)
						}
						sameTree(t, "nothing changed by the finish asked again", w.mustState("at the end"), got, true, true)
					})
				}
			}
		}
		// E1 at a kill: a chunk staged and not recorded is not in the
		// session, which takes the chunk sent again.
		t.Run(kind+"/sessionchunk", func(t *testing.T) {
			w := newCrashWorld(t, kind)
			w.startCrashSession("sessionreplace", false)
			w.killSession("sessionchunk", "session:chunk-staged", crashLease)
			restarted := crashService(t, w.pool, w.store)
			st, err := restarted.SessionStatus(w.ctx, w.u, crashSession)
			if err != nil || len(st.Chunks) != 0 || st.State != "open" {
				t.Fatalf("after the kill: %+v %v", st, err)
			}
			body := []byte("new content!")
			if _, err := restarted.PutSessionChunk(w.ctx, w.u, crashSession, 1, strings.NewReader(string(body)), int64(len(body)), sum(body)); err != nil {
				t.Fatal(err)
			}
			if _, err := restarted.FinishSession(w.ctx, w.u, crashSession); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestCrashSessionLeaseHeld: right after a kill, before the dead finish's
// lease has run out, a finish answers pending (it cannot tell a dead join
// from a slow one); once the lease is over the session is open and the
// next finish succeeds (E5).
func TestCrashSessionLeaseHeld(t *testing.T) {
	w := newCrashWorld(t, "local")
	w.startCrashSession("sessioncreate", true)
	const lease = 5 * time.Second
	w.killJob(crashJob{Op: "sessioncreate", At: "session:join", Lease: lease})
	killed := time.Now()
	restarted := crashService(t, w.pool, w.store)
	restarted.SetSessionTiming(30*time.Second, 200*time.Millisecond, nil)
	if f, err := restarted.FinishSession(w.ctx, w.u, crashSession); err != nil || !f.Pending {
		t.Fatalf("within the dead lease: %+v %v", f, err)
	}
	if st, err := restarted.SessionStatus(w.ctx, w.u, crashSession); err != nil || st.State != "finishing" {
		t.Fatalf("status within the dead lease: %+v %v", st, err)
	}
	if time.Since(killed) > lease {
		// Said aloud in every run that skips it, so it cannot drop out
		// unseen.
		t.Skipf("the machine took %s to look; the lease is %s", time.Since(killed), lease)
	}
	time.Sleep(time.Until(killed.Add(lease + 200*time.Millisecond)))
	if st, err := restarted.SessionStatus(w.ctx, w.u, crashSession); err != nil || st.State != "open" || len(st.Chunks) != 1 {
		t.Fatalf("status after the lease: %+v %v", st, err)
	}
	if f, err := restarted.FinishSession(w.ctx, w.u, crashSession); err != nil || !f.Done.Created {
		t.Fatalf("after the lease: %+v %v", f, err)
	}
}

func bytesEq(a, b []byte) bool { return string(a) == string(b) }
