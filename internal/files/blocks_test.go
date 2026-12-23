package files_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"hearth/internal/blocks"
	"hearth/internal/db/store"
	"hearth/internal/e2ee"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// Block transfer on the files service (docs/sync-api.md section 21): the
// contract's invariants BL1 to BL6 by name, and docs/sync.md 3.18's
// B-probe (in TestBL2), B-race, B-stale (in TestBL3) and B-doors. The
// HTTP shapes are internal/httpapi's tests; a kill during a build is
// TestCrashBlocks (blocks_crash_test.go).
//
// Each protection was taken away once and its test seen to fail
// (2026-11-27), as AGENTS.md asks of race tests:
//   - the hash check of a range read from a source (blockbuild.go
//     readSource): TestBL3 fails (the build goes on to the whole-file
//     check, which answers hash_mismatch instead of blocks_missing);
//   - the area's root in the lookup: TestBL2 fails ("the owner's files
//     outside the share supplied chunks"); the nested mounts' exclusion
//     and the root's anchor by its entry id: TestBlockAreas fails;
//   - the right to read on a source mount: TestBL2 fails (the drop
//     folder);
//   - the server's own cutter over a client's manifest: TestBL6 fails
//     (a client's own cuts are kept);
//   - looking a received chunk up by its hash: TestBlockRepeats fails;
//   - the etag on a manifest request: TestBlockManifest fails.
// The source's row check at the opening (same entry, same content) is
// backed by the hash check and has no test that fails without it alone.

// blockData is n bytes of noise that differ by seed: content that cuts
// into chunks of every size, as files do.
func blockData(n int, seed uint64) []byte {
	b := make([]byte, n)
	var s [32]byte
	s[0], s[1] = byte(seed), byte(seed>>8)
	_, _ = rand.NewChaCha8(s).Read(b)
	return b
}

