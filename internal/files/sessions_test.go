package files_test

import (
	"bytes"
	"context"
	"log/slog"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// The upload sessions of the sync API (docs/sync-api.md section 10, the
// tests E1 to E6 and E-afresh of 18.5 and 18.7, A3 of 18.1), on the files
// service itself. The HTTP shapes are internal/httpapi's tests; a kill at
// every step of a finish is TestCrashSession (crash_test.go's harness).

const mib = 1 << 20

// sessBody is n bytes that differ by seed.
func sessBody(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7) ^ seed
	}
	return b
}

func sum(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

// chunkOf is chunk n (from 1) of body in chunks of size.
func chunkOf(body []byte, size, n int) []byte {
	from := (n - 1) * size
	return body[from:min(from+size, len(body))]
}

// sess is one session under test: its start and its body.
type sess struct {
	e    *env
	u    files.User
	in   files.SessionStart
	body []byte
}

// startCreate starts a session that creates name in folder parent.
func startCreate(t *testing.T, e *env, u files.User, id string, parent int64, name string, body []byte) *sess {
	t.Helper()
	in := files.SessionStart{ID: id, Target: files.Target{Parent: parent, Name: name}, Size: int64(len(body)), Hash: sum(body),
		ChunkSize: mib, MTime: time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC), IfNoneMatch: true}
	s := &sess{e: e, u: u, in: in, body: body}
	if _, created, err := e.svc.StartSession(e.ctx, u, in); err != nil || !created {
		t.Fatalf("start %s: created %v, %v", id, created, err)
	}
	return s
}

// startReplace starts a session that replaces file's content, on its etag.
func startReplace(t *testing.T, e *env, u files.User, id string, file int64, etag string, body []byte) *sess {
	t.Helper()
	in := files.SessionStart{ID: id, Target: files.Target{File: file}, Size: int64(len(body)), Hash: sum(body),
		ChunkSize: mib, MTime: time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC), IfMatch: etag}
	s := &sess{e: e, u: u, in: in, body: body}
	if _, created, err := e.svc.StartSession(e.ctx, u, in); err != nil || !created {
		t.Fatalf("start %s: created %v, %v", id, created, err)
	}
	return s
}

func (s *sess) count() int { return int((s.in.Size + mib - 1) / mib) }

func (s *sess) put(t *testing.T, n int) {
	t.Helper()
	c := chunkOf(s.body, mib, n)
	if _, err := s.e.svc.PutSessionChunk(s.e.ctx, s.u, s.in.ID, n, bytes.NewReader(c), int64(len(c)), sum(c)); err != nil {
		t.Fatalf("chunk %d: %v", n, err)
	}
}

func (s *sess) putAll(t *testing.T) {
	t.Helper()
	for n := s.count(); n >= 1; n-- { // in any order (10.2): backwards here
		s.put(t, n)
	}
}

func (s *sess) finish() (files.SessionFinish, error) {
	return s.e.svc.FinishSession(s.e.ctx, s.u, s.in.ID)
}

// homeRoot is the id of the person's home folder.
func homeRoot(t *testing.T, e *env, u files.User) int64 {
	t.Helper()
	n, err := e.svc.Stat(e.ctx, u, "/")
	if err != nil {
		t.Fatal(err)
	}
	return n.ID
}

// stagedCount is how many staged files the local store holds.
func stagedCount(t *testing.T, e *env) int {
	t.Helper()
	names, err := os.ReadDir(filepath.Join(e.root, storage.StagingDir))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(names)
}

func detailsOf(err error) any {
	f, ok := fault.As(err)
	if !ok {
		return nil
	}
	return f.Details
}

