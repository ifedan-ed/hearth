package files_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/atrest"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/e2ee"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/sealstream"
	"hearth/internal/shares"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// cryptEnv is the files service on a primary store wrapped for encryption
// at rest, as internal/app builds it, with the raw disk beside it to look
// at what is really stored.
type cryptEnv struct {
	*env
	raw  storage.Backend
	pool *pgxpool.Pool
	keys *atrest.Keyring
	ids  *e2ee.Identities
}

func newCryptEnv(t *testing.T) *cryptEnv {
	pool := testenv.Postgres(t)
	kv := testenv.Valkey(t)
	root := t.TempDir()
	raw, err := local.New(root)
	if err != nil {
		t.Fatal(err)
	}
	master := make([]byte, 32)
	rand.Read(master)
	keys, err := atrest.NewKeyring(pool, master)
	if err != nil {
		t.Fatal(err)
	}
	primary := atrest.Wrap(raw, keys, files.NewCryptPolicy(pool, keys))
	hub := events.NewHub(kv, slog.Default())
	svc := files.New(files.Deps{Pool: pool, Primary: primary, Keyring: keys, Hub: hub, Log: slog.Default(), Locks: files.NewLocks(kv)})
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, nil)
	return &cryptEnv{env: &env{t: t, svc: svc, ctx: context.Background(), q: store.New(pool), us: us, root: root}, raw: raw, pool: pool, keys: keys,
		ids: e2ee.NewIdentities(pool)}
}