// cutOf is the manifest of body: internal/blocks' chunker over the bytes
// (held to the reference's vectors and cross-check set by its own tests).
func cutOf(t testing.TB, body []byte) blocks.Manifest {
	t.Helper()
	m, err := blocks.Cut(bytes.NewReader(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// blk is one block upload under test: its start and its body.
type blk struct {
	e    *env
	u    files.User
	in   files.BlockStart
	body []byte
}

var blkTime = time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)

// blockCreate starts a block upload that creates name in folder parent;
// it answers what the server needs.
func blockCreate(t *testing.T, e *env, u files.User, id string, parent int64, name string, body []byte, sources ...string) (*blk, []int) {
	t.Helper()
	b := &blk{e: e, u: u, body: body, in: files.BlockStart{ID: id, Target: files.Target{Parent: parent, Name: name}, Manifest: cutOf(t, body),
		Sources: sources, MTime: blkTime, IfNoneMatch: true}}
	se, created, err := e.svc.StartBlockSession(e.ctx, u, b.in)
	if err != nil || !created {
		t.Fatalf("start %s: created %v, %v", id, created, err)
	}
	return b, se.Need
}

// blockReplace starts a block upload that replaces file's content, on its
// etag.
func blockReplace(t *testing.T, e *env, u files.User, id string, file int64, etag string, body []byte, sources ...string) (*blk, []int) {
	t.Helper()
	b := &blk{e: e, u: u, body: body, in: files.BlockStart{ID: id, Target: files.Target{File: file}, Manifest: cutOf(t, body),
		Sources: sources, MTime: blkTime.Add(time.Hour), IfMatch: etag}}
	se, created, err := e.svc.StartBlockSession(e.ctx, u, b.in)
	if err != nil || !created {
		t.Fatalf("start %s: created %v, %v", id, created, err)
	}
	return b, se.Need
}

// chunk is the bytes of the manifest's chunk i.
func (b *blk) chunk(i int) []byte {
	at := b.in.Manifest.Offset(i)
	return b.body[at : at+int64(b.in.Manifest.Sizes[i])]
}

func (b *blk) put(t *testing.T, idx ...int) {
	t.Helper()
	for _, i := range idx {
		c := b.chunk(i)
		if _, err := b.e.svc.PutBlockChunk(b.e.ctx, b.u, b.in.ID, i, bytes.NewReader(c), int64(len(c)), sum(c)); err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
	}
}

func (b *blk) finish() (files.SessionFinish, error) {
	return b.e.svc.FinishBlockSession(b.e.ctx, b.u, b.in.ID)
}

// mustFinish finishes and checks the file made is the body, with the
// manifest's hash recorded.
func (b *blk) mustFinish(t *testing.T) files.SessionFinish {
	t.Helper()
	f, err := b.finish()
	if err != nil || f.Pending {
		t.Fatalf("finish %s: %+v %v", b.in.ID, f, err)
	}
	if !bytes.Equal(f.Done.Row.ContentHash, b.in.Manifest.Hash[:]) || f.Done.Row.Size != int64(len(b.body)) {
		t.Fatalf("finish %s: the file recorded is not the manifest's: %x, %d bytes", b.in.ID, f.Done.Row.ContentHash, f.Done.Row.Size)
	}
	return f
}

func (b *blk) need(t *testing.T) []int {
	t.Helper()
	se, err := b.e.svc.BlockSessionStatus(b.e.ctx, b.u, b.in.ID)
	if err != nil {
		t.Fatalf("status %s: %v", b.in.ID, err)
	}
	return se.Need
}

// all are every index of a manifest of n chunks.
func all(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// readAll reads a file's bytes through the ordinary read door.
func readAll(t *testing.T, e *env, u files.User, p string) []byte {
	t.Helper()
	r, _, err := e.svc.Read(e.ctx, u, p, 0, -1)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// writeBig writes body whole at p (the ordinary door) and cuts it, as the
// cutting job would: a file with a manifest that no block upload made.
func writeBig(t *testing.T, e *env, u files.User, p string, body []byte) files.Node {
	t.Helper()
	n, _, err := e.svc.Write(e.ctx, u, p, bytes.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	if err := e.svc.CutFile(e.ctx, n.ID, 0); err != nil {
		t.Fatalf("cut %s: %v", p, err)
	}
	return n
}

// manifestOf is the manifest the server gives out for the file at p.
func manifestOf(t *testing.T, e *env, u files.User, p string) blocks.Manifest {
	t.Helper()
	n, err := e.svc.Stat(e.ctx, u, p)
	if err != nil {
		t.Fatal(err)
	}
	fm, err := e.svc.ManifestOf(e.ctx, u, n.ID, n.ETag)
	if err != nil || fm.Computing {
		t.Fatalf("manifest of %s: computing %v, %v", p, fm.Computing, err)
	}
	return fm.Manifest
}

func sameManifest(a, b blocks.Manifest) bool {
	return a.Size == b.Size && a.Hash == b.Hash && slices.Equal(a.Sizes, b.Sizes) && slices.Equal(a.Hashes, b.Hashes)
}

// edited is body with n bytes overwritten at off.
func edited(body []byte, off, n int, seed uint64) []byte {
	out := bytes.Clone(body)
	copy(out[off:], blockData(n, seed))
	return out
}

// needErr is the `need` of a blocks_missing refusal.
func needErr(t *testing.T, err error) []int {
	t.Helper()
	if !errors.Is(err, files.ErrBlocksMissing) {
		t.Fatalf("want blocks_missing, got %v", err)
	}
	d, ok := detailsOf(err).(map[string]any)
	if !ok {
		t.Fatalf("blocks_missing without details: %v", detailsOf(err))
	}
	return d["need"].([]int)
}

func reasonOf(err error) string {
	d, _ := detailsOf(err).(map[string]string)
	return d["reason"]
}

// TestBlockRoundTrip: a new file by blocks needs every chunk; changed in
// the middle and sent again it needs only the chunks that changed; the
// old content is a version; a finish asked again answers the same entry.
func TestBlockRoundTrip(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := blockData(24*mib+777, 1)
	b, need := blockCreate(t, e, dan, "b_round001", homeRoot(t, e, dan), "big.bin", body)
	n := len(b.in.Manifest.Sizes)
	if n < 4 || !slices.Equal(need, all(n)) {
		t.Fatalf("a new file's need: %v of %d chunks", need, n)
	}
	// In any order, several at once; the status says what is left.
	b.put(t, n-1, 0)
	if got := b.need(t); !slices.Equal(got, all(n)[1:n-1]) {
		t.Fatalf("need after two chunks: %v", got)
	}
	if _, err := b.finish(); !slices.Equal(needErr(t, err), all(n)[1:n-1]) {
		t.Fatalf("a finish with chunks missing: %v", err)
	}
	b.put(t, all(n)[1:n-1]...)
	b.put(t, 0) // again: nothing changes
	f := b.mustFinish(t)
	if !f.Done.Created || !bytes.Equal(readAll(t, e, dan, "/big.bin"), body) {
		t.Fatal("the file made is not the body")
	}
	if !f.Done.Row.Mtime.Equal(blkTime) {
		t.Fatalf("mtime %v", f.Done.Row.Mtime)
	}
	if again, err := b.finish(); err != nil || again.Done.Row.Etag != f.Done.Row.Etag || !again.Done.Created {
		t.Fatalf("asked again: %+v %v", again.Done.Row, err)
	}
	if stagedCount(t, e) != 0 {
		t.Fatalf("%d staged files left after the finish", stagedCount(t, e))
	}

	// Changed in the middle: one MiB overwritten.
	changed := edited(body, 12*mib, mib, 2)
	r, need := blockReplace(t, e, dan, "b_round002", f.Done.Row.ID, f.Done.Row.Etag, changed)
	if len(need) == 0 || len(need) > 3 {
		t.Fatalf("an edit of one MiB needs %v of %d chunks", need, len(r.in.Manifest.Sizes))
	}
	var sent int
	for _, i := range need {
		sent += int(r.in.Manifest.Sizes[i])
	}
	r.put(t, need...)
	if got := r.need(t); len(got) != 0 {
		t.Fatalf("need after sending what was asked: %v", got)
	}
	g := r.mustFinish(t)
	if g.Done.Created || g.Done.Row.Etag == f.Done.Row.Etag || !bytes.Equal(readAll(t, e, dan, "/big.bin"), changed) {
		t.Fatal("the replaced file is not the changed body")
	}
	if versionsOf(t, e, dan, "/big.bin") != 1 {
		t.Fatalf("versions: %d", versionsOf(t, e, dan, "/big.bin"))
	}
	t.Logf("a %d MiB file with 1 MiB changed: %d of %d chunks sent, %d bytes of %d", len(body)/mib, len(need), len(r.in.Manifest.Sizes), sent, len(changed))

	// A repeated start with the same body is the same session; with
	// another manifest it is a mismatch; section 10's doors do not know a
	// block upload, nor this door a section 10 session.
	c, _ := blockCreate(t, e, dan, "b_round003", homeRoot(t, e, dan), "other.bin", changed)
	if _, created, err := e.svc.StartBlockSession(e.ctx, dan, c.in); err != nil || created {
		t.Fatalf("a repeated start: created %v, %v", created, err)
	}
	other := c.in
	other.Manifest = cutOf(t, body)
	if _, _, err := e.svc.StartBlockSession(e.ctx, dan, other); !is(err, files.ErrUploadMismatch) {
		t.Fatalf("another manifest under the same id: %v", err)
	}
	if _, err := e.svc.SessionStatus(e.ctx, dan, c.in.ID); !is(err, files.ErrUploadGone) {
		t.Fatalf("section 10's status of a block upload: %v", err)
	}
	if _, err := e.svc.FinishSession(e.ctx, dan, c.in.ID); !is(err, files.ErrUploadGone) {
		t.Fatalf("section 10's finish of a block upload: %v", err)
	}
	if err := e.svc.AbortSession(e.ctx, dan, c.in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BlockSessionStatus(e.ctx, dan, c.in.ID); err != nil {
		t.Fatalf("section 10's abort removed a block upload: %v", err)
	}
	// Everything is found in the files there now: nothing to send, and
	// the copy is made of ranges alone.
	if got := c.need(t); len(got) != 0 {
		t.Fatalf("a copy of a file that is there needs %v", got)
	}
	c.mustFinish(t)
	if !bytes.Equal(readAll(t, e, dan, "/other.bin"), changed) {
		t.Fatal("the copy made of ranges is not the body")
	}
	if err := e.svc.AbortBlockSession(e.ctx, dan, c.in.ID); err != nil {
		t.Fatal(err)
	}
}

// TestBlockChunkRules: a chunk is stored only at an index of the manifest,
// with that chunk's length and hash, its bytes hashing to it (21.7).
func TestBlockChunkRules(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := blockData(20*mib, 3)
	b, _ := blockCreate(t, e, dan, "b_rules001", homeRoot(t, e, dan), "f.bin", body)
	n := len(b.in.Manifest.Sizes)
	c := b.chunk(1)
	put := func(i int, data []byte, size int64, hash []byte) error {
		_, err := e.svc.PutBlockChunk(e.ctx, dan, b.in.ID, i, bytes.NewReader(data), size, hash)
		return err
	}
	if err := put(n, c, int64(len(c)), sum(c)); !is(err, files.ErrChunkRange) {
		t.Fatalf("an index outside the manifest: %v", err)
	}
	if err := put(-1, c, int64(len(c)), sum(c)); !is(err, files.ErrChunkRange) {
		t.Fatalf("a negative index: %v", err)
	}
	if err := put(1, c[:len(c)-1], int64(len(c)-1), sum(c[:len(c)-1])); !is(err, files.ErrChunkSize) {
		t.Fatalf("another length: %v", err)
	}
	wrong := bytes.Clone(c)
	wrong[0] ^= 1
	if err := put(1, wrong, int64(len(wrong)), sum(wrong)); !is(err, files.ErrHashMismatch) {
		t.Fatalf("another hash than the manifest's: %v", err)
	}
	if err := put(1, wrong, int64(len(wrong)), sum(c)); !is(err, files.ErrHashMismatch) {
		t.Fatalf("bytes that are not the hash announced: %v", err)
	}
	if got := b.need(t); !slices.Equal(got, all(n)) || stagedCount(t, e) != 0 {
		t.Fatalf("refused chunks left something: need %v, %d staged", got, stagedCount(t, e))
	}
	if err := put(1, c, int64(len(c)), sum(c)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PutSessionChunk(e.ctx, dan, b.in.ID, 1, bytes.NewReader(c), int64(len(c)), sum(c)); !is(err, files.ErrUploadGone) {
		t.Fatalf("section 10's chunk door on a block upload: %v", err)
	}
}

// TestBlockRepeats: a chunk the manifest names many times (megabytes of
// equal bytes) is needed once, at its first place, stored once, and
// serves every place.
func TestBlockRepeats(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := append(blockData(3*mib, 4), make([]byte, 40*mib)...) // noise, then zeros: chunks of Max
	body = append(body, blockData(2*mib, 5)...)
	b, need := blockCreate(t, e, dan, "b_repeat01", homeRoot(t, e, dan), "sparse.bin", body)
	m := b.in.Manifest
	distinct := map[[32]byte]bool{}
	for _, h := range m.Hashes {
		distinct[h] = true
	}
	if len(distinct) >= len(m.Hashes)-2 || len(need) != len(distinct) {
		t.Fatalf("need %v for %d chunks, %d distinct", need, len(m.Hashes), len(distinct))
	}
	// Sent at a later place of the same chunk: it serves the first too.
	var zero int = -1
	for i := 1; i < len(m.Hashes); i++ {
		if m.Hashes[i] == m.Hashes[i-1] {
			zero = i
			break
		}
	}
	for _, i := range need {
		if zero >= 0 && m.Hashes[i] == m.Hashes[zero] {
			b.put(t, zero, zero+1) // twice, by two places: stored once
			continue
		}
		b.put(t, i)
	}
	if stagedCount(t, e) != len(distinct) {
		t.Fatalf("%d chunks staged for %d distinct", stagedCount(t, e), len(distinct))
	}
	b.mustFinish(t)
	if !bytes.Equal(readAll(t, e, dan, "/sparse.bin"), body) {
		t.Fatal("the file is not the body")
	}
}

// TestBL1: every file is whole on its storage. With every manifest, index
// row and session removed, every file reads as before with its recorded
// hash; and the store's folder holds nothing but the files.
func TestBL1(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	a := blockData(20*mib, 6)
	x, need := blockCreate(t, e, dan, "b_bl1_0001", homeRoot(t, e, dan), "a.bin", a)
	x.put(t, need...)
	fa := x.mustFinish(t)
	b := edited(a, 5*mib, 2*mib, 7)
	y, need := blockReplace(t, e, dan, "b_bl1_0002", fa.Done.Row.ID, fa.Done.Row.Etag, b)
	y.put(t, need...)
	y.mustFinish(t)
	c := append(bytes.Clone(b[:9*mib]), a[3*mib:]...) // made of both
	z, need := blockCreate(t, e, dan, "b_bl1_0003", homeRoot(t, e, dan), "c.bin", c)
	z.put(t, need...)
	z.mustFinish(t)
	// An unfinished one too.
	w, need := blockCreate(t, e, dan, "b_bl1_0004", homeRoot(t, e, dan), "never.bin", blockData(10*mib, 8))
	w.put(t, need[0])

	for _, table := range []string{"sync_manifest_chunks", "sync_manifests", "sync_upload_chunks", "sync_upload_plans", "sync_uploads"} {
		if _, err := e.pool.Exec(e.ctx, "DELETE FROM "+table); err != nil {
			t.Fatal(err)
		}
	}
	for p, want := range map[string][]byte{"/a.bin": b, "/c.bin": c} {
		got := readAll(t, e, dan, p)
		n, err := e.svc.Stat(e.ctx, dan, p)
		if err != nil {
			t.Fatal(err)
		}
		row, err := e.q.GetEntryByID(e.ctx, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) || !bytes.Equal(sum(got), row.ContentHash) {
			t.Fatalf("%s does not read as its recorded hash without the manifests", p)
		}
		// On disk it is the one plain file.
		raw, err := os.ReadFile(filepath.Join(e.root, "users", fmt.Sprint(dan.ID), "files", p))
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatalf("%s is not whole and plain on disk: %v", p, err)
		}
	}
	// The version kept of a.bin is whole too.
	vs, err := e.svc.Versions(e.ctx, dan, "/a.bin")
	if err != nil || len(vs) != 1 {
		t.Fatalf("versions: %v %v", vs, err)
	}
	_, _, r, err := e.svc.ReadVersion(e.ctx, dan, "/a.bin", vs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(old, a) {
		t.Fatal("the version kept is not the old content")
	}
}

// share gives to the folder at p of owner a share for with, and answers
// the share's mount id.
func share(t *testing.T, e *env, owner, with files.User, p string, perm files.Perm) string {
	t.Helper()
	n, err := e.svc.Stat(e.ctx, owner, p)
	if err != nil {
		t.Fatal(err)
	}
	row, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: owner.ID, FileID: n.ID, ShareType: "user", WithUserID: &with.ID, Permissions: int32(perm)})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	return fmt.Sprintf("share:%d", row.ID)
}

// TestBL2 (and B-probe): `need` depends on nothing outside the set of
// 21.6. A chunk only another account holds is always "send it"; so is one
// in the owner's files outside a share, in the trash, in a version, or in
// another session; a share's files count only when the share is named.
func TestBL2(t *testing.T) {
	e := newEnv(t, nil)
	alice, bob := e.user("alice"), e.user("bob")
	secret, shared := blockData(20*mib, 10), blockData(20*mib, 11)
	if _, err := e.svc.Mkdir(e.ctx, bob, "/Shared"); err != nil {
		t.Fatal(err)
	}
	writeBig(t, e, bob, "/secret.bin", secret)
	writeBig(t, e, bob, "/Shared/shared.bin", shared)
	root := homeRoot(t, e, alice)
	whole := func(body []byte) []int { return all(len(cutOf(t, body).Sizes)) }

	// Bob holds both; alice has no way to them: everything is needed, and
	// the answer is the same as for content nobody holds.
	p1, need := blockCreate(t, e, alice, "b_probe001", root, "p1.bin", secret)
	if !slices.Equal(need, whole(secret)) {
		t.Fatalf("alice's need for what only bob holds: %v", need)
	}
	_, need = blockCreate(t, e, alice, "b_probe002", root, "p2.bin", shared)
	if !slices.Equal(need, whole(shared)) {
		t.Fatalf("alice's need for bob's file before any share: %v", need)
	}
	// A mount that is not alice's cannot be named.
	bad := p1.in
	bad.ID, bad.Sources = "b_probe003", []string{"share:999999"}
	if _, _, err := e.svc.StartBlockSession(e.ctx, alice, bad); !is(err, files.ErrNotFound) {
		t.Fatalf("a source that is not the person's: %v", err)
	}

	// Bob shares /Shared. Unnamed, the share supplies nothing; named, it
	// supplies its own files and never the rest of bob's storage.
	sid := share(t, e, bob, alice, "/Shared", files.PermRead)
	_, need = blockCreate(t, e, alice, "b_probe004", root, "p4.bin", shared)
	if !slices.Equal(need, whole(shared)) {
		t.Fatalf("an unnamed share supplied chunks: need %v", need)
	}
	p5, need := blockCreate(t, e, alice, "b_probe005", root, "p5.bin", shared, sid)
	if len(need) != 0 {
		t.Fatalf("a named share's file: need %v", need)
	}
	_, need = blockCreate(t, e, alice, "b_probe006", root, "p6.bin", secret, sid)
	if !slices.Equal(need, whole(secret)) {
		t.Fatalf("the owner's files outside the share supplied chunks: need %v", need)
	}
	// Probing: a file half bob's secret, half noise. Every chunk of the
	// secret is asked for, exactly as if bob did not hold it.
	probe := append(bytes.Clone(secret[:10*mib]), blockData(10*mib, 12)...)
	_, need = blockCreate(t, e, alice, "b_probe007", root, "p7.bin", probe, sid)
	if !slices.Equal(need, whole(probe)) {
		t.Fatalf("a probe for part of the owner's other file: need %v", need)
	}
	// The time of the answer, with and without the other holding it: said
	// in the log, not asserted (a test does not lean on timing).
	timeOf := func(id string, body []byte) time.Duration {
		in := files.BlockStart{ID: id, Target: files.Target{Parent: root, Name: id}, Manifest: cutOf(t, body), MTime: blkTime, IfNoneMatch: true}
		at := time.Now()
		if _, _, err := e.svc.StartBlockSession(e.ctx, alice, in); err != nil {
			t.Fatal(err)
		}
		return time.Since(at)
	}
	t.Logf("B-probe: a start for content the other account holds %v, for content nobody holds %v",
		timeOf("b_probe_t1", secret), timeOf("b_probe_t2", blockData(20*mib, 13)))

	// A share alice may only add to (a drop folder): what lies in it is
	// not hers to read, so it supplies nothing when named. (As a target
	// it cannot be named at all: an id is answered only where the person
	// may read.)
	if _, err := e.svc.Mkdir(e.ctx, bob, "/Drop"); err != nil {
		t.Fatal(err)
	}
	dropped := blockData(20*mib, 18)
	writeBig(t, e, bob, "/Drop/d.bin", dropped)
	did := share(t, e, bob, alice, "/Drop", files.PermCreate)
	_, need = blockCreate(t, e, alice, "b_probe_d1", root, "d1.bin", dropped, did)
	if !slices.Equal(need, whole(dropped)) {
		t.Fatalf("a share without the right to read supplied chunks: need %v", need)
	}

	// The oracle a share must not be: alice may write into /Both. She
	// puts there, whole, a file whose bytes bob also holds outside the
	// share (secret.bin, cut long ago). Nothing may tell her so: her file
	// has no manifest until it is cut itself, and its chunks are not
	// "found" before that, exactly as for bytes nobody else holds.
	if _, err := e.svc.Mkdir(e.ctx, bob, "/Both"); err != nil {
		t.Fatal(err)
	}
	bid := share(t, e, bob, alice, "/Both", files.PermRead|files.PermCreate|files.PermUpdate)
	for name, content := range map[string][]byte{"known.bin": secret, "fresh.bin": blockData(20*mib, 19)} {
		n, _, err := e.svc.Write(e.ctx, alice, "/Both/"+name, bytes.NewReader(content), int64(len(content)), files.WriteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if fm, err := e.svc.ManifestOf(e.ctx, alice, n.ID, n.ETag); err != nil || !fm.Computing {
			t.Fatalf("%s, just written whole into a share: computing %v, %v (a manifest at once would say the owner holds these bytes elsewhere)", name, fm.Computing, err)
		}
		in := files.BlockStart{ID: "b_oracle_" + name[:5], Target: files.Target{Parent: root, Name: "o-" + name}, Manifest: cutOf(t, content),
			Sources: []string{bid}, MTime: blkTime, IfNoneMatch: true}
		se, _, err := e.svc.StartBlockSession(e.ctx, alice, in)
		if err != nil || !slices.Equal(se.Need, whole(content)) {
			t.Fatalf("%s: need %v, %v (chunks of a file not cut itself were found through another's manifest)", name, se.Need, err)
		}
		// Cut itself, it has its manifest and supplies its chunks.
		if err := e.svc.CutFile(e.ctx, n.ID, 0); err != nil {
			t.Fatal(err)
		}
		if fm, err := e.svc.ManifestOf(e.ctx, alice, n.ID, n.ETag); err != nil || fm.Computing {
			t.Fatalf("%s after its own cut: %v %v", name, fm.Computing, err)
		}
		if se, err := e.svc.BlockSessionStatus(e.ctx, alice, in.ID); err != nil || len(se.Need) != 0 {
			t.Fatalf("%s after its own cut: need %v, %v", name, se.Need, err)
		}
	}

	// The finish reads the share's file: alice sends nothing.
	p5.mustFinish(t)
	if !bytes.Equal(readAll(t, e, alice, "/p5.bin"), shared) {
		t.Fatal("the file built from a share's ranges is not the body")
	}
	// The share withdrawn: its file supplies nothing any more.
	if _, err := e.pool.Exec(e.ctx, "DELETE FROM shares WHERE owner_id = $1", bob.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	other := blockData(20*mib, 14)
	writeBig(t, e, bob, "/Shared/later.bin", other)
	p8, _ := blockCreate(t, e, alice, "b_probe008", root, "p8.bin", other)
	if got := p8.need(t); !slices.Equal(got, whole(other)) {
		t.Fatalf("after the share was withdrawn: need %v", got)
	}

	// Alice's own: the trash and versions never supply (R20's rule), nor
	// do other sessions' chunks.
	mine := blockData(20*mib, 15)
	n := writeBig(t, e, alice, "/mine.bin", mine)
	_, need = blockCreate(t, e, alice, "b_probe009", root, "p9.bin", mine)
	if len(need) != 0 {
		t.Fatalf("alice's own current file: need %v", need)
	}
	newer := blockData(20*mib, 16)
	if _, _, err := e.svc.Write(e.ctx, alice, "/mine.bin", bytes.NewReader(newer), int64(len(newer)), files.WriteOptions{IfMatch: n.ETag}); err != nil {
		t.Fatal(err)
	}
	_, need = blockCreate(t, e, alice, "b_probe010", root, "p10.bin", mine)
	if !slices.Equal(need, whole(mine)) {
		t.Fatalf("a version supplied chunks: need %v", need)
	}
	writeBig(t, e, alice, "/gone.bin", mine)
	if err := e.svc.Delete(e.ctx, alice, "/gone.bin", nil); err != nil {
		t.Fatal(err)
	}
	_, need = blockCreate(t, e, alice, "b_probe011", root, "p11.bin", mine)
	if !slices.Equal(need, whole(mine)) {
		t.Fatalf("the trash supplied chunks: need %v", need)
	}
	s1, need := blockCreate(t, e, alice, "b_probe012", root, "p12.bin", blockData(20*mib, 17))
	s1.put(t, need...)
	_, need2 := blockCreate(t, e, alice, "b_probe013", root, "p13.bin", s1.body)
	if !slices.Equal(need2, need) {
		t.Fatalf("another session's chunks supplied: need %v", need2)
	}
}

// TestBlockAreas: which files an area holds (21.6), at the edges. A mount
// of the person's nested in a share is that mount's, and without the
// right to read supplies nothing through the outer share either; a share
// of one file is an area of that file; a writable share is the area of a
// target inside it without being named; and an area is decided where its
// root is when the lookup's statement runs: a folder that takes a moved
// share's old name is never searched as the share (R30).
func TestBlockAreas(t *testing.T) {
	e := newEnv(t, nil)
	alice, bob := e.user("alice"), e.user("bob")
	root := homeRoot(t, e, alice)
	whole := func(body []byte) []int { return all(len(cutOf(t, body).Sizes)) }
	for _, d := range []string{"/Shared", "/Shared/Inner", "/Private", "/Both"} {
		if _, err := e.svc.Mkdir(e.ctx, bob, d); err != nil {
			t.Fatal(err)
		}
	}
	outer, inner, single, private, both := blockData(10*mib, 30), blockData(10*mib, 31), blockData(10*mib, 32), blockData(10*mib, 33), blockData(10*mib, 34)
	writeBig(t, e, bob, "/Shared/outer.bin", outer)
	writeBig(t, e, bob, "/Shared/Inner/inner.bin", inner)
	writeBig(t, e, bob, "/single.bin", single)
	writeBig(t, e, bob, "/Private/private.bin", private)
	writeBig(t, e, bob, "/Both/both.bin", both)
	sid := share(t, e, bob, alice, "/Shared", files.PermRead)
	iid := share(t, e, bob, alice, "/Shared/Inner", files.PermCreate) // nested, and not to be read
	fid := share(t, e, bob, alice, "/single.bin", files.PermRead)
	share(t, e, bob, alice, "/Both", files.PermRead|files.PermCreate|files.PermUpdate)
	n := 0
	need := func(body []byte, parent int64, sources ...string) []int {
		t.Helper()
		n++
		_, need := blockCreate(t, e, alice, fmt.Sprintf("b_area_%04d", n), parent, fmt.Sprintf("a%d.bin", n), body, sources...)
		return need
	}
	if got := need(outer, root, sid); len(got) != 0 {
		t.Fatalf("the share's own file: need %v", got)
	}
	if got := need(inner, root, sid); !slices.Equal(got, whole(inner)) {
		t.Fatalf("a nested mount's file was found through the outer share: need %v", got)
	}
	if got := need(inner, root, sid, iid); !slices.Equal(got, whole(inner)) {
		t.Fatalf("a nested mount without the right to read supplied chunks: need %v", got)
	}
	if got := need(single, root, fid); len(got) != 0 {
		t.Fatalf("a share of one file: need %v", got)
	}
	if got := need(private, root, sid, fid); !slices.Equal(got, whole(private)) {
		t.Fatalf("the owner's other files: need %v", got)
	}
	// A target inside a writable share: the share is its mount, unnamed.
	bothDir, err := e.svc.Stat(e.ctx, alice, "/Both")
	if err != nil {
		t.Fatal(err)
	}
	if got := need(both, bothDir.ID); len(got) != 0 {
		t.Fatalf("a target in a share, content the share holds: need %v", got)
	}
	if got := need(private, bothDir.ID); !slices.Equal(got, whole(private)) {
		t.Fatalf("a target in a share, content the owner holds elsewhere: need %v", got)
	}

	// The share's root moves between the read of the mounts and the
	// lookup, and the private folder takes its name. The lookup is for
	// the private file's content: it must find nothing.
	b, got := blockCreate(t, e, alice, "b_area_move", root, "moved.bin", private, sid)
	if !slices.Equal(got, whole(private)) {
		t.Fatalf("need %v", got)
	}
	var once sync.Once
	e.svc.SetCrashHook(func(p string) {
		if p != "blocks:areas" {
			return
		}
		once.Do(func() {
			if _, _, err := e.svc.Move(e.ctx, bob, "/Shared", "/Elsewhere", false, nil); err != nil {
				t.Error(err)
			}
			if _, _, err := e.svc.Move(e.ctx, bob, "/Private", "/Shared", false, nil); err != nil {
				t.Error(err)
			}
		})
	})
	got = b.need(t)
	e.svc.SetCrashHook(nil)
	if !slices.Equal(got, whole(private)) {
		t.Fatalf("a folder that took the moved share's name was searched as the share: need %v", got)
	}
	// Asked again, the share is where it is now: its own file is found
	// there, the private one still is not.
	e.svc.Invalidate()
	if got := b.need(t); !slices.Equal(got, whole(private)) {
		t.Fatalf("after the move: need %v", got)
	}
	if got := need(outer, root, sid); len(got) != 0 {
		t.Fatalf("the moved share's own file: need %v", got)
	}
}

// TestBL3 (and B-stale): a chunk is read from a source only if its bytes,
// hashed at that moment, are the manifest's. Index rows left pointing at
// the wrong bytes, and a file changed behind Hearth's back with its hash
// still recorded, cost a refusal naming the chunks, never a wrong byte.
func TestBL3(t *testing.T) {
	for _, how := range []string{"index", "bytes"} {
		t.Run(how, func(t *testing.T) {
			e := newEnv(t, nil)
			dan := e.user("dan")
			body := blockData(24*mib, 20)
			src := writeBig(t, e, dan, "/src.bin", body)
			b, need := blockCreate(t, e, dan, "b_stale001", homeRoot(t, e, dan), "copy.bin", body)
			if len(need) != 0 {
				t.Fatalf("need %v", need)
			}
			switch how {
			case "index":
				// Every index row now names bytes one further on.
				if _, err := e.pool.Exec(e.ctx, "UPDATE sync_manifest_chunks SET off = off + 1 WHERE off > 0"); err != nil {
					t.Fatal(err)
				}
			case "bytes":
				// The file's bytes changed on disk, same length and time:
				// its row still says the old hash.
				p := filepath.Join(e.root, "users", fmt.Sprint(dan.ID), "files", "src.bin")
				st, _ := os.Stat(p)
				raw, _ := os.ReadFile(p)
				for i := 6 * mib; i < 18*mib; i++ {
					raw[i] ^= 0x55
				}
				if err := os.WriteFile(p, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				_ = os.Chtimes(p, st.ModTime(), st.ModTime())
			}
			_, err := b.finish()
			missing := needErr(t, err)
			if len(missing) == 0 {
				t.Fatal("blocks_missing names nothing")
			}
			if _, err := e.svc.Stat(e.ctx, dan, "/copy.bin"); !is(err, files.ErrNotFound) {
				t.Fatalf("a file appeared from a refused build: %v", err)
			}
			// The stale manifest is gone (removed when found): the status
			// asks for every chunk, the client sends them, and the file
			// is the manifest's.
			var left int
			if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM sync_manifests WHERE content_hash = $1", sum(body)).Scan(&left); err != nil || left != 0 {
				t.Fatalf("the stale manifest stayed: %d %v", left, err)
			}
			need = b.need(t)
			if !slices.Equal(need, all(len(b.in.Manifest.Sizes))) {
				t.Fatalf("need after the stale index was found: %v", need)
			}
			b.put(t, need...)
			b.mustFinish(t)
			if !bytes.Equal(readAll(t, e, dan, "/copy.bin"), body) {
				t.Fatal("the file is not the manifest's bytes")
			}
			_ = src
		})
	}
}

// TestBL4: a block upload's commit is section 8's commit: it is made by
// the same write path, gate and record as section 10's finish, whose own
// tests (A1 to A6, C1 to C3, E1 to E6 of 18.1 to 18.5) hold that path.
// What is shown again here, with block uploads in place of whole ones:
// the condition is held to the write (A3: of several replacing on one
// etag, one wins; A2: of two creating one name, one wins), the hash is
// stored and the etag renewed (C2), a finish is repeatable and a finish
// asked many times at once makes one file (E4), a write that changes
// nothing changes nothing, and the quota counts the file's size whether
// or not its bytes travelled. Not repeated for blocks: A4 (a write racing
// a move), A6 (a reader during replaces), C1, C3 and E1.
func TestBL4(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	root := homeRoot(t, e, dan)
	body := blockData(16*mib, 30)
	base := writeBig(t, e, dan, "/f.bin", body)

	// 18.1: five sessions replace on the same etag; one wins, four are
	// refused 412 and stay open.
	const k = 5
	bs := make([]*blk, k)
	for i := range bs {
		var need []int
		bs[i], need = blockReplace(t, e, dan, fmt.Sprintf("b_cond_%04d", i), base.ID, base.ETag, edited(body, 4*mib, mib, uint64(40+i)))
		bs[i].put(t, need...)
	}
	errs := make([]error, k)
	var wg sync.WaitGroup
	for i := range bs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = bs[i].finish()
		}()
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won < 0:
			won = i
		case err == nil:
			t.Fatalf("two of %d writers with one condition passed", k)
		case !is(err, files.ErrPrecondition):
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	if won < 0 {
		t.Fatal("no writer passed")
	}
	if !bytes.Equal(readAll(t, e, dan, "/f.bin"), bs[won].body) || versionsOf(t, e, dan, "/f.bin") != 1 {
		t.Fatal("the file is not the winner's, or more than one version was kept")
	}
	// 18.2, 18.3: the hash is the content's, the etag new.
	now, _ := e.svc.Stat(e.ctx, dan, "/f.bin")
	row, _ := e.q.GetEntryByID(e.ctx, now.ID)
	if !bytes.Equal(row.ContentHash, sum(bs[won].body)) || now.ETag == base.ETag {
		t.Fatal("hash or etag not renewed with the content")
	}
	// A loser's session is open; its condition names a version that is
	// gone, so it is refused again, and a start on the stale etag too.
	loser := bs[(won+1)%k]
	if _, err := loser.finish(); !is(err, files.ErrPrecondition) {
		t.Fatalf("the loser asked again: %v", err)
	}
	if _, _, err := e.svc.StartBlockSession(e.ctx, dan, files.BlockStart{ID: "b_cond_late", Target: files.Target{File: base.ID},
		Manifest: cutOf(t, body), MTime: blkTime, IfMatch: base.ETag}); !is(err, files.ErrPrecondition) {
		t.Fatalf("a start on a stale etag: %v", err)
	}

	// 18.5 (E4): one session finished five times at once: one file, one
	// number, five equal answers.
	c, need := blockCreate(t, e, dan, "b_cond_once", root, "once.bin", blockData(12*mib, 50))
	c.put(t, need...)
	head := headOf(t, e, dan)
	answers := make([]files.SessionFinish, k)
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				f, err := c.finish()
				if err != nil {
					t.Errorf("finish %d: %v", i, err)
					return
				}
				if !f.Pending {
					answers[i] = f
					return
				}
			}
		}()
	}
	wg.Wait()
	for _, a := range answers {
		if a.Done.Row.Etag != answers[0].Done.Row.Etag || a.Done.Row.ID != answers[0].Done.Row.ID || !a.Done.Created {
			t.Fatalf("finishes answered differently: %+v", a.Done.Row)
		}
	}
	if got := headOf(t, e, dan); got != head+1 {
		t.Fatalf("one file took %d numbers", got-head)
	}
	// A2: two sessions create one name at once; one makes it, the other
	// is told it exists.
	twin := blockData(10*mib, 52)
	var made, taken int
	two := make([]error, 2)
	for i := range two {
		x, need := blockCreate(t, e, dan, fmt.Sprintf("b_cond_twin%d", i), root, "twin.bin", twin)
		x.put(t, need...)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, two[i] = x.finish()
		}()
	}
	wg.Wait()
	for _, err := range two {
		if err == nil {
			made++
		} else if is(err, files.ErrPrecondition) {
			taken++
		}
	}
	if made != 1 || taken != 1 {
		t.Fatalf("two creates of one name: %v", two)
	}

	// A create where the name is taken: refused at the start.
	if _, _, err := e.svc.StartBlockSession(e.ctx, dan, files.BlockStart{ID: "b_cond_taken", Target: files.Target{Parent: root, Name: "once.bin"},
		Manifest: cutOf(t, body), MTime: blkTime, IfNoneMatch: true}); !is(err, files.ErrPrecondition) {
		t.Fatalf("a create over a taken name: %v", err)
	}

	// A replace with the same bytes, time and bit changes nothing: no
	// version, no number, the same etag (9.2).
	cur, _ := e.svc.Stat(e.ctx, dan, "/once.bin")
	same := &blk{e: e, u: dan, body: c.body, in: files.BlockStart{ID: "b_cond_same", Target: files.Target{File: cur.ID}, Manifest: c.in.Manifest,
		MTime: blkTime, IfMatch: cur.ETag}}
	if _, _, err := e.svc.StartBlockSession(e.ctx, dan, same.in); err != nil {
		t.Fatal(err)
	}
	head = headOf(t, e, dan)
	f := same.mustFinish(t)
	if f.Done.Row.Etag != cur.ETag || headOf(t, e, dan) != head || versionsOf(t, e, dan, "/once.bin") != 0 {
		t.Fatal("a block upload of the same content changed something")
	}

	// The quota is charged by the file's size though no chunk travels
	// (21.6): refused at the start and, when the quota shrinks after it,
	// at the finish.
	big := blockData(16*mib, 51)
	writeBig(t, e, dan, "/q.bin", big)
	setQuota(t, e, dan, 80*mib)
	q, need := blockCreate(t, e, dan, "b_cond_quot", root, "q2.bin", big)
	if len(need) != 0 {
		t.Fatalf("need %v", need)
	}
	setQuota(t, e, dan, 60*mib)
	if _, err := q.finish(); !is(err, files.ErrQuota) {
		t.Fatalf("a finish past the quota with no chunk sent: %v", err)
	}
	if _, _, err := e.svc.StartBlockSession(e.ctx, dan, files.BlockStart{ID: "b_cond_quo2", Target: files.Target{Parent: root, Name: "q3.bin"},
		Manifest: q.in.Manifest, MTime: blkTime, IfNoneMatch: true}); !is(err, files.ErrQuota) {
		t.Fatalf("a start past the quota: %v", err)
	}
	setQuota(t, e, dan, 0)
	q.mustFinish(t) // open after the refusal, and judged afresh
}

// setQuota sets a person's quota in bytes (0: none).
func setQuota(t *testing.T, e *env, u files.User, bytes int64) {
	t.Helper()
	var q *int64
	if bytes > 0 {
		q = &bytes
	}
	if _, err := e.pool.Exec(e.ctx, "UPDATE users SET quota_bytes = $2 WHERE id = $1", u.ID, q); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
}

// TestBL5: removing a session removes only that session's chunks. An
// abort, and an expiry, of one session leave another's chunks (the same
// bytes among them) where they are, and that other finishes from them.
func TestBL5(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	root := homeRoot(t, e, dan)
	body := blockData(20*mib, 60)
	a, need := blockCreate(t, e, dan, "b_bl5_0001", root, "a.bin", body)
	a.put(t, need...)
	b, need := blockCreate(t, e, dan, "b_bl5_0002", root, "b.bin", body) // the same chunks, its own copies
	b.put(t, need...)
	now := time.Now()
	e.svc.SetSessionTiming(30*time.Second, 50*time.Second, func() time.Time { return now })
	c, need := blockCreate(t, e, dan, "b_bl5_0003", root, "c.bin", body)
	c.put(t, need...)
	n := len(need)
	if stagedCount(t, e) != 3*n {
		t.Fatalf("%d staged for three sessions of %d chunks", stagedCount(t, e), n)
	}
	if err := e.svc.AbortBlockSession(e.ctx, dan, a.in.ID); err != nil {
		t.Fatal(err)
	}
	if stagedCount(t, e) != 2*n {
		t.Fatalf("after the abort: %d staged", stagedCount(t, e))
	}
	if _, err := e.svc.BlockSessionStatus(e.ctx, dan, a.in.ID); !is(err, files.ErrUploadGone) {
		t.Fatalf("the aborted session: %v", err)
	}
	// b is kept alive; c expires.
	now = now.Add(23 * time.Hour)
	if got := b.need(t); len(got) != 0 {
		t.Fatalf("b's need: %v", got)
	}
	b.put(t, 0) // activity
	now = now.Add(2 * time.Hour)
	if gone, err := e.svc.ExpireSessions(e.ctx); err != nil || gone != 1 {
		t.Fatalf("expired %d, %v", gone, err)
	}
	if stagedCount(t, e) != n {
		t.Fatalf("after the expiry: %d staged", stagedCount(t, e))
	}
	var plans int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM sync_upload_plans").Scan(&plans); err != nil || plans != 1 {
		t.Fatalf("plans left: %d %v", plans, err)
	}
	b.mustFinish(t)
	if !bytes.Equal(readAll(t, e, dan, "/b.bin"), body) || stagedCount(t, e) != 0 {
		t.Fatal("the surviving session's file, or its chunks left behind")
	}
}

// TestBL6: a manifest the server gives out reproduces from the file's
// bytes with the chunker (internal/blocks, which its own tests hold to
// the reference cdc1.py's files), however the file arrived: by blocks,
// whole, or by blocks with a manifest that is valid but not cdc1's cuts
// (which is used for the transfer and never kept).
func TestBL6(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	root := homeRoot(t, e, dan)
	body := blockData(22*mib+5, 70)
	b, need := blockCreate(t, e, dan, "b_bl6_0001", root, "blocks.bin", body)
	b.put(t, need...)
	b.mustFinish(t)
	if !sameManifest(manifestOf(t, e, dan, "/blocks.bin"), cutOf(t, body)) {
		t.Fatal("the manifest of a file sent by blocks is not the chunker's own cut of its bytes")
	}

	// Whole: no manifest until it is cut; asking queues the cut.
	whole := blockData(18*mib, 71)
	var queued []int64
	e.svc.SetCutJobs(func(_ context.Context, ids []int64, waiting bool) error {
		if !waiting {
			t.Error("a manifest someone asked for was queued behind the backlog")
		}
		queued = append(queued, ids...)
		return nil
	})
	n, _, err := e.svc.Write(e.ctx, dan, "/whole.bin", bytes.NewReader(whole), int64(len(whole)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fm, err := e.svc.ManifestOf(e.ctx, dan, n.ID, n.ETag)
	if err != nil || !fm.Computing || !slices.Equal(queued, []int64{n.ID}) {
		t.Fatalf("a file not cut yet: %+v %v, queued %v", fm.Computing, err, queued)
	}
	if err := e.svc.CutFile(e.ctx, n.ID, 0); err != nil {
		t.Fatal(err)
	}
	if !sameManifest(manifestOf(t, e, dan, "/whole.bin"), cutOf(t, whole)) {
		t.Fatal("the manifest of a file that arrived whole is not the chunker's own cut of its bytes")
	}

	// A manifest of other cuts: every rule of 21.4 kept, the chunks right,
	// the cuts not cdc1's. The upload works; the manifest given out is
	// the server's own all the same.
	odd := blockData(20*mib, 72)
	var m blocks.Manifest
	m.Size, m.Hash = int64(len(odd)), [32]byte(sum(odd))
	for at := 0; at < len(odd); at += 3 * mib {
		c := odd[at:min(at+3*mib, len(odd))]
		m.Hashes, m.Sizes = append(m.Hashes, [32]byte(sum(c))), append(m.Sizes, uint32(len(c)))
	}
	o := &blk{e: e, u: dan, body: odd, in: files.BlockStart{ID: "b_bl6_0002", Target: files.Target{Parent: root, Name: "odd.bin"}, Manifest: m,
		MTime: blkTime, IfNoneMatch: true}}
	se, _, err := e.svc.StartBlockSession(e.ctx, dan, o.in)
	if err != nil {
		t.Fatal(err)
	}
	o.put(t, se.Need...)
	of := o.mustFinish(t)
	if fm, err := e.svc.ManifestOf(e.ctx, dan, of.Done.Row.ID, of.Done.Row.Etag); err != nil || !fm.Computing {
		t.Fatalf("a client's own cuts were kept as the file's manifest: %+v %v", fm.Computing, err)
	}
	if err := e.svc.CutFile(e.ctx, of.Done.Row.ID, 0); err != nil {
		t.Fatal(err)
	}
	if got := manifestOf(t, e, dan, "/odd.bin"); !sameManifest(got, cutOf(t, odd)) || sameManifest(got, m) {
		t.Fatal("the manifest given out is not the chunker's own cut of the bytes")
	}
}

// TestBlockManifest: the manifest request's refusals (21.8), the backlog's
// walk, a file whose bytes are not its recorded hash, and the sweep.
func TestBlockManifest(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	var queued []int64
	e.svc.SetCutJobs(func(_ context.Context, ids []int64, _ bool) error {
		queued = append(queued, ids...)
		return nil
	})
	small := e.write(dan, "/small.txt", "small")
	if _, err := e.svc.ManifestOf(e.ctx, dan, small.ID, small.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "small" {
		t.Fatalf("a small file: %v", err)
	}
	dir, _ := e.svc.Mkdir(e.ctx, dan, "/Dir")
	if _, err := e.svc.ManifestOf(e.ctx, dan, dir.ID, dir.ETag); !is(err, files.ErrIsDir) {
		t.Fatalf("a folder: %v", err)
	}
	if _, err := e.svc.ManifestOf(e.ctx, dan, 987654321, "x"); !is(err, files.ErrNotFound) {
		t.Fatalf("no such file: %v", err)
	}
	a, b := blockData(9*mib, 80), blockData(9*mib, 81)
	na, _, _ := e.svc.Write(e.ctx, dan, "/a.bin", bytes.NewReader(a), int64(len(a)), files.WriteOptions{})
	nb, _, _ := e.svc.Write(e.ctx, dan, "/Dir/b.bin", bytes.NewReader(b), int64(len(b)), files.WriteOptions{})
	if _, err := e.svc.ManifestOf(e.ctx, dan, na.ID, "stale"); !is(err, files.ErrPrecondition) {
		t.Fatalf("another etag: %v", err)
	}
	// The backlog's walk finds both, and nothing small.
	if n, err := e.svc.QueueUncut(e.ctx); err != nil || n != 2 || !slices.Equal(queued, []int64{na.ID, nb.ID}) {
		t.Fatalf("the walk queued %d: %v %v", n, queued, err)
	}
	if err := e.svc.CutFile(e.ctx, na.ID, 0); err != nil {
		t.Fatal(err)
	}
	queued = nil
	if n, err := e.svc.QueueUncut(e.ctx); err != nil || n != 1 || !slices.Equal(queued, []int64{nb.ID}) {
		t.Fatalf("the walk after one was cut: %v %v", queued, err)
	}
	// b's bytes change on disk under its recorded hash: cut, they are not
	// the hash's; no manifest is kept and the file is "hash unknown" to
	// block transfer, not read again at every request.
	p := filepath.Join(e.root, "users", fmt.Sprint(dan.ID), "files", "Dir", "b.bin")
	st, _ := os.Stat(p)
	raw, _ := os.ReadFile(p)
	raw[100] ^= 1
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(p, st.ModTime(), st.ModTime())
	if err := e.svc.CutFile(e.ctx, nb.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ManifestOf(e.ctx, dan, nb.ID, nb.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "hash_unknown" {
		t.Fatalf("a file whose bytes are not its hash: %v", err)
	}
	queued = nil
	if n, _ := e.svc.QueueUncut(e.ctx); n != 0 {
		t.Fatalf("the walk queued a file known not to be its hash: %v", queued)
	}
	// That is kept in the database, not in this process: another
	// instance answers the same without reading the file.
	other := files.New(files.Deps{Pool: e.pool, Primary: e.svc.Primary(), Log: slog.Default(), Locks: e.svc.Locks()})
	if _, err := other.ManifestOf(e.ctx, dan, nb.ID, nb.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "hash_unknown" {
		t.Fatalf("another instance, of a file whose bytes are not its hash: %v", err)
	}
	// A content that cuts into more chunks than a manifest may hold is
	// remembered too, and travels whole (`large`).
	c := blockData(12*mib, 82)
	nc, _, _ := e.svc.Write(e.ctx, dan, "/c.bin", bytes.NewReader(c), int64(len(c)), files.WriteOptions{})
	e.svc.SetManifestChunksMax(2)
	if err := e.svc.CutFile(e.ctx, nc.ID, 0); err != nil {
		t.Fatal(err)
	}
	e.svc.SetManifestChunksMax(blocks.ChunksMax)
	if _, err := e.svc.ManifestOf(e.ctx, dan, nc.ID, nc.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "large" {
		t.Fatalf("a file with more chunks than a manifest may hold: %v", err)
	}
	if err := e.svc.CutFile(e.ctx, nc.ID, 0); err != nil { // not cut again
		t.Fatal(err)
	}
	if _, need := blockCreate(t, e, dan, "b_large_src", homeRoot(t, e, dan), "c2.bin", c); len(need) != len(cutOf(t, c).Sizes) {
		t.Fatalf("a file without a manifest supplied chunks: need %v", need)
	}
	// A hash that is not known: no manifest.
	if _, err := e.pool.Exec(e.ctx, "UPDATE fs_entries SET content_hash = NULL WHERE id = $1", na.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ManifestOf(e.ctx, dan, na.ID, na.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "hash_unknown" {
		t.Fatalf("a file without a hash: %v", err)
	}
	// Its manifest is now of a content the file no longer has: swept,
	// with its rows; what the other two files' cuts found stays.
	if n, err := e.svc.SweepManifests(e.ctx); err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	var manifests, rows int
	if err := e.pool.QueryRow(e.ctx, "SELECT (SELECT count(*) FROM sync_manifests), (SELECT count(*) FROM sync_manifest_chunks)").Scan(&manifests, &rows); err != nil || manifests != 2 || rows != 0 {
		t.Fatalf("after the sweep: %d manifests, %d index rows, %v", manifests, rows, err)
	}
}

// TestBlockLateCut: a cut that ends after its file changed again keeps
// nothing and takes nothing away: the manifest the newer content already
// has (kept by the block upload that wrote it) stays.
func TestBlockLateCut(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	old := blockData(10*mib, 85)
	n, _, err := e.svc.Write(e.ctx, dan, "/f.bin", bytes.NewReader(old), int64(len(old)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	newer := blockData(10*mib, 86)
	var once sync.Once
	e.svc.SetCrashHook(func(p string) {
		if p != "blocks:cut" {
			return
		}
		// The old content is read and cut; before its manifest is kept,
		// the file is replaced by blocks, which keeps the new one's.
		once.Do(func() {
			b, need := blockReplace(t, e, dan, "b_latecut01", n.ID, n.ETag, newer)
			b.put(t, need...)
			b.mustFinish(t)
		})
	})
	if err := e.svc.CutFile(e.ctx, n.ID, 0); err != nil {
		t.Fatal(err)
	}
	e.svc.SetCrashHook(nil)
	if got := manifestOf(t, e, dan, "/f.bin"); !sameManifest(got, cutOf(t, newer)) {
		t.Fatal("the newer content's manifest is not the file's")
	}
	var rows int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM sync_manifests WHERE file_id = $1", n.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("manifests of the file: %d %v", rows, err)
	}
}

// TestUncutIndexIsMinFile: the partial index and the query of the
// backlog's walk carry blocks.MinFile as a literal (a parameter would not
// let the planner use the index); this holds the three together.
func TestUncutIndexIsMinFile(t *testing.T) {
	for _, f := range []string{"../db/migrations/00064_sync_blocks.sql", "../db/queries/syncblocks.sql"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte(fmt.Sprintf("size >= %d", blocks.MinFile))) {
			t.Errorf("%s does not name blocks.MinFile (%d)", f, blocks.MinFile)
		}
	}
}

// TestBlockHashMismatch: every chunk right and the whole not the
// manifest's hash: 422, the session open, and known at once the next time
// (the manifest is wrong; 21.7).
func TestBlockHashMismatch(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := blockData(18*mib, 90)
	m := cutOf(t, body)
	m.Hash[0] ^= 1
	b := &blk{e: e, u: dan, body: body, in: files.BlockStart{ID: "b_wrong001", Target: files.Target{Parent: homeRoot(t, e, dan), Name: "w.bin"}, Manifest: m,
		MTime: blkTime, IfNoneMatch: true}}
	se, _, err := e.svc.StartBlockSession(e.ctx, dan, b.in)
	if err != nil {
		t.Fatal(err)
	}
	b.put(t, se.Need...)
	if _, err := b.finish(); !is(err, files.ErrHashMismatch) {
		t.Fatalf("the finish: %v", err)
	}
	// Known at once the next time, without building again: with a chunk's
	// bytes gone, a build would ask for that chunk; the remembered outcome
	// answers hash_mismatch all the same.
	var staged string
	if err := e.pool.QueryRow(e.ctx, "SELECT staged FROM sync_upload_chunks ORDER BY n LIMIT 1").Scan(&staged); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.root, storage.StagingDir, filepath.Base(staged))); err != nil {
		t.Fatal(err)
	}
	if _, err := b.finish(); !is(err, files.ErrHashMismatch) {
		t.Fatalf("the finish asked again: %v", err)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/w.bin"); !is(err, files.ErrNotFound) {
		t.Fatalf("a file of a wrong manifest appeared: %v", err)
	}
	if se, err := e.svc.BlockSessionStatus(e.ctx, dan, b.in.ID); err != nil || se.State != "open" {
		t.Fatalf("the session after hash_mismatch: %+v %v", se, err)
	}
}

// TestBlockManifestRules: what a start refuses (21.4, 21.5).
func TestBlockManifestRules(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	root := homeRoot(t, e, dan)
	body := blockData(18*mib, 91)
	good := cutOf(t, body)
	start := func(m blocks.Manifest, sources ...string) error {
		_, _, err := e.svc.StartBlockSession(e.ctx, dan, files.BlockStart{ID: "b_rules_m1", Target: files.Target{Parent: root, Name: "m.bin"}, Manifest: m,
			Sources: sources, MTime: blkTime, IfNoneMatch: true})
		return err
	}
	bad := map[string]func(m *blocks.Manifest){
		"small":   func(m *blocks.Manifest) { *m = cutOf(t, body[:8*mib]) },
		"total":   func(m *blocks.Manifest) { m.Size++ },
		"lengths": func(m *blocks.Manifest) { m.Hashes = m.Hashes[:len(m.Hashes)-1] },
		"size":    func(m *blocks.Manifest) { m.Sizes[0], m.Sizes[1] = 1, m.Sizes[1]+m.Sizes[0]-1 },
	}
	for reason, change := range bad {
		m := blocks.Manifest{Size: good.Size, Hash: good.Hash, Hashes: slices.Clone(good.Hashes), Sizes: slices.Clone(good.Sizes)}
		change(&m)
		if err := start(m); !is(err, files.ErrManifestInvalid) || reasonOf(err) != reason {
			t.Errorf("%s: %v (%s)", reason, err, reasonOf(err))
		}
	}
	nine := make([]string, blocks.SourcesMax+1)
	for i := range nine {
		nine[i] = "home"
	}
	if err := start(good, nine...); !is(err, files.ErrSessionInvalid) {
		t.Errorf("nine sources: %v", err)
	}
	if err := start(good, "home"); err != nil {
		t.Errorf("the target's own mount named as a source: %v", err)
	}
}

// TestBlockChunkBytesLost: a received chunk whose staged bytes are gone
// (lost behind Hearth's back) is asked for again: the finish names it and
// the status lists it.
func TestBlockChunkBytesLost(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := blockData(18*mib, 92)
	b, need := blockCreate(t, e, dan, "b_lost_001", homeRoot(t, e, dan), "l.bin", body)
	b.put(t, need...)
	var staged string
	if err := e.pool.QueryRow(e.ctx, "SELECT staged FROM sync_upload_chunks WHERE n = 2").Scan(&staged); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.root, storage.StagingDir, filepath.Base(staged))); err != nil {
		t.Fatal(err)
	}
	_, err := b.finish()
	if got := needErr(t, err); !slices.Equal(got, []int{2}) {
		t.Fatalf("the finish names %v", got)
	}
	if got := b.need(t); !slices.Equal(got, []int{2}) {
		t.Fatalf("the status needs %v", got)
	}
	b.put(t, 2)
	b.mustFinish(t)
}

// TestBRace: a source file replaced, trashed or renamed, before the
// finish and in the middle of the build (after its second chunk): the
// finish answers blocks_missing or succeeds, and what is committed is the
// manifest's bytes, never a mixture. A source renamed within reach is
// found again where it is. (The target itself changed under its own
// upload is TestBlockTargetChanged; a source moved out of reach is, to
// the build, a source that is gone, as the trashed one.)
func TestBRace(t *testing.T) {
	type change func(e *env, dan files.User)
	changes := map[string]change{
		"replaced": func(e *env, dan files.User) {
			nb := blockData(24*mib, 101)
			if _, _, err := e.svc.Write(e.ctx, dan, "/src.bin", bytes.NewReader(nb), int64(len(nb)), files.WriteOptions{}); err != nil {
				e.t.Error(err)
			}
		},
		"trashed": func(e *env, dan files.User) {
			if err := e.svc.Delete(e.ctx, dan, "/src.bin", nil); err != nil {
				e.t.Error(err)
			}
		},
		"renamed": func(e *env, dan files.User) { // still in reach: found again where it is
			if _, _, err := e.svc.Move(e.ctx, dan, "/src.bin", "/moved.bin", false, nil); err != nil {
				e.t.Error(err)
			}
		},
	}
	for name, ch := range changes {
		for _, when := range []string{"before the finish", "during the build"} {
			t.Run(name+" "+when, func(t *testing.T) {
				e := newEnv(t, nil)
				dan := e.user("dan")
				body := blockData(24*mib, 100)
				writeBig(t, e, dan, "/src.bin", body)
				want := edited(body, 20*mib, mib, 102)
				b, need := blockCreate(t, e, dan, "b_race_001", homeRoot(t, e, dan), "new.bin", want)
				b.put(t, need...)
				if when == "before the finish" {
					ch(e, dan)
				} else {
					var once sync.Once
					passed := 0
					e.svc.SetCrashHook(func(p string) {
						if p != "blocks:chunk" {
							return
						}
						if passed++; passed == 2 { // two chunks are in: now the source changes
							once.Do(func() { ch(e, dan) })
						}
					})
				}
				_, err := b.finish()
				e.svc.SetCrashHook(nil)
				switch {
				case err == nil:
				case errors.Is(err, files.ErrBlocksMissing):
					if _, serr := e.svc.Stat(e.ctx, dan, "/new.bin"); !is(serr, files.ErrNotFound) {
						t.Fatalf("a refused build left a file: %v", serr)
					}
					miss := needErr(t, err)
					if got := b.need(t); !slices.Equal(got, miss) {
						t.Fatalf("blocks_missing named %v, the status needs %v", miss, got)
					}
					b.put(t, miss...)
					if _, err := b.finish(); err != nil {
						t.Fatalf("the finish after sending what was missing: %v", err)
					}
				default:
					t.Fatalf("finish: %v", err)
				}
				if name == "renamed" && err != nil {
					t.Errorf("a source renamed in reach was not found again: %v", err)
				}
				if !bytes.Equal(readAll(t, e, dan, "/new.bin"), want) {
					t.Fatal("the committed file is not the manifest's bytes")
				}
			})
		}
	}
}

// TestBlockTargetChanged: the file a block upload replaces is itself the
// source of most of its chunks. When another writer replaces it first,
// those chunks are gone, and so is the upload's condition: the finish
// answers the condition (412), not a list of chunks to send for a write
// that cannot pass (21.7), whether or not a build had begun.
func TestBlockTargetChanged(t *testing.T) {
	for _, when := range []string{"before the finish", "during the build"} {
		t.Run(when, func(t *testing.T) {
			e := newEnv(t, nil)
			dan := e.user("dan")
			body := blockData(24*mib, 105)
			n := writeBig(t, e, dan, "/f.bin", body)
			b, need := blockReplace(t, e, dan, "b_target01", n.ID, n.ETag, edited(body, 20*mib, mib, 106))
			b.put(t, need...)
			other := blockData(9*mib, 107)
			replace := func() {
				if _, _, err := e.svc.Write(e.ctx, dan, "/f.bin", bytes.NewReader(other), int64(len(other)), files.WriteOptions{}); err != nil {
					t.Error(err)
				}
			}
			if when == "before the finish" {
				replace()
			} else {
				passed := 0
				e.svc.SetCrashHook(func(p string) {
					if p == "blocks:chunk" {
						if passed++; passed == 2 {
							replace()
						}
					}
				})
			}
			_, err := b.finish()
			e.svc.SetCrashHook(nil)
			if !is(err, files.ErrPrecondition) {
				t.Fatalf("the finish after the target changed: %v", err)
			}
			if !bytes.Equal(readAll(t, e, dan, "/f.bin"), other) {
				t.Fatal("the other writer's content is not what is there")
			}
			if se, err := e.svc.BlockSessionStatus(e.ctx, dan, b.in.ID); err != nil || se.State != "open" {
				t.Fatalf("the session after the refusal: %+v %v", se, err)
			}
		})
	}
}

// TestBDoors: a file written by blocks reads back byte for byte through
// the other doors (the path read WebDAV and the web app use, a ranged
// read, a copy), and a file written through them supplies a block upload.
func TestBDoors(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := blockData(20*mib+3, 110)
	b, need := blockCreate(t, e, dan, "b_doors001", homeRoot(t, e, dan), "d.bin", body)
	b.put(t, need...)
	f := b.mustFinish(t)
	if !bytes.Equal(readAll(t, e, dan, "/d.bin"), body) {
		t.Fatal("the path read is not the body")
	}
	r, _, err := e.svc.ReadEntry(e.ctx, dan, f.Done.Row.ID, f.Done.Row.Etag, 7*mib+1, 3*mib)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(part, body[7*mib+1:10*mib+1]) {
		t.Fatal("a ranged read by id is not the body's range")
	}
	if _, _, err := e.svc.Copy(e.ctx, dan, "/d.bin", "/copy.bin", false, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readAll(t, e, dan, "/copy.bin"), body) {
		t.Fatal("a copy is not the body")
	}
	// The reverse: written whole through the ordinary door, then the
	// source of a block upload that sends only what changed.
	whole := blockData(20*mib, 111)
	n := writeBig(t, e, dan, "/w.bin", whole)
	changed := edited(whole, 3*mib, 100, 112)
	c, need := blockReplace(t, e, dan, "b_doors002", n.ID, n.ETag, changed)
	if len(need) == 0 || len(need) > 2 {
		t.Fatalf("need %v", need)
	}
	c.put(t, need...)
	c.mustFinish(t)
	if !bytes.Equal(readAll(t, e, dan, "/w.bin"), changed) {
		t.Fatal("the file replaced by blocks is not the body")
	}
}

// TestBlockAtRest: into a folder encrypted at rest. Received chunks wait
// sealed, the build reads ranges of the sealed old file through the
// at-rest layer, the new file is sealed at its place, and every hash
// (chunks, whole, manifest) is of the plain bytes.
func TestBlockAtRest(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	dir, err := e.svc.Mkdir(e.ctx, alice, "/Secret")
	if err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Secret", files.CryptRest, nil)
	plain := blockData(20*mib, 120)
	b, need := blockCreate(t, e.env, alice, "b_atrest01", dir.ID, "f.bin", plain)
	b.put(t, need...)
	names, err := os.ReadDir(filepath.Join(e.root, storage.StagingDir))
	if err != nil || len(names) != len(need) {
		t.Fatalf("staged: %d %v", len(names), err)
	}
	for _, n := range names {
		raw, _ := os.ReadFile(filepath.Join(e.root, storage.StagingDir, n.Name()))
		for i := range need {
			if bytes.Contains(raw, b.chunk(i)[:64]) {
				t.Fatal("a received chunk waits in plain text")
			}
		}
	}
	f := b.mustFinish(t)
	if bytes.Contains(e.stored(home(alice, "Secret/f.bin")), plain[:64]) {
		t.Fatal("the file is plain at its place")
	}
	if !bytes.Equal(readAll(t, e.env, alice, "/Secret/f.bin"), plain) {
		t.Fatal("the file does not open to the body")
	}
	if !sameManifest(manifestOf(t, e.env, alice, "/Secret/f.bin"), cutOf(t, plain)) {
		t.Fatal("the manifest is not of the plain bytes")
	}
	changed := edited(plain, 9*mib, mib, 121)
	c, need := blockReplace(t, e.env, alice, "b_atrest02", f.Done.Row.ID, f.Done.Row.Etag, changed)
	if len(need) == 0 || len(need) > 3 {
		t.Fatalf("need %v", need)
	}
	c.put(t, need...)
	c.mustFinish(t)
	if !bytes.Equal(readAll(t, e.env, alice, "/Secret/f.bin"), changed) || bytes.Contains(e.stored(home(alice, "Secret/f.bin")), changed[:64]) {
		t.Fatal("the file rebuilt from sealed ranges is wrong, or plain on disk")
	}
}

// TestBlockUnsupported: a target in an end-to-end folder, or on external
// storage, does not take block uploads and has no manifests (21.5, 21.8,
// 21.10); section 10's sessions still do.
func TestBlockUnsupported(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	dir, err := e.svc.Mkdir(e.ctx, alice, "/Vault")
	if err != nil {
		t.Fatal(err)
	}
	id := newFakeIdentity()
	if _, err := e.ids.Put(e.ctx, alice.ID, e2ee.Identity{Public: id.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false); err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Vault", files.CryptE2EE, id.envelope(dir.ID, 1))
	body := blockData(10*mib, 130)
	in := files.BlockStart{ID: "b_e2ee_001", Target: files.Target{Parent: dir.ID, Name: "0123456789abcdef0123456789abcdef"}, Manifest: cutOf(t, body),
		MTime: blkTime, IfNoneMatch: true}
	if _, _, err := e.svc.StartBlockSession(e.ctx, alice, in); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "e2ee" {
		t.Fatalf("a block upload into an end-to-end folder: %v", err)
	}
	// A sealed file there, of any size, has no manifest and is never cut.
	copy(body, sealedBody("")) // begins as one; the rest does not matter here
	sealed, _, err := e.svc.Write(e.ctx, alice, "/Vault/0123456789abcdef0123456789abcdef", bytes.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ManifestOf(e.ctx, alice, sealed.ID, sealed.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "e2ee" {
		t.Fatalf("a manifest of a file in an end-to-end folder: %v", err)
	}
	if err := e.svc.CutFile(e.ctx, sealed.ID, 0); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.QueueUncut(e.ctx); err != nil || n != 0 {
		t.Fatalf("the walk queued a file of an end-to-end folder: %d %v", n, err)
	}
	var manifests int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM sync_manifests").Scan(&manifests); err != nil || manifests != 0 {
		t.Fatalf("a file of an end-to-end folder was cut: %d %v", manifests, err)
	}
	// The same bytes, plain, beside the folder: never supplied by the
	// sealed file (it has no manifest), so everything is needed.
	_, need := blockCreate(t, e.env, alice, "b_e2ee_002", homeRoot(t, e.env, alice), "plain.bin", body)
	if !slices.Equal(need, all(len(cutOf(t, body).Sizes))) {
		t.Fatalf("a file of an end-to-end folder supplied chunks: need %v", need)
	}
}

// TestBlockExternal: external storage takes no block uploads and has no
// manifests (`storage`); a mount of it named as a source supplies
// nothing.
func TestBlockExternal(t *testing.T) {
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
	ext, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &u.ID, Name: "Far", Kind: "local", Params: []byte(`{}`), GroupIds: []int64{}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	farDir, err := e.svc.Stat(e.ctx, u, "/Far")
	if err != nil {
		t.Fatal(err)
	}
	body := blockData(10*mib, 140)
	in := files.BlockStart{ID: "b_ext_0001", Target: files.Target{Parent: farDir.ID, Name: "big.bin"}, Manifest: cutOf(t, body), MTime: blkTime, IfNoneMatch: true}
	if _, _, err := e.svc.StartBlockSession(e.ctx, u, in); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "storage" {
		t.Fatalf("a block upload to external storage: %v", err)
	}
	n, _, err := e.svc.Write(e.ctx, u, "/Far/big.bin", bytes.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ManifestOf(e.ctx, u, n.ID, n.ETag); !is(err, files.ErrBlocksUnsupported) || reasonOf(err) != "storage" {
		t.Fatalf("a manifest on external storage: %v", err)
	}
	if err := e.svc.CutFile(e.ctx, n.ID, 0); err != nil {
		t.Fatal(err)
	}
	_, need := blockCreate(t, e, u, "b_ext_0002", homeRoot(t, e, u), "home.bin", body, fmt.Sprintf("external:%d", ext.ID))
	if !slices.Equal(need, all(len(cutOf(t, body).Sizes))) {
		t.Fatalf("external storage supplied chunks: need %v", need)
	}
}

// TestBlockBuildLarge measures the server's side of a large file changed
// in the middle and sent again by blocks: cutting the file that arrived
// whole, the start's lookup, and the finish (the build from ranges of the
// old file and the received chunks, the whole hash, the commit), on local
// disk. docs/performance.md records the figures (budget: a 2 GiB build
// under 20 s). It runs only when BLOCKS_BUILD_GIB says how large.
func TestBlockBuildLarge(t *testing.T) {
	gib, _ := strconv.Atoi(os.Getenv("BLOCKS_BUILD_GIB"))
	if gib < 1 {
		t.Skip("BLOCKS_BUILD_GIB not set")
	}
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := blockData(gib<<30, 300)
	at := time.Now()
	n, _, err := e.svc.Write(e.ctx, dan, "/large.bin", bytes.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wrote := time.Since(at)
	at = time.Now()
	if err := e.svc.CutFile(e.ctx, n.ID, 0); err != nil {
		t.Fatal(err)
	}
	cut := time.Since(at)
	copy(body[len(body)/2:], blockData(mib, 301)) // changed in place: one copy in memory
	at = time.Now()
	b, need := blockReplace(t, e, dan, "b_large_001", n.ID, n.ETag, body)
	started := time.Since(at)
	var sent int
	for _, i := range need {
		sent += int(b.in.Manifest.Sizes[i])
	}
	b.put(t, need...)
	e.svc.SetSessionTiming(30*time.Second, 10*time.Minute, nil)
	at = time.Now()
	b.mustFinish(t)
	built := time.Since(at)
	mbs := func(d time.Duration) float64 { return float64(len(body)) / 1e6 / d.Seconds() }
	t.Logf("%d GiB: written whole in %v (%.0f MB/s); cut in %v (%.0f MB/s); the start with its client-side cut and the lookup of %d chunks %v; "+
		"%d of %d chunks sent (%d bytes, %.2f%%); the finish (build, hash, commit) %v (%.0f MB/s)",
		gib, wrote.Round(time.Millisecond), mbs(wrote), cut.Round(time.Millisecond), mbs(cut), len(b.in.Manifest.Sizes), started.Round(time.Millisecond),
		len(need), len(b.in.Manifest.Sizes), sent, 100*float64(sent)/float64(len(body)), built.Round(time.Millisecond), mbs(built))
	if got := manifestOf(t, e, dan, "/large.bin"); !sameManifest(got, b.in.Manifest) {
		t.Fatal("the manifest kept is not the changed file's")
	}
}