// TestSessionRoundTrip: chunks in any order, the status lists them
// ascending, the finish makes the file with the hash announced, and a
// finish asked again answers the same entry (10.5).
func TestSessionRoundTrip(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(2*mib+12345, 1)
	s := startCreate(t, e, dan, "u_roundtrip1", homeRoot(t, e, dan), "big.bin", body)
	s.put(t, 3)
	s.put(t, 1)
	st, err := e.svc.SessionStatus(e.ctx, dan, s.in.ID)
	if err != nil || st.State != "open" || len(st.Chunks) != 2 || st.Chunks[0].N != 1 || st.Chunks[1].N != 3 {
		t.Fatalf("status: %+v %v", st, err)
	}
	s.put(t, 2)
	f, err := s.finish()
	if err != nil || f.Pending || !f.Done.Created {
		t.Fatalf("finish: %+v %v", f, err)
	}
	if got := e.read(dan, "/big.bin"); got != string(body) {
		t.Fatal("the file is not the bytes sent")
	}
	if !bytes.Equal(f.Done.Row.ContentHash, sum(body)) || !f.Done.Row.Mtime.Equal(s.in.MTime) || f.Done.Row.Exec {
		t.Fatalf("recorded: %+v", f.Done.Row)
	}
	if n := stagedCount(t, e); n != 0 {
		t.Fatalf("%d staged files kept after the finish: its chunks are not needed any more", n)
	}
	again, err := s.finish()
	if err != nil || again.Done.Row.ID != f.Done.Row.ID || again.Done.Row.Etag != f.Done.Row.Etag ||
		again.Done.Row.ChangeSeq != f.Done.Row.ChangeSeq || !again.Done.Created {
		t.Fatalf("a finish asked again: %+v %v, first %+v", again.Done, err, f.Done)
	}
	st, err = e.svc.SessionStatus(e.ctx, dan, s.in.ID)
	if err != nil || st.State != "finished" || st.Result == nil || st.Result.ID != f.Done.Row.ID {
		t.Fatalf("status after: %+v %v", st, err)
	}
	// A chunk after the finish is refused; an abort only forgets.
	c := chunkOf(body, mib, 1)
	if _, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, 1, bytes.NewReader(c), int64(len(c)), sum(c)); !is(err, files.ErrUploadFinished) {
		t.Fatalf("a chunk after the finish: %v", err)
	}
	if err := e.svc.AbortSession(e.ctx, dan, s.in.ID); err != nil {
		t.Fatal(err)
	}
	if e.read(dan, "/big.bin") != string(body) {
		t.Fatal("the abort of a finished session removed its file")
	}
	if _, err := e.svc.SessionStatus(e.ctx, dan, s.in.ID); !is(err, files.ErrUploadGone) {
		t.Fatalf("after the abort: %v", err)
	}
	if n := stagedCount(t, e); n != 0 {
		t.Fatalf("%d staged files left", n)
	}
}

// failingReader gives n bytes and then fails, as a cut connection does.
type failingReader struct {
	r io.Reader
	n int
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if len(p) > f.n {
		p = p[:f.n]
	}
	k, err := f.r.Read(p)
	f.n -= k
	return k, err
}

// TestE1: a chunk cut mid-body is absent from the status and leaves no
// bytes behind; so is one shorter than its length says.
func TestE1(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(2*mib, 2)
	s := startCreate(t, e, dan, "u_e1cutbody", homeRoot(t, e, dan), "f.bin", body)
	c := chunkOf(body, mib, 1)
	if _, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, 1, &failingReader{r: bytes.NewReader(c), n: mib / 2}, mib, sum(c)); err == nil {
		t.Fatal("a cut chunk was taken")
	}
	if _, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, 1, bytes.NewReader(c[:mib/2]), mib, sum(c)); err == nil {
		t.Fatal("a short chunk was taken")
	}
	st, err := e.svc.SessionStatus(e.ctx, dan, s.in.ID)
	if err != nil || len(st.Chunks) != 0 {
		t.Fatalf("status lists %+v (%v)", st.Chunks, err)
	}
	if n := stagedCount(t, e); n != 0 {
		t.Fatalf("%d staged files left by cut chunks", n)
	}
	// The length is checked before a byte is read; numbers out of range.
	if _, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, 1, bytes.NewReader(c[:10]), 10, sum(c[:10])); !is(err, files.ErrChunkSize) {
		t.Fatalf("a chunk of the wrong length: %v", err)
	}
	for _, n := range []int{0, 3} {
		if _, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, n, bytes.NewReader(c), mib, sum(c)); !is(err, files.ErrChunkRange) {
			t.Fatalf("chunk %d: %v", n, err)
		}
	}
}

// TestE2: a chunk with a wrong hash is refused and an earlier good copy
// stays; the same chunk again changes nothing; another good content
// replaces it.
func TestE2(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(mib+10, 3)
	s := startCreate(t, e, dan, "u_e2badhash", homeRoot(t, e, dan), "f.bin", body)
	s.put(t, 1)
	bad := sessBody(mib, 9)
	_, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, 1, bytes.NewReader(bad), mib, sum(chunkOf(body, mib, 1)))
	if !is(err, files.ErrHashMismatch) {
		t.Fatalf("a chunk with a wrong hash: %v", err)
	}
	st, _ := e.svc.SessionStatus(e.ctx, dan, s.in.ID)
	if len(st.Chunks) != 1 || !bytes.Equal(st.Chunks[0].Hash, sum(chunkOf(body, mib, 1))) {
		t.Fatalf("the good copy did not stay: %+v", st.Chunks)
	}
	s.put(t, 1) // the same again
	if _, err := e.svc.PutSessionChunk(e.ctx, dan, s.in.ID, 1, bytes.NewReader(bad), mib, sum(bad)); err != nil {
		t.Fatalf("another content: %v", err)
	}
	st, _ = e.svc.SessionStatus(e.ctx, dan, s.in.ID)
	if len(st.Chunks) != 1 || !bytes.Equal(st.Chunks[0].Hash, sum(bad)) {
		t.Fatalf("not replaced: %+v", st.Chunks)
	}
	if n := stagedCount(t, e); n != 1 {
		t.Fatalf("%d staged files for one chunk", n)
	}
}

