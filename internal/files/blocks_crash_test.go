package files_test

import (
	"bytes"
	"context"
	"testing"

	"hearth/internal/files"
)

// B-crash (docs/sync.md 3.18; docs/sync-api.md 21.7): the server killed
// at the join's start, during a block upload's build, right after its
// gate and at its end, on local disk and S3, with crash_test.go's
// harness. A kill before the write's intent leaves no file and the
// session open with every received chunk; the next finish (after a
// restart, and on local disk also without one) builds again and makes
// the file once. A kill after it
// leaves the file to recovery, as for any write. In every case the tree
// at the end is the tree of a finish without a kill.
//
// A block upload adds no protection of its own to a finish: the staging
// out of sight, the gate, the lease and the record are section 10's, each
// shown to fail without its protection by the session tests (progress,
// sync merge 3). What this adds is that the build, with its reads of
// other files, keeps to them at every point.

// The block upload the crash tests finish: /big.bin (written whole and
// cut) replaced by itself with one MiB changed, so the build takes chunks
// from the received ones and from ranges of the file it replaces.
const crashBlocks = "b_crash00001"

func init() {
	crashOps["blockfinish"] = func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, err := s.FinishBlockSession(ctx, u, crashBlocks)
		return err
	}
}

// blockCrashPoints are the points that are a block upload's own: the
// join's start, the build (after its first chunk), the moment after the
// gate (the write's intent) and the end. The write's other steps
// (judged, kept, shown, recorded) are the same code on the same path as
// section 10's finish, and TestCrashSession kills at each of them; they
// are not repeated here, to keep the package's run short.
var blockCrashPoints = []string{"session:join", "blocks:chunk", "write:intent", "session:joined"}

// startCrashBlocks writes /big.bin, cuts it, and starts and fills the
// block upload that replaces it; it answers the new content.
func (w *crashWorld) startCrashBlocks() []byte {
	w.t.Helper()
	// Just over the least size that travels by blocks: the points are
	// what is tested, and every world cuts the file anew.
	old := blockData(9*mib+mib/2, 200)
	n, _, err := w.svc.Write(w.ctx, w.u, "/big.bin", bytes.NewReader(old), int64(len(old)), files.WriteOptions{MTime: crashOld})
	if err != nil {
		w.t.Fatal(err)
	}
	if err := w.svc.CutFile(w.ctx, n.ID, 0); err != nil {
		w.t.Fatal(err)
	}
	body := edited(old, 4*mib, 64<<10, 201)
	e := &env{t: w.t, pool: w.pool, svc: w.svc, ctx: w.ctx}
	b := &blk{e: e, u: w.u, body: body, in: files.BlockStart{ID: crashBlocks, Target: files.Target{File: n.ID}, Manifest: cutOf(w.t, body),
		MTime: crashNew, IfMatch: n.ETag}}
	se, _, err := w.svc.StartBlockSession(w.ctx, w.u, b.in)
	if err != nil {
		w.t.Fatal(err)
	}
	if len(se.Need) == 0 || len(se.Need) == len(b.in.Manifest.Sizes) {
		w.t.Fatalf("the crash upload needs %v of %d chunks: it must take some from the old file and some from the client", se.Need, len(b.in.Manifest.Sizes))
	}
	b.put(w.t, se.Need...)
	return body
}

func TestCrashBlocks(t *testing.T) {
	for _, kind := range crashKinds() {
		ref := newCrashWorld(t, kind)
		want := ref.startCrashBlocks()
		done, err := ref.svc.FinishBlockSession(ref.ctx, ref.u, crashBlocks)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		after := ref.mustState("without a crash")
		points, hows := blockCrashPoints, []string{"restart", "next finish"}
		if kind != "local" {
			// On S3, where a source is read as ranges of an object: the
			// build and the gate, recovered by a restart.
			points, hows = []string{"blocks:chunk", "write:intent"}, hows[:1]
		}
		for _, at := range points {
			for _, how := range hows {
				t.Run(kind+"/"+at+"/"+how, func(t *testing.T) {
					w := newCrashWorld(t, kind)
					w.startCrashBlocks()
					before := w.mustState("before the kill")
					w.killSession("blockfinish", at, crashLease)
					restarted := crashService(t, w.pool, w.store)
					if at == "session:join" || at == "blocks:chunk" {
						// Killed before the intent: nothing shows, and the
						// session is open with what it had.
						sameTree(t, "nothing visible of a build that died", w.mustState("after the kill"), before, true, true)
						se, err := restarted.BlockSessionStatus(w.ctx, w.u, crashBlocks)
						if err != nil || se.State != "open" || len(se.Need) != 0 {
							t.Fatalf("the session after the kill: %+v %v", se, err)
						}
					}
					if how == "restart" {
						if _, err := restarted.Recover(w.ctx); err != nil {
							t.Fatalf("recover: %v", err)
						}
					}
					first, err := restarted.FinishBlockSession(w.ctx, w.u, crashBlocks)
					if err != nil || first.Pending {
						t.Fatalf("the finish after the kill: %+v %v", first, err)
					}
					if first.Done.Created != done.Done.Created || !bytesEq(first.Done.Row.ContentHash, done.Done.Row.ContentHash) {
						t.Fatalf("finished as %+v, without a kill %+v", first.Done.Row, done.Done.Row)
					}
					got := w.mustState("after " + how)
					sameTree(t, "the file made once, as without a kill", got, after, false, kind == "local")
					r, _, err := restarted.Read(w.ctx, w.u, "/big.bin", 0, -1)
					if err != nil {
						t.Fatal(err)
					}
					var buf bytes.Buffer
					_, _ = buf.ReadFrom(r)
					r.Close()
					if !bytes.Equal(buf.Bytes(), want) {
						t.Fatal("the file is not the manifest's bytes")
					}
					again, err := restarted.FinishBlockSession(w.ctx, w.u, crashBlocks)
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
}