// stored is a file's bytes as they lie on disk.
func (e *cryptEnv) stored(full string) []byte {
	e.t.Helper()
	r, err := e.raw.Read(e.ctx, full, 0, -1)
	if err != nil {
		e.t.Fatalf("raw read %s: %v", full, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return b
}

func home(u files.User, p string) string {
	return "users/" + strconv.FormatInt(u.ID, 10) + "/files/" + strings.TrimPrefix(p, "/")
}

// keyedBy is the key id a stored file is sealed with; "" when plain.
func (e *cryptEnv) keyedBy(full string) string {
	b := e.stored(full)
	h, err := sealstream.ParseHeader(b)
	if err != nil || !h.Keyed {
		return ""
	}
	return hex.EncodeToString(h.KeyID[:])
}

func (e *cryptEnv) set(u files.User, p, mode string, env []byte) *files.Crypt {
	e.t.Helper()
	c, err := e.svc.SetEncryption(e.ctx, u, p, mode, env)
	if err != nil {
		e.t.Fatalf("encryption %s %s: %v", mode, p, err)
	}
	return c
}

func TestEncryptAtRestFolder(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Secret"); err != nil {
		t.Fatal(err)
	}
	before := strings.Repeat("written before encryption was on. ", 1000)
	e.write(alice, "/Secret/before.txt", before)
	e.write(alice, "/open.txt", "not encrypted")
	n, _ := e.svc.Stat(e.ctx, alice, "/Secret/before.txt")
	// Nothing is encrypted until the owner turns it on.
	if e.keyedBy(home(alice, "Secret/before.txt")) != "" {
		t.Fatal("encrypted before it was turned on")
	}

	c := e.set(alice, "/Secret", files.CryptRest, nil)
	if c == nil || c.Mode != files.CryptRest || !c.Own {
		t.Fatalf("crypt %+v", c)
	}
	// No job runner here: the conversion ran at once.
	if c, _ := e.svc.CryptOf(e.ctx, alice, "/Secret"); c.State != "on" || c.Done != 1 || c.Total != 1 {
		t.Fatalf("after conversion %+v", c)
	}
	if e.keyedBy(home(alice, "Secret/before.txt")) == "" || bytes.Contains(e.stored(home(alice, "Secret/before.txt")), []byte("written before")) {
		t.Fatal("the file already there was not encrypted")
	}
	if e.read(alice, "/Secret/before.txt") != before {
		t.Fatal("reads wrong after encryption")
	}
	// The etag and size did not change: sync clients see nothing to fetch.
	n2, _ := e.svc.Stat(e.ctx, alice, "/Secret/before.txt")
	if n2.ETag != n.ETag || n2.Size != int64(len(before)) {
		t.Fatalf("etag or size changed: %+v -> %+v", n, n2)
	}
	if string(e.stored(home(alice, "open.txt"))) != "not encrypted" {
		t.Fatal("a file outside the folder changed")
	}

	// New files and new versions are sealed; the old version too.
	e.write(alice, "/Secret/before.txt", "second content")
	vs, _ := e.svc.Versions(e.ctx, alice, "/Secret/before.txt")
	if len(vs) != 1 || e.keyedBy("versions/"+strconv.FormatInt(n.ID, 10)+"/"+strconv.FormatInt(vs[0].ID, 10)) == "" {
		t.Fatalf("version not sealed: %+v", vs)
	}
	_, list, _ := e.svc.List(e.ctx, alice, "/Secret")
	if len(list) != 1 || list[0].Size != int64(len("second content")) {
		t.Fatalf("list %+v", list)
	}
	dir, _, _ := e.svc.List(e.ctx, alice, "/Secret")
	if dir.Crypt == nil || dir.Crypt.Mode != files.CryptRest {
		t.Fatalf("listing does not say it is encrypted: %+v", dir.Crypt)
	}
	// A range read.
	r, _, err := e.svc.Read(e.ctx, alice, "/Secret/before.txt", 7, 7)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "content" {
		t.Fatalf("range read %q", got)
	}

	// Moving out opens it; moving in seals it.
	if _, _, err := e.svc.Move(e.ctx, alice, "/Secret/before.txt", "/out.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	if e.keyedBy(home(alice, "out.txt")) != "" {
		t.Fatal("moved out but still sealed")
	}
	if _, _, err := e.svc.Move(e.ctx, alice, "/open.txt", "/Secret/in.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	if e.keyedBy(home(alice, "Secret/in.txt")) == "" || e.read(alice, "/Secret/in.txt") != "not encrypted" {
		t.Fatal("moved in but not sealed")
	}

	// Shared with someone, it reads as plaintext for them.
	bob := e.user("bob")
	sh := shares.New(shares.Deps{Pool: testenvPool(e), Files: e.svc, Log: slog.Default(), MasterKey: make([]byte, 32)})
	toBob, err := sh.Create(e.ctx, alice, shares.Request{Path: "/Secret", Type: shares.TypeUser, WithID: bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PlaceShare(e.ctx, bob, toBob.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate(bob.ID)
	if e.read(bob, "/Secret/in.txt") != "not encrypted" {
		t.Fatal("the recipient cannot read it")
	}

	// Off: everything is opened again and the mark goes.
	if c := e.set(alice, "/Secret", files.CryptNone, nil); c != nil {
		t.Fatalf("still encrypted: %+v", c)
	}
	if e.keyedBy(home(alice, "Secret/in.txt")) != "" || string(e.stored(home(alice, "Secret/in.txt"))) != "not encrypted" {
		t.Fatal("not opened after turning it off")
	}
}

// testenvPool is the pool the env's queries use.
func testenvPool(e *cryptEnv) *pgxpool.Pool { return e.pool }

func TestEncryptAtRestRulesAndRotation(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	e.write(alice, "/a.txt", "account-wide")
	e.svc.Mkdir(e.ctx, alice, "/Inner")
	e.set(alice, "/Inner", files.CryptRest, nil)
	// The whole account: the folder inside merges into it.
	e.set(alice, "/", files.CryptRest, nil)
	if c, _ := e.svc.CryptOf(e.ctx, alice, "/Inner"); c == nil || c.Own || c.Root != "/" {
		t.Fatalf("inner mark not merged: %+v", c)
	}
	if _, err := e.svc.SetEncryption(e.ctx, alice, "/Inner", files.CryptRest, nil); err == nil {
		t.Fatal("encrypting inside an encrypted folder was accepted")
	}
	old := e.keyedBy(home(alice, "a.txt"))
	if old == "" {
		t.Fatal("account-wide encryption missed a file")
	}
	// A new key: everything moves to it, and still reads.
	if err := e.svc.RotateKey(e.ctx, "home:"+strconv.FormatInt(alice.ID, 10)); err != nil {
		t.Fatal(err)
	}
	if k := e.keyedBy(home(alice, "a.txt")); k == "" || k == old {
		t.Fatalf("not re-encrypted with the new key: %s", k)
	}
	if e.read(alice, "/a.txt") != "account-wide" {
		t.Fatal("unreadable after rotation")
	}
	// Deleting the account removes its keys with its files.
	owner := "home:" + strconv.FormatInt(alice.ID, 10)
	if err := e.svc.DeleteHome(e.ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if has, _ := e.q.CryptKeyOwnerExists(e.ctx, owner); has {
		t.Fatal("the deleted account's keys are still there")
	}
	// A guest or someone else cannot turn it on.
	bob := e.user("bob")
	if _, err := e.svc.SetEncryption(e.ctx, files.User{ID: bob.ID, Username: "bob", Guest: true}, "/", files.CryptRest, nil); err == nil {
		t.Fatal("a guest turned encryption on")
	}
}

// fakeIdentity is a person's keys as a device would make them: only the
// Ed25519 half is real here (the server checks signatures, nothing else).
type fakeIdentity struct {
	pub  []byte
	priv ed25519.PrivateKey
}

func newFakeIdentity() fakeIdentity {
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	pub := append([]byte("HRTP\x01"), make([]byte, 1216)...)
	rand.Read(pub[5:])
	pub = append(pub, edPub...)
	return fakeIdentity{pub: pub, priv: edPriv}
}

func (f fakeIdentity) envelope(folder, counter int64) []byte {
	body, _ := json.Marshal(map[string]any{"folder": strconv.FormatInt(folder, 10), "counter": counter, "gen": 1,
		"members": []any{}, "nonce": "", "data": ""})
	fp := sha256.Sum256(f.pub)
	sig := ed25519.Sign(f.priv, append([]byte("hearth folder metadata v1\x00"), body...))
	out, _ := json.Marshal(map[string]any{"v": 1, "body": body, "signer": hex.EncodeToString(fp[:]), "sig": sig})
	return out
}

func TestEndToEndFolder(t *testing.T) {
	e := newCryptEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	folder, _ := e.svc.Mkdir(e.ctx, alice, "/Private")
	ida := newFakeIdentity()
	if _, err := e.svc.SetEncryption(e.ctx, alice, "/Private", files.CryptE2EE, ida.envelope(folder.ID, 1)); err == nil {
		t.Fatal("turned on without keys")
	}
	if _, err := e.ids.Put(e.ctx, alice.ID, e2ee.Identity{Public: ida.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false); err != nil {
		t.Fatal(err)
	}
	// Not with someone else's signature, a wrong counter, or another folder.
	other := newFakeIdentity()
	for name, env := range map[string][]byte{"signer": other.envelope(folder.ID, 1), "counter": ida.envelope(folder.ID, 2),
		"folder": ida.envelope(folder.ID+1, 1), "garbage": []byte("{}")} {
		if _, err := e.svc.SetEncryption(e.ctx, alice, "/Private", files.CryptE2EE, env); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	// Not on a folder with something in it.
	e.svc.Mkdir(e.ctx, alice, "/Full")
	e.write(alice, "/Full/x.txt", "x")
	full, _ := e.svc.Stat(e.ctx, alice, "/Full")
	if _, err := e.svc.SetEncryption(e.ctx, alice, "/Full", files.CryptE2EE, ida.envelope(full.ID, 1)); err == nil {
		t.Fatal("turned on for a full folder")
	}
	c := e.set(alice, "/Private", files.CryptE2EE, ida.envelope(folder.ID, 1))
	if c.Mode != files.CryptE2EE {
		t.Fatalf("%+v", c)
	}

	// Only the browser's names go in; the bytes stay as sent.
	name := strings.Repeat("ab", 16)
	if _, _, err := e.svc.Write(e.ctx, alice, "/Private/report.pdf", strings.NewReader("plain"), 5, files.WriteOptions{}); err == nil {
		t.Fatal("a plain name was accepted")
	}
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Private/Folder"); err == nil {
		t.Fatal("a plain folder name was accepted")
	}
	h, _ := sealstream.NewHeader(12, [16]byte{3})
	enc, _ := sealstream.Encrypt(strings.NewReader("sealed on the device"), h, bytes.Repeat([]byte{5}, 32))
	blob, _ := io.ReadAll(enc)
	e.write(alice, "/Private/"+name, string(blob))
	if got := e.read(alice, "/Private/"+name); got != string(blob) {
		t.Fatal("the server changed an end-to-end file")
	}
	if n, _ := e.svc.Stat(e.ctx, alice, "/Private/"+name); n.Size != int64(len(blob)) {
		t.Fatalf("size %d, stored %d", n.Size, len(blob))
	}
	if _, _, _, err := e.svc.Preview(e.ctx, alice, "/Private/"+name, 64, 64); err == nil {
		t.Fatal("a preview of an end-to-end file")
	}
	// Nothing moves across its edge.
	e.write(alice, "/loose.txt", "loose")
	if _, _, err := e.svc.Move(e.ctx, alice, "/loose.txt", "/Private/"+strings.Repeat("cd", 16), false, nil); err == nil {
		t.Fatal("moved in from outside")
	}
	if _, _, err := e.svc.Copy(e.ctx, alice, "/Private/"+name, "/copy", false, nil); err == nil {
		t.Fatal("copied out")
	}
	if _, _, err := e.svc.Copy(e.ctx, alice, "/Private", "/Private copy", false, nil); err == nil {
		t.Fatal("copied the whole end-to-end folder")
	}
	// Nor does the folder, or one it is in, go into a library, where
	// nothing would treat it as end to end.
	library(e.svc, "Crew", 7)
	if _, _, err := e.svc.Move(e.ctx, alice, "/Private", "/Crew/Private", false, nil); !is(err, files.ErrCryptBoundary) {
		t.Fatalf("moved into a library: %v", err)
	}
	// The folder itself may move.
	if _, _, err := e.svc.Move(e.ctx, alice, "/Private", "/Moved", false, nil); err != nil {
		t.Fatal(err)
	}

	// Metadata: the next counter only, signed by the writer.
	md, err := e.svc.E2EEMetadata(e.ctx, alice, "/Moved/"+name)
	if err != nil || md.Counter != 1 || md.Root != "/Moved" || md.ID != folder.ID || !bytes.Equal(md.SignerPublic, ida.pub) {
		t.Fatalf("metadata %+v %v", md, err)
	}
	if _, err := e.svc.PutE2EEMetadata(e.ctx, alice, "/Moved", 3, ida.envelope(folder.ID, 3)); err == nil {
		t.Fatal("skipped a counter")
	}
	if _, err := e.svc.PutE2EEMetadata(e.ctx, alice, "/Moved", 2, ida.envelope(folder.ID, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PutE2EEMetadata(e.ctx, alice, "/Moved", 2, ida.envelope(folder.ID, 2)); err == nil {
		t.Fatal("a stale write overwrote")
	}

	// Shared only as a whole, only with people.
	sh := shares.New(shares.Deps{Pool: testenvPool(e), Files: e.svc, Log: slog.Default(), MasterKey: make([]byte, 32)})
	if _, err := sh.Create(e.ctx, alice, shares.Request{Path: "/Moved", Type: shares.TypeLink}); err == nil {
		t.Fatal("a public link to an end-to-end folder")
	}
	if _, err := sh.Create(e.ctx, alice, shares.Request{Path: "/Moved/" + name, Type: shares.TypeUser, WithID: bob.ID}); err == nil {
		t.Fatal("a file inside shared alone")
	}
	toBob, err := sh.Create(e.ctx, alice, shares.Request{Path: "/Moved", Type: shares.TypeUser, WithID: bob.ID, Permissions: ptr(files.PermAll &^ files.PermShare)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PlaceShare(e.ctx, bob, toBob.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate(bob.ID)
	md, err = e.svc.E2EEMetadata(e.ctx, bob, "/Moved")
	if err != nil || md.Counter != 2 || !md.Write {
		t.Fatalf("the recipient's metadata %+v %v", md, err)
	}
	// Bob writes only with his own keys.
	idb := newFakeIdentity()
	e.ids.Put(e.ctx, bob.ID, e2ee.Identity{Public: idb.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false)
	if _, err := e.svc.PutE2EEMetadata(e.ctx, bob, "/Moved", 3, ida.envelope(folder.ID, 3)); err == nil {
		t.Fatal("bob stored alice's signature as his")
	}
	if _, err := e.svc.PutE2EEMetadata(e.ctx, bob, "/Moved", 3, idb.envelope(folder.ID, 3)); err != nil {
		t.Fatal(err)
	}
	// What Bob signed can be checked by Alice after they made new keys,
	// and with their keys gone.
	signedBy := func(when string, pub []byte) {
		t.Helper()
		if md, err := e.svc.E2EEMetadata(e.ctx, alice, "/Moved"); err != nil || !bytes.Equal(md.SignerPublic, pub) {
			t.Fatalf("%s: the signer's keys are not given with the metadata: %v", when, err)
		}
	}
	idn := newFakeIdentity()
	if _, err := e.ids.Put(e.ctx, bob.ID, e2ee.Identity{Public: idn.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, true); err != nil {
		t.Fatal(err)
	}
	signedBy("new keys", idb.pub)
	if _, err := testenvPool(e).Exec(e.ctx, `DELETE FROM crypt_identities WHERE user_id = $1`, bob.ID); err != nil {
		t.Fatal(err)
	}
	signedBy("no keys", idb.pub)
	if _, err := e.svc.PutE2EEMetadata(e.ctx, alice, "/Moved", 4, ida.envelope(folder.ID, 4)); err != nil {
		t.Fatal(err)
	}
	signedBy("signed again", ida.pub)

	// Off only when empty.
	if _, err := e.svc.SetEncryption(e.ctx, alice, "/Moved", files.CryptNone, nil); err == nil {
		t.Fatal("turned off with files inside")
	}
	if err := e.svc.Delete(e.ctx, alice, "/Moved/"+name, nil); err != nil {
		t.Fatal(err)
	}
	if c := e.set(alice, "/Moved", files.CryptNone, nil); c != nil {
		t.Fatalf("still on: %+v", c)
	}
}

func ptr[T any](v T) *T { return &v }

func TestIdentities(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	id := newFakeIdentity()
	if _, err := e.ids.Put(e.ctx, alice.ID, e2ee.Identity{Public: id.pub[:100], SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false); err == nil {
		t.Fatal("a malformed bundle was accepted")
	}
	got, err := e.ids.Put(e.ctx, alice.ID, e2ee.Identity{Public: id.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ids.Put(e.ctx, alice.ID, e2ee.Identity{Public: id.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false); err == nil {
		t.Fatal("keys replaced without a reset")
	}
	if err := e.ids.SetPassWrap(e.ctx, alice.ID, "wrong", []byte{9}); err == nil {
		t.Fatal("passphrase changed against other keys")
	}
	if err := e.ids.SetPassWrap(e.ctx, alice.ID, got.Fingerprint, []byte{9}); err != nil {
		t.Fatal(err)
	}
	p, err := e.ids.Public(e.ctx, "ALICE")
	if err != nil || p.Fingerprint != got.Fingerprint {
		t.Fatalf("public %+v %v", p, err)
	}
}

// TestEncryptionAskedAgain: a folder left in the middle of a conversion
// (its job was never queued, or gave up) is finished by asking for the
// same again; asking for the other way round is still refused.
func TestEncryptionAskedAgain(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Secret"); err != nil {
		t.Fatal(err)
	}
	e.write(alice, "/Secret/a.txt", "before")
	n, _ := e.svc.Stat(e.ctx, alice, "/Secret")
	leave := func(state string) {
		t.Helper()
		if err := e.q.SetCryptFolder(e.ctx, store.SetCryptFolderParams{EntryID: n.ID, Mode: files.CryptRest, State: state, SetBy: &alice.ID}); err != nil {
			t.Fatal(err)
		}
	}
	leave("encrypting")
	if _, err := e.svc.SetEncryption(e.ctx, alice, "/Secret", files.CryptNone, nil); !is(err, files.ErrCryptBusy) {
		t.Fatalf("off while it is turned on: %v", err)
	}
	if c := e.set(alice, "/Secret", files.CryptRest, nil); c == nil || c.State != "on" {
		t.Fatalf("asked again: %+v", c)
	}
	if e.keyedBy(home(alice, "Secret/a.txt")) == "" {
		t.Fatal("the file is still plain")
	}
	if err := e.q.SetCryptFolderState(e.ctx, store.SetCryptFolderStateParams{EntryID: n.ID, State: "decrypting"}); err != nil {
		t.Fatal(err)
	}
	if c := e.set(alice, "/Secret", files.CryptNone, nil); c != nil {
		t.Fatalf("off asked again: %+v", c)
	}
	if e.keyedBy(home(alice, "Secret/a.txt")) != "" || e.read(alice, "/Secret/a.txt") != "before" {
		t.Fatal("the file was not opened again")
	}
}

// library gives these people a space's own library ("lib:<id>"), which has
// no encryption of its own.
func library(svc *files.Service, name string, id int64) string {
	key := "lib:" + strconv.FormatInt(id, 10)
	svc.SetHooks("lib", nil, nil, func(context.Context, files.User) ([]files.LibraryMount, error) {
		return []files.LibraryMount{{Name: name, Key: key, Perm: files.PermAll, Limit: -1}}, nil
	})
	svc.Invalidate()
	return "sites/libraries/" + strconv.FormatInt(id, 10) + "/files/"
}

func (e *cryptEnv) hasKeys(u files.User) bool {
	e.t.Helper()
	has, err := e.q.CryptKeyOwnerExists(e.ctx, "home:"+strconv.FormatInt(u.ID, 10))
	if err != nil {
		e.t.Fatal(err)
	}
	return has
}

// TestEncryptedIntoLibrary: what is moved or copied from an encrypted
// folder into a space's library is opened there with its versions, and
// stays readable when the account it came from is deleted.
func TestEncryptedIntoLibrary(t *testing.T) {
	e := newCryptEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	lib := library(e.svc, "Crew", 7)
	for _, d := range []string{"/Secret", "/Secret/Plans"} {
		if _, err := e.svc.Mkdir(e.ctx, alice, d); err != nil {
			t.Fatal(err)
		}
	}
	e.set(alice, "/Secret", files.CryptRest, nil)
	e.write(alice, "/Secret/a.txt", "the first content")
	e.write(alice, "/Secret/a.txt", "the second content")
	e.write(alice, "/Secret/Plans/b.txt", "a plan")
	if _, _, err := e.svc.Move(e.ctx, alice, "/Secret/a.txt", "/Crew/a.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Copy(e.ctx, alice, "/Secret/Plans", "/Crew/Plans", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := string(e.stored(lib + "a.txt")); got != "the second content" {
		t.Fatalf("moved into the library and still sealed: %q", got)
	}
	if got := string(e.stored(lib + "Plans/b.txt")); got != "a plan" {
		t.Fatalf("copied into the library and still sealed: %q", got)
	}
	n, err := e.svc.Stat(e.ctx, bob, "/Crew/Plans/b.txt")
	if err != nil || n.Size != int64(len("a plan")) {
		t.Fatalf("the copy's size: %+v %v", n, err)
	}
	if err := e.svc.DeleteHome(e.ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if e.hasKeys(alice) {
		t.Fatal("the deleted account's keys are still there")
	}
	if e.read(bob, "/Crew/a.txt") != "the second content" || e.read(bob, "/Crew/Plans/b.txt") != "a plan" {
		t.Fatal("the library's files read wrong")
	}
	vs, err := e.svc.Versions(e.ctx, bob, "/Crew/a.txt")
	if err != nil || len(vs) != 1 {
		t.Fatalf("versions %+v %v", vs, err)
	}
	_, _, r, err := e.svc.ReadVersion(e.ctx, bob, "/Crew/a.txt", vs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); err != nil || string(b) != "the first content" {
		t.Fatalf("the version: %q %v", b, err)
	}
}

// TestKeysStayWhileNeeded: files that left an encrypted folder and were
// never converted (as before libraries were known to the conversion) are
// opened by the one look after the update, in the trash too; and a deleted
// account's keys stay until the last such file is opened.
func TestKeysStayWhileNeeded(t *testing.T) {
	e := newCryptEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	lib := library(e.svc, "Crew", 7)
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Secret"); err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Secret", files.CryptRest, nil)
	e.svc.SetCryptJobs(func(context.Context, files.ConvertJob) error { return nil })
	leave := func(name string) {
		t.Helper()
		e.write(alice, "/Secret/"+name, "content of "+name)
		if _, _, err := e.svc.Move(e.ctx, alice, "/Secret/"+name, "/Crew/"+name, false, nil); err != nil {
			t.Fatal(err)
		}
		if e.keyedBy(lib+name) == "" {
			t.Fatal("the test moved nothing sealed")
		}
	}
	leave("kept.txt")
	leave("deleted.txt")
	if err := e.svc.Delete(e.ctx, bob, "/Crew/deleted.txt", nil); err != nil {
		t.Fatal(err)
	}
	// Seen before it was opened: its sealed size was recorded.
	if _, _, err := e.svc.List(e.ctx, bob, "/Crew"); err != nil {
		t.Fatal(err)
	}
	for range 2 { // again: harmless
		if err := e.svc.SettleKeys(e.ctx, files.KeyJob{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := string(e.stored(lib + "kept.txt")); got != "content of kept.txt" {
		t.Fatalf("not opened: %q", got)
	}
	if n, err := e.svc.Stat(e.ctx, bob, "/Crew/kept.txt"); err != nil || n.Size != int64(len("content of kept.txt")) {
		t.Fatalf("size %+v %v", n, err)
	}
	if !e.hasKeys(alice) {
		t.Fatal("the keys of an account that is there went")
	}

	leave("late.txt")
	var jobs []files.KeyJob
	e.svc.SetKeyJobs(func(_ context.Context, j files.KeyJob) error { jobs = append(jobs, j); return nil })
	if err := e.svc.DeleteHome(e.ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || !e.hasKeys(alice) || e.read(bob, "/Crew/late.txt") != "content of late.txt" {
		t.Fatalf("after the account went: jobs %+v, keys %v", jobs, e.hasKeys(alice))
	}
	// Open somewhere: the keys wait.
	lk, err := e.svc.LockPath(e.ctx, bob, "/Crew/late.txt", false, false, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SettleKeys(e.ctx, jobs[0]); err == nil || !e.hasKeys(alice) {
		t.Fatalf("the keys went while a file needs them: %v", err)
	}
	if err := e.svc.UnlockPath(e.ctx, bob, "/Crew/late.txt", lk.Token); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SettleKeys(e.ctx, jobs[0]); err != nil || e.hasKeys(alice) {
		t.Fatalf("the keys stayed: %v", err)
	}
	if e.read(bob, "/Crew/late.txt") != "content of late.txt" {
		t.Fatal("unreadable once the keys went")
	}
	items, err := e.svc.Trash(e.ctx, bob)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash %+v %v", items, err)
	}
	if _, err := e.svc.RestoreTrash(e.ctx, bob, items[0].ID); err != nil || e.read(bob, "/Crew/deleted.txt") != "content of deleted.txt" {
		t.Fatalf("restored from the trash: %v", err)
	}
}

// TestRestoredIntoEncryptedFolder: a file deleted before its folder was
// encrypted is sealed when it comes back into it.
func TestRestoredIntoEncryptedFolder(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Secret"); err != nil {
		t.Fatal(err)
	}
	e.write(alice, "/Secret/a.txt", "plain when deleted")
	if err := e.svc.Delete(e.ctx, alice, "/Secret/a.txt", nil); err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Secret", files.CryptRest, nil)
	items, err := e.svc.Trash(e.ctx, alice)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash %+v %v", items, err)
	}
	if _, err := e.svc.RestoreTrash(e.ctx, alice, items[0].ID); err != nil {
		t.Fatal(err)
	}
	if e.keyedBy(home(alice, "Secret/a.txt")) == "" || e.read(alice, "/Secret/a.txt") != "plain when deleted" {
		t.Fatal("restored into the encrypted folder in the clear")
	}
}

// What lies in an end-to-end folder has a name only its browser can read:
// Recent, the search by name and the activity feed leave it out,
// though not the folder itself, nor an ordinary file named alike.
func TestSealedNamesStayInTheirFolder(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	folder, err := e.svc.Mkdir(e.ctx, alice, "/Vault")
	if err != nil {
		t.Fatal(err)
	}
	ida := newFakeIdentity()
	if _, err := e.ids.Put(e.ctx, alice.ID, e2ee.Identity{Public: ida.pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false); err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Vault", files.CryptE2EE, ida.envelope(folder.ID, 1))
	h, _ := sealstream.NewHeader(12, [16]byte{3})
	enc, _ := sealstream.Encrypt(strings.NewReader("sealed on the device"), h, bytes.Repeat([]byte{5}, 32))
	blob, _ := io.ReadAll(enc)
	in, gone, plain := strings.Repeat("ab", 16), strings.Repeat("ac", 16), strings.Repeat("ad", 16)
	// An ordinary file may have such a name too: it stays in every list.
	e.write(alice, "/"+plain, "a checksum for a name")
	e.write(alice, "/Vault/"+in, string(blob))
	e.write(alice, "/Vault/"+gone, string(blob))
	if err := e.svc.Delete(e.ctx, alice, "/Vault/"+gone, nil); err != nil {
		t.Fatal(err)
	}
	nodes, err := e.svc.Recent(e.ctx, alice, 10)
	if err != nil || len(nodes) != 1 || nodes[0].Name != plain {
		t.Errorf("recent: %+v %v", nodes, err)
	}
	nodes, err = e.svc.Search(e.ctx, alice, "a", 10)
	if err != nil || len(nodes) != 2 {
		t.Errorf("search: %+v %v", nodes, err)
	}
	// The second look, for a typing mistake.
	nodes, err = e.svc.Search(e.ctx, alice, "abababx", 10)
	if err != nil || len(nodes) != 0 {
		t.Errorf("search of a misspelt word: %+v %v", nodes, err)
	}
	feed, err := e.svc.Activities(e.ctx, alice, 0, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, a := range feed {
		seen[a.Name] = true
	}
	if !seen["Vault"] || !seen[plain] || seen[in] || seen[gone] {
		t.Errorf("activity: %v", seen)
	}
	// The trash still has it, to restore, and says what it is.
	if items, err := e.svc.Trash(e.ctx, alice); err != nil || len(items) != 1 || items[0].Name != "Encrypted file" {
		t.Errorf("trash: %+v %v", items, err)
	}
}