// TestE3: a finish with chunks missing names them and leaves the session
// open; the finish after the last arrives succeeds.
func TestE3(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(3*mib+1, 4)
	s := startCreate(t, e, dan, "u_e3missing", homeRoot(t, e, dan), "f.bin", body)
	s.put(t, 1)
	s.put(t, 3)
	_, err := s.finish()
	if !is(err, files.ErrUploadIncomplete) || fmt.Sprint(detailsOf(err)) != "map[missing:[2 4]]" {
		t.Fatalf("finish with chunks missing: %v %v", err, detailsOf(err))
	}
	s.put(t, 2)
	s.put(t, 4)
	if f, err := s.finish(); err != nil || !f.Done.Created {
		t.Fatalf("finish: %v", err)
	}
	// A session of zero bytes has no chunks and finishes at once.
	z := startCreate(t, e, dan, "u_e3zerolen", homeRoot(t, e, dan), "empty.bin", nil)
	if f, err := z.finish(); err != nil || f.Done.Row.Size != 0 {
		t.Fatalf("an empty file: %+v %v", f, err)
	}
}

// versionsOf counts a file's versions.
func versionsOf(t *testing.T, e *env, u files.User, p string) int {
	t.Helper()
	vs, err := e.svc.Versions(e.ctx, u, p)
	if err != nil {
		t.Fatal(err)
	}
	return len(vs)
}

// headOf is the person's home storage's head.
func headOf(t *testing.T, e *env, u files.User) int64 {
	t.Helper()
	var h int64
	if err := e.pool.QueryRow(e.ctx, `SELECT seq FROM fs_feed_heads WHERE storage_key = $1`, fmt.Sprintf("home:%d", u.ID)).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// TestE4: a finish asked five times at once makes one file, one version,
// one number, and five equal answers. Without the claim each finish would
// join on its own: one would win and the other four be answered 412 (the
// etag moved), so the answers' equality is what fails without it.
func TestE4(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	rounds := 5
	if testing.Short() {
		rounds = 2
	}
	for round := range rounds {
		// A file of its own each round: versions saved seconds apart are
		// thinned to one, which would hide a second version.
		p := fmt.Sprintf("/f%d.bin", round)
		old := e.write(dan, p, "old")
		cur, _ := e.svc.Stat(e.ctx, dan, p)
		vs, head := versionsOf(t, e, dan, p), headOf(t, e, dan)
		body := sessBody(2*mib+round, byte(round))
		s := startReplace(t, e, dan, fmt.Sprintf("u_e4round%d", round), old.ID, cur.ETag, body)
		s.putAll(t)
		var wg sync.WaitGroup
		out := make([]files.SessionFinish, 5)
		errs := make([]error, 5)
		for i := range out {
			wg.Add(1)
			go func() { defer wg.Done(); out[i], errs[i] = s.finish() }()
		}
		wg.Wait()
		for i := range out {
			if errs[i] != nil || out[i].Done.Row.Etag != out[0].Done.Row.Etag || out[i].Done.Row.ChangeSeq != out[0].Done.Row.ChangeSeq || out[i].Done.Created {
				t.Fatalf("round %d answer %d: %+v %v; first %+v", round, i, out[i].Done.Row, errs[i], out[0].Done.Row)
			}
		}
		if got := versionsOf(t, e, dan, p); got != vs+1 {
			t.Fatalf("round %d: %d versions made", round, got-vs)
		}
		if got := headOf(t, e, dan); got != head+1 {
			t.Fatalf("round %d: %d numbers taken", round, got-head)
		}
		if e.read(dan, p) != string(body) {
			t.Fatalf("round %d: content", round)
		}
	}
}

// TestA3: two sessions finishing at once against one file with the same
// ifMatch: one wins, the other is 412, and its session stays open.
func TestA3(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	f := e.write(dan, "/f.bin", "old")
	cur, _ := e.svc.Stat(e.ctx, dan, "/f.bin")
	a := startReplace(t, e, dan, "u_a3sessa1", f.ID, cur.ETag, sessBody(mib+1, 1))
	b := startReplace(t, e, dan, "u_a3sessb1", f.ID, cur.ETag, sessBody(mib+2, 2))
	a.putAll(t)
	b.putAll(t)
	var wg sync.WaitGroup
	var ea, eb error
	wg.Add(2)
	go func() { defer wg.Done(); _, ea = a.finish() }()
	go func() { defer wg.Done(); _, eb = b.finish() }()
	wg.Wait()
	if (ea == nil) == (eb == nil) || !is(errors.Join(ea, eb), files.ErrPrecondition) {
		t.Fatalf("both or neither won: %v / %v", ea, eb)
	}
	loser := a
	if ea == nil {
		loser = b
	}
	if st, err := e.svc.SessionStatus(e.ctx, dan, loser.in.ID); err != nil || st.State != "open" {
		t.Fatalf("the loser's session: %+v %v", st, err)
	}
}

// TestE6: a session written to once every 23 hours never expires; one idle
// for longer than a day is gone, and the sweep removes it with its bytes.
func TestE6(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	var at atomic.Int64
	at.Store(time.Now().UnixNano())
	clock := func() time.Time { return time.Unix(0, at.Load()) }
	e.svc.SetSessionTiming(30*time.Second, 50*time.Second, clock)
	body := sessBody(5*mib, 6)
	s := startCreate(t, e, dan, "u_e6busy01", homeRoot(t, e, dan), "busy.bin", body)
	idle := startCreate(t, e, dan, "u_e6idle01", homeRoot(t, e, dan), "idle.bin", body)
	idle.put(t, 1)
	for n := 1; n <= 5; n++ {
		at.Add(int64(23 * time.Hour))
		s.put(t, n)
		if _, err := e.svc.ExpireSessions(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.SessionStatus(e.ctx, dan, idle.in.ID); !is(err, files.ErrUploadGone) {
		t.Fatalf("an idle session: %v", err)
	}
	if f, err := s.finish(); err != nil || !f.Done.Created {
		t.Fatalf("the busy session after five days: %v", err)
	}
	// Finished: its answer is kept a day after the finish, then gone.
	at.Add(int64(23 * time.Hour))
	if _, err := s.finish(); err != nil {
		t.Fatalf("23 hours after the finish: %v", err)
	}
	at.Add(int64(2 * time.Hour))
	if n, err := e.svc.ExpireSessions(e.ctx); err != nil || n != 1 {
		t.Fatalf("expired %d (%v)", n, err)
	}
	if _, err := s.finish(); !is(err, files.ErrUploadGone) {
		t.Fatalf("a day after the finish: %v", err)
	}
	if n := stagedCount(t, e); n != 0 {
		t.Fatalf("%d staged files left", n)
	}
}

// TestEAfresh: a finish refused 423 is judged afresh once the lock is
// released, with no chunk sent again; one refused 412 stays 412.
func TestEAfresh(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	f := e.write(dan, "/f.bin", "old")
	cur, _ := e.svc.Stat(e.ctx, dan, "/f.bin")
	s := startReplace(t, e, dan, "u_afresh01", f.ID, cur.ETag, sessBody(mib+5, 5))
	s.putAll(t)
	lk, err := e.svc.LockPath(e.ctx, dan, "/f.bin", false, false, "office", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.finish(); !is(err, files.ErrLocked) {
		t.Fatalf("a finish against a lock: %v", err)
	}
	if err := e.svc.UnlockPath(e.ctx, dan, "/f.bin", lk.Token); err != nil {
		t.Fatal(err)
	}
	if res, err := s.finish(); err != nil || res.Done.Created {
		t.Fatalf("after the lock went: %+v %v", res, err)
	}

	cur, _ = e.svc.Stat(e.ctx, dan, "/f.bin")
	p := startReplace(t, e, dan, "u_afresh02", f.ID, cur.ETag, sessBody(mib+6, 6))
	p.putAll(t)
	e.write(dan, "/f.bin", "changed meanwhile")
	for i := range 2 {
		if _, err := p.finish(); !is(err, files.ErrPrecondition) {
			t.Fatalf("finish %d after the etag moved: %v", i, err)
		}
	}
}

// TestSessionHashMismatch: chunks each good whose whole is not the hash
// announced: 422 with both hashes, nothing made, the session open; asked
// again over the same chunks, answered without joining them again.
func TestSessionHashMismatch(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(2*mib, 7)
	in := files.SessionStart{ID: "u_mismatch1", Target: files.Target{Parent: homeRoot(t, e, dan), Name: "f.bin"}, Size: int64(len(body)),
		Hash: sum([]byte("something else")), ChunkSize: mib, MTime: time.Now(), IfNoneMatch: true}
	if _, _, err := e.svc.StartSession(e.ctx, dan, in); err != nil {
		t.Fatal(err)
	}
	s := &sess{e: e, u: dan, in: in, body: body}
	s.putAll(t)
	var joins atomic.Int32
	e.svc.SetCrashHook(func(p string) {
		if p == "session:join" {
			joins.Add(1)
		}
	})
	for i := range 3 {
		_, err := s.finish()
		if !is(err, files.ErrHashMismatch) || !strings.Contains(fmt.Sprint(detailsOf(err)), hex.EncodeToString(sum(body))) {
			t.Fatalf("finish %d: %v %v", i, err, detailsOf(err))
		}
	}
	if n := joins.Load(); n != 1 {
		t.Fatalf("the same chunks were joined %d times", n)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/f.bin"); !is(err, files.ErrNotFound) {
		t.Fatalf("a file was made: %v", err)
	}
	if st, _ := e.svc.SessionStatus(e.ctx, dan, s.in.ID); st.State != "open" {
		t.Fatalf("state %s", st.State)
	}
}

// TestSessionPending: a join longer than the request may wait answers
// pending; it goes on without the request, and the next finish answers its
// file. A finish asked meanwhile waits on the same join.
func TestSessionPending(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.svc.SetSessionTiming(time.Second, 100*time.Millisecond, nil)
	s := startCreate(t, e, dan, "u_pending1", homeRoot(t, e, dan), "f.bin", sessBody(mib+3, 8))
	s.putAll(t)
	release := make(chan struct{})
	var joins atomic.Int32
	e.svc.SetCrashHook(func(p string) {
		if p == "session:join" {
			joins.Add(1)
			<-release
		}
	})
	ctx, cancel := context.WithCancel(e.ctx)
	if f, err := e.svc.FinishSession(ctx, dan, s.in.ID); err != nil || !f.Pending || f.Retry <= 0 {
		t.Fatalf("first: %+v %v", f, err)
	}
	cancel() // the request is gone; the join is not
	time.Sleep(1500 * time.Millisecond)
	if f, err := s.finish(); err != nil || !f.Pending {
		t.Fatalf("while joining (its lease kept past its length): %+v %v", f, err)
	}
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for {
		f, err := s.finish()
		if err != nil {
			t.Fatal(err)
		}
		if !f.Pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the join never ended")
		}
	}
	if n := joins.Load(); n != 1 {
		t.Fatalf("%d joins", n)
	}
}

// TestSessionAbort: an abort during the join makes the join make nothing;
// an abort once the write is past its gate waits for the file, so that
// nothing appears after it has answered.
func TestSessionAbort(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.svc.SetSessionTiming(time.Second, 5*time.Second, nil)
	root := homeRoot(t, e, dan)
	for _, at := range []string{"session:join", "write:intent"} {
		t.Run(at, func(t *testing.T) {
			name := strings.ReplaceAll(at, ":", "-") + ".bin"
			s := startCreate(t, e, dan, "u_abort"+strings.ReplaceAll(at, ":", ""), root, name, sessBody(mib+1, 9))
			s.putAll(t)
			reached, release := make(chan struct{}), make(chan struct{})
			e.svc.SetCrashHook(func(p string) {
				if p == at {
					close(reached)
					<-release
				}
			})
			done := make(chan error, 1)
			go func() { _, err := s.finish(); done <- err }()
			<-reached
			aborted := make(chan error, 1)
			go func() { aborted <- e.svc.AbortSession(e.ctx, dan, s.in.ID) }()
			if at == "write:intent" {
				select {
				case err := <-aborted:
					t.Fatalf("the abort answered while the file was being made: %v", err)
				case <-time.After(300 * time.Millisecond):
				}
			} else if err := <-aborted; err != nil {
				t.Fatal(err)
			}
			close(release)
			ferr := <-done
			if at == "write:intent" {
				if err := <-aborted; err != nil {
					t.Fatal(err)
				}
			}
			e.svc.SetCrashHook(nil)
			_, err := e.svc.Stat(e.ctx, dan, "/"+name)
			made := err == nil
			if at == "session:join" && (made || ferr == nil) {
				t.Fatalf("aborted while joining: made %v, finish %v", made, ferr)
			}
			if at == "write:intent" && (!made || ferr != nil) {
				t.Fatalf("aborted while committing: made %v, finish %v", made, ferr)
			}
			if _, err := e.svc.SessionStatus(e.ctx, dan, s.in.ID); !is(err, files.ErrUploadGone) {
				t.Fatalf("the session after its abort: %v", err)
			}
			if n := stagedCount(t, e); n != 0 {
				t.Fatalf("%d staged files left", n)
			}
		})
	}
}

// TestSessionStart: the same id with the same values finds the session;
// other values are upload_mismatch; values out of range are invalid; the
// target and quota are judged at the start.
func TestSessionStart(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	root := homeRoot(t, e, dan)
	body := sessBody(mib, 1)
	s := startCreate(t, e, dan, "u_startrule", root, "f.bin", body)
	if se, created, err := e.svc.StartSession(e.ctx, dan, s.in); err != nil || created || se.State != "open" {
		t.Fatalf("the same start again: %v %v", created, err)
	}
	other := s.in
	other.Size++
	if _, _, err := e.svc.StartSession(e.ctx, dan, other); !is(err, files.ErrUploadMismatch) {
		t.Fatalf("other values: %v", err)
	}
	base := files.SessionStart{ID: "u_startbad", Target: files.Target{Parent: root, Name: "g.bin"}, Size: 10, Hash: sum([]byte("x")),
		ChunkSize: mib, MTime: time.Now(), IfNoneMatch: true}
	for name, mod := range map[string]func(*files.SessionStart){
		"short id":       func(in *files.SessionStart) { in.ID = "u_1" },
		"small chunks":   func(in *files.SessionStart) { in.ChunkSize = mib - 1 },
		"large chunks":   func(in *files.SessionStart) { in.ChunkSize = 50*mib + 1 },
		"too many":       func(in *files.SessionStart) { in.Size = 10001 * mib },
		"no condition":   func(in *files.SessionStart) { in.IfNoneMatch = false },
		"both forms":     func(in *files.SessionStart) { in.Target.File = 5 },
		"negative size":  func(in *files.SessionStart) { in.Size = -1 },
		"no time":        func(in *files.SessionStart) { in.MTime = time.Time{} },
		"replace on nil": func(in *files.SessionStart) { in.Target = files.Target{File: 5}; in.IfNoneMatch = false },
	} {
		in := base
		mod(&in)
		if _, _, err := e.svc.StartSession(e.ctx, dan, in); !is(err, files.ErrSessionInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	e.write(dan, "/taken.bin", "x")
	taken := base
	taken.Target.Name = "taken.bin"
	if _, _, err := e.svc.StartSession(e.ctx, dan, taken); !is(err, files.ErrPrecondition) && !is(err, files.ErrExists) {
		t.Fatalf("a name taken: %v", err)
	}
	gone := base
	gone.Target.Parent = 987654321
	if _, _, err := e.svc.StartSession(e.ctx, dan, gone); !is(err, files.ErrNotFound) {
		t.Fatalf("no such folder: %v", err)
	}
	f := e.write(dan, "/plain.txt", "x")
	inFile := base
	inFile.Target.Parent = f.ID
	if _, _, err := e.svc.StartSession(e.ctx, dan, inFile); !is(err, files.ErrNotDir) {
		t.Fatalf("a file as the folder: %v", err)
	}
	eve := e.user("eve") // a person whose mounts nobody has read yet
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET quota_bytes = 100 WHERE id = $1`, eve.ID); err != nil {
		t.Fatal(err)
	}
	big := base
	big.ID, big.Size, big.Target.Parent = "u_startquota", 2*mib, homeRoot(t, e, eve)
	if _, _, err := e.svc.StartSession(e.ctx, eve, big); !is(err, files.ErrQuota) {
		t.Fatalf("over the quota: %v", err)
	}
}

// TestSessionFollowsFolder (R40): the folder a session creates in is
// moved while the chunks arrive: the file is made in that folder at its
// new place.
func TestSessionFollowsFolder(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	dir, err := e.svc.Mkdir(e.ctx, dan, "/inbox")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mkdir(e.ctx, dan, "/archive"); err != nil {
		t.Fatal(err)
	}
	body := sessBody(2*mib, 3)
	s := startCreate(t, e, dan, "u_follow01", dir.ID, "f.bin", body)
	s.put(t, 1)
	if _, _, err := e.svc.Move(e.ctx, dan, "/inbox", "/archive/inbox", false, nil); err != nil {
		t.Fatal(err)
	}
	s.put(t, 2)
	f, err := s.finish()
	if err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/archive/inbox/f.bin"); got != string(body) || *f.Done.Row.ParentID != dir.ID {
		t.Fatalf("not in the moved folder: %+v", f.Done.Row)
	}
}

// TestSessionUnchanged: a session whose bytes, time and bit are the file's
// already finishes as a write that changes nothing: no version, no number,
// the etag kept, and asked again the same answer.
func TestSessionUnchanged(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(mib+7, 4)
	mt := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	n, _, err := e.svc.Write(e.ctx, dan, "/f.bin", bytes.NewReader(body), int64(len(body)), files.WriteOptions{MTime: mt})
	if err != nil {
		t.Fatal(err)
	}
	vs, head := versionsOf(t, e, dan, "/f.bin"), headOf(t, e, dan)
	s := startReplace(t, e, dan, "u_unchang1", n.ID, n.ETag, body)
	s.putAll(t)
	for range 2 {
		f, err := s.finish()
		if err != nil || f.Done.Row.Etag != n.ETag || f.Done.Created {
			t.Fatalf("%+v %v", f.Done.Row, err)
		}
	}
	if versionsOf(t, e, dan, "/f.bin") != vs || headOf(t, e, dan) != head {
		t.Fatal("a write that changed nothing made a version or a number")
	}
}

// TestSessionInfected: a session whose file the scanner refuses (strict
// mode) is removed with its chunks; nothing is made.
func TestSessionInfected(t *testing.T) {
	e := newEnv(t, fakeScanner{})
	e.strict()
	dan := e.user("dan")
	body := append(sessBody(mib, 5), []byte("EICAR")...)
	s := startCreate(t, e, dan, "u_infected", homeRoot(t, e, dan), "f.bin", body)
	s.putAll(t)
	if _, err := s.finish(); !is(err, files.ErrInfected) {
		t.Fatalf("finish: %v", err)
	}
	if _, err := e.svc.SessionStatus(e.ctx, dan, s.in.ID); !is(err, files.ErrUploadGone) {
		t.Fatalf("the session: %v", err)
	}
	if n := stagedCount(t, e); n != 0 {
		t.Fatalf("%d staged files left", n)
	}
}

// TestSessionSweepSparesChunks: the staged-bytes sweep takes old bytes
// nobody names, never a session's chunk however old.
func TestSessionSweepSparesChunks(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := sessBody(2*mib, 6)
	s := startCreate(t, e, dan, "u_sweep001", homeRoot(t, e, dan), "f.bin", body)
	s.putAll(t)
	dir := filepath.Join(e.root, storage.StagingDir)
	orphan := filepath.Join(dir, "orphan")
	if err := os.WriteFile(orphan, []byte("left by a dead upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-72 * time.Hour)
	names, _ := os.ReadDir(dir)
	for _, n := range names {
		if err := os.Chtimes(filepath.Join(dir, n.Name()), old, old); err != nil {
			t.Fatal(err)
		}
	}
	n, err := e.svc.SweepStaged(e.ctx)
	if err != nil || n != 1 {
		t.Fatalf("swept %d (%v)", n, err)
	}
	if _, err := s.finish(); err != nil {
		t.Fatalf("finish after the sweep: %v", err)
	}
}

// TestSessionAtRest (B4 for sessions): into a folder encrypted at rest,
// the chunks wait sealed, the file is sealed at its place, and the hash
// recorded is the plain bytes' hash.
func TestSessionAtRest(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	dir, err := e.svc.Mkdir(e.ctx, alice, "/Secret")
	if err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Secret", files.CryptRest, nil)
	plain := bytes.Repeat([]byte("plain words of a secret file. "), (mib+500)/30)
	s := startCreate(t, e.env, alice, "u_atrest01", dir.ID, "f.txt", plain)
	s.putAll(t)
	names, err := os.ReadDir(filepath.Join(e.root, storage.StagingDir))
	if err != nil || len(names) != 2 {
		t.Fatalf("staged: %d %v", len(names), err)
	}
	for _, n := range names {
		raw, _ := os.ReadFile(filepath.Join(e.root, storage.StagingDir, n.Name()))
		if bytes.Contains(raw, []byte("plain words")) {
			t.Fatal("a chunk waits unsealed")
		}
	}
	f, err := s.finish()
	if err != nil {
		t.Fatal(err)
	}
	if e.keyedBy(home(alice, "Secret/f.txt")) == "" || !bytes.Equal(f.Done.Row.ContentHash, sum(plain)) || e.read(alice, "/Secret/f.txt") != string(plain) {
		t.Fatalf("stored sealed %v, hash of the plain bytes %v", e.keyedBy(home(alice, "Secret/f.txt")) != "", bytes.Equal(f.Done.Row.ContentHash, sum(plain)))
	}
}

// TestSessionLeaseLapsed: a finish that stalls past its lease (alive, but
// with no renewal reaching the database) is refused at its gate, so a
// lease that ran out never makes a file: the stalled join makes nothing,
// the next look opens the session again, and a later join makes the file
// once. Shown to fail with the gate's lease check taken away (the stalled
// join then makes the file: one join, not two).
func TestSessionLeaseLapsed(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	// A lease of an hour: no renewal comes during the test, as when a
	// process stalls; the test runs the lease out by hand.
	e.svc.SetSessionTiming(time.Hour, 10*time.Second, nil)
	s := startCreate(t, e, dan, "u_lapsed01", homeRoot(t, e, dan), "f.bin", sessBody(mib+2, 1))
	s.putAll(t)
	reached, release := make(chan struct{}), make(chan struct{})
	var joins atomic.Int32
	var once sync.Once
	e.svc.SetCrashHook(func(p string) {
		switch p {
		case "session:join":
			joins.Add(1)
		case "write:judged": // under the hold, just before the gate
			once.Do(func() {
				close(reached)
				<-release
			})
		}
	})
	done := make(chan files.SessionFinish, 1)
	go func() {
		f, err := s.finish()
		if err != nil {
			t.Error(err)
		}
		done <- f
	}()
	<-reached
	if _, err := e.pool.Exec(e.ctx, `UPDATE sync_uploads SET lease_until = clock_timestamp() - interval '1 second' WHERE upload_id = $1`, s.in.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	f := <-done
	e.svc.SetCrashHook(nil)
	if n := joins.Load(); n != 2 {
		t.Fatalf("%d joins: the stalled one must be refused at its gate and a second make the file", n)
	}
	if !f.Done.Created || e.read(dan, "/f.bin") != string(s.body) {
		t.Fatalf("the file: %+v", f.Done.Row)
	}
}

// TestSessionChunkBytesLost: a chunk whose row stands but whose bytes are
// gone (lost behind Hearth's back): the finish answers 409 naming that
// chunk (never 404, which would name the target), the status no longer
// lists it, and the client sending only the chunks the status lacks
// finishes the file.
func TestSessionChunkBytesLost(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	s := startCreate(t, e, dan, "u_lostbyte", homeRoot(t, e, dan), "f.bin", sessBody(2*mib+4, 2))
	s.putAll(t)
	var staged string
	if err := e.pool.QueryRow(e.ctx, `SELECT c.staged FROM sync_upload_chunks c JOIN sync_uploads u ON u.id = c.upload_id WHERE u.upload_id = $1 AND c.n = 2`, s.in.ID).Scan(&staged); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.root, staged)); err != nil {
		t.Fatal(err)
	}
	_, err := s.finish()
	if !is(err, files.ErrUploadIncomplete) || fmt.Sprint(detailsOf(err)) != "map[missing:[2]]" {
		t.Fatalf("a finish over lost chunk bytes: %v %v", err, detailsOf(err))
	}
	st, err := e.svc.SessionStatus(e.ctx, dan, s.in.ID)
	if err != nil || len(st.Chunks) != 2 {
		t.Fatalf("status: %+v %v", st.Chunks, err)
	}
	s.put(t, 2) // what the status lacks, and nothing else
	if f, err := s.finish(); err != nil || e.read(dan, "/f.bin") != string(s.body) {
		t.Fatalf("after sending the chunk again: %+v %v", f, err)
	}
}

// TestSessionExternal: a session whose file goes to external storage
// (where nothing stages and no intent is written) is made, finished once,
// and an abort during its join makes nothing.
func TestSessionExternal(t *testing.T) {
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	root := t.TempDir()
	primary, err := local.New(root)
	if err != nil {
		t.Fatal(err)
	}
	far, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv),
		External: func(context.Context, files.ExternalMount) (storage.Backend, error) { return far, nil }})
	e := &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us, root: root}
	u := e.user("dan")
	if _, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &u.ID, Name: "Far", Kind: "local", Params: []byte(`{}`), GroupIds: []int64{}}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	farDir, err := e.svc.Stat(e.ctx, u, "/Far")
	if err != nil {
		t.Fatal(err)
	}
	s := startCreate(t, e, u, "u_external", farDir.ID, "big.bin", sessBody(2*mib+9, 3))
	s.putAll(t)
	f, err := s.finish()
	if err != nil || !f.Done.Created || e.read(u, "/Far/big.bin") != string(s.body) {
		t.Fatalf("finish to external storage: %+v %v", f, err)
	}
	if again, err := s.finish(); err != nil || again.Done.Row.Etag != f.Done.Row.Etag {
		t.Fatalf("asked again: %+v %v", again.Done.Row, err)
	}

	e.svc.SetSessionTiming(time.Second, 5*time.Second, nil)
	a := startCreate(t, e, u, "u_extabort", farDir.ID, "aborted.bin", sessBody(mib+1, 4))
	a.putAll(t)
	reached, release := make(chan struct{}), make(chan struct{})
	e.svc.SetCrashHook(func(p string) {
		if p == "session:join" {
			close(reached)
			<-release
		}
	})
	done := make(chan error, 1)
	go func() { _, err := a.finish(); done <- err }()
	<-reached
	if err := e.svc.AbortSession(e.ctx, u, a.in.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	e.svc.SetCrashHook(nil)
	if _, err := far.Stat(e.ctx, "aborted.bin"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("the far side holds the aborted file: %v", err)
	}
}
