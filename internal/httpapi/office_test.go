package httpapi_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/office"
)

func auditActor() audit.Actor { return audit.Actor{Name: "test"} }

// fakeEngine is an office engine as Hearth sees it: a discovery document
// (with or without a proof key) and the signing of WOPI requests the real
// engines do. The tests act as the engine's server.
type fakeEngine struct {
	srv *httptest.Server
	key *rsa.PrivateKey
	// signed: discovery carries the key and requests are signed.
	signed bool
}

func newFakeEngine(t *testing.T, signed bool) *fakeEngine {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeEngine{key: k, signed: signed}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hosting/discovery" {
			http.NotFound(w, r)
			return
		}
		proof := ""
		if f.signed {
			mod := base64.StdEncoding.EncodeToString(k.N.Bytes())
			exp := base64.StdEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())
			proof = fmt.Sprintf(`<proof-key value="x" modulus="%s" exponent="%s" oldvalue="x" oldmodulus="%s" oldexponent="%s"/>`, mod, exp, mod, exp)
		}
		base := "http://" + r.Host
		var acts strings.Builder
		for _, ext := range []string{"docx", "xlsx", "pptx", "odt"} {
			fmt.Fprintf(&acts, `<action name="edit" ext="%s" urlsrc="%s/hosting/wopi/word/edit?&lt;rs=DC_LLCC&amp;&gt;"/>`, ext, base)
			fmt.Fprintf(&acts, `<action name="view" ext="%s" urlsrc="%s/hosting/wopi/word/view?"/>`, ext, base)
			fmt.Fprintf(&acts, `<action name="mobileEdit" ext="%s" urlsrc="%s/hosting/wopi/word/edit?mobile=1&amp;"/>`, ext, base)
		}
		fmt.Fprintf(&acts, `<action name="view" ext="pdf" urlsrc="%s/hosting/wopi/pdf/view?"/>`, base)
		fmt.Fprintf(w, `<?xml version="1.0"?><wopi-discovery><net-zone name="external-http"><app name="Word">%s</app></net-zone>%s</wopi-discovery>`, acts.String(), proof)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// sign adds the proof headers the engine sends for a request to fullURL.
func (f *fakeEngine) sign(req *http.Request, token, fullURL string, at time.Time) {
	if !f.signed {
		return
	}
	ticks := at.UnixNano()/100 + 621355968000000000
	t, u := []byte(token), []byte(strings.ToUpper(fullURL))
	var b []byte
	b = binary.BigEndian.AppendUint32(b, uint32(len(t)))
	b = append(b, t...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(u)))
	b = append(b, u...)
	b = binary.BigEndian.AppendUint32(b, 8)
	b = binary.BigEndian.AppendUint64(b, uint64(ticks))
	sum := sha256.Sum256(b)
	sig, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	req.Header.Set("X-WOPI-Proof", base64.StdEncoding.EncodeToString(sig))
	req.Header.Set("X-WOPI-ProofOld", base64.StdEncoding.EncodeToString(sig))
	req.Header.Set("X-WOPI-TimeStamp", fmt.Sprint(ticks))
}

// officeEnv is Hearth with Office pointed at a fake engine.
type officeEnv struct {
	*env
	eng *fakeEngine
}

func newOfficeEnv(t *testing.T, signed bool, tweak ...func(*config.Config)) *officeEnv {
	t.Helper()
	eng := newFakeEngine(t, signed)
	e := newEnv(t, tweak...)
	if _, err := e.app.Office.Configure(context.Background(), true,
		office.EngineAddrs{URL: "https://office.example", InternalURL: eng.srv.URL}, e.base, nil); err != nil {
		t.Fatal(err)
	}
	return &officeEnv{env: e, eng: eng}
}

// session opens a document as c and returns the token and the file id.
func (o *officeEnv) open(t *testing.T, c *client, fileID int64, mode string) (string, map[string]any) {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/office/open", map[string]any{"fileId": fileID, "mode": mode}), 200)
	return r.body["fields"].(map[string]any)["access_token"].(string), r.body
}

// wopiResp is a WOPI answer.
type wopiResp struct {
	status int
	header http.Header
	body   []byte
}

func (w wopiResp) json() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(w.body, &m)
	return m
}

// wopi sends a request as the engine's server: the token in the address,
// signed when the engine signs.
func (o *officeEnv) wopi(t *testing.T, method string, fileID int64, suffix, token string, hdr map[string]string, body []byte) wopiResp {
	t.Helper()
	full := fmt.Sprintf("%s/api/v1/wopi/files/%d%s?access_token=%s", o.base, fileID, suffix, url.QueryEscape(token))
	req, _ := http.NewRequest(method, full, bytes.NewReader(body))
	o.eng.sign(req, token, full, time.Now())
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return wopiResp{status: res.StatusCode, header: res.Header, body: b}
}

func wantStatus(t *testing.T, what string, r wopiResp, status int) wopiResp {
	t.Helper()
	if r.status != status {
		t.Fatalf("%s: status %d, want %d: %s", what, r.status, status, r.body)
	}
	return r
}

// upload puts a file for c and returns its id.
func upload(t *testing.T, c *client, p, body string) int64 {
	t.Helper()
	res, b := c.raw("PUT", "/api/v1/files/content?path="+q(p), strings.NewReader(body), nil)
	if res.StatusCode != 200 {
		t.Fatalf("upload %s: %d %s", p, res.StatusCode, b)
	}
	var it map[string]any
	_ = json.Unmarshal(b, &it)
	return int64(it["id"].(float64))
}

// TestOfficeWOPIEditing walks one document through the editor's life:
// open, CheckFileInfo, GetFile, lock, save (a version), the lock seen by
// other writers, refresh, unlock; with the lock rules of the specification.
func TestOfficeWOPIEditing(t *testing.T) {
	o := newOfficeEnv(t, true)
	o.user("alice", false, "user")
	alice := o.client()
	must(t, alice.signin("alice", pw), 200)
	id := upload(t, alice, "/report.docx", "first")

	token, sess := o.open(t, alice, id, "edit")
	if sess["mode"] != "edit" || !strings.HasPrefix(sess["action"].(string), "https://office.example/hosting/wopi/word/edit?") ||
		!strings.Contains(sess["action"].(string), "WOPISrc=") || strings.Contains(sess["action"].(string), "<") {
		t.Fatalf("session: %v", sess)
	}
	cfg := sess["fields"].(map[string]any)["docs_api_config"].(string)
	if !strings.Contains(cfg, `"forcesave":true`) || !strings.Contains(cfg, "theme-hearth-light") {
		t.Fatalf("docs_api_config: %s", cfg)
	}

	info := wantStatus(t, "CheckFileInfo", o.wopi(t, "GET", id, "", token, nil, nil), 200).json()
	if info["BaseFileName"] != "report.docx" || info["UserCanWrite"] != true || info["ReadOnly"] != false || info["Size"].(float64) != 5 ||
		info["PostMessageOrigin"] != o.base || info["UserFriendlyName"] != "alice" || info["SupportsLocks"] != true {
		t.Fatalf("CheckFileInfo: %v", info)
	}
	if got := wantStatus(t, "GetFile", o.wopi(t, "GET", id, "/contents", token, nil, nil), 200); string(got.body) != "first" || got.header.Get("X-WOPI-ItemVersion") == "" {
		t.Fatalf("GetFile: %q", got.body)
	}
	wantStatus(t, "GetFile over the size", o.wopi(t, "GET", id, "/contents", token, map[string]string{"X-WOPI-MaxExpectedSize": "2"}, nil), 412)

	// A save without the lock is refused for a file with content.
	r := wantStatus(t, "PutFile unlocked", o.wopi(t, "POST", id, "/contents", token, map[string]string{"X-WOPI-Override": "PUT"}, []byte("x")), 409)
	if r.header.Get("X-WOPI-Lock") != "" {
		t.Fatalf("unlocked conflict names a lock: %q", r.header.Get("X-WOPI-Lock"))
	}
	lockOp := func(op, lock, old string) wopiResp {
		h := map[string]string{"X-WOPI-Override": op, "X-WOPI-Lock": lock}
		if old != "" {
			h["X-WOPI-OldLock"] = old
		}
		return o.wopi(t, "POST", id, "", token, h, nil)
	}
	wantStatus(t, "LOCK", lockOp("LOCK", "L1", ""), 200)
	wantStatus(t, "LOCK again (refresh)", lockOp("LOCK", "L1", ""), 200)
	if r := wantStatus(t, "LOCK by another", lockOp("LOCK", "L2", ""), 409); r.header.Get("X-WOPI-Lock") != "L1" {
		t.Fatalf("conflict lock: %q", r.header.Get("X-WOPI-Lock"))
	}
	if r := wantStatus(t, "GET_LOCK", lockOp("GET_LOCK", "", ""), 200); r.header.Get("X-WOPI-Lock") != "L1" {
		t.Fatalf("GET_LOCK: %q", r.header.Get("X-WOPI-Lock"))
	}
	// Anyone else writing the file meanwhile (the web app, WebDAV, a sync
	// client) is refused: the Office lock is a file lock too.
	if res, _ := alice.raw("PUT", "/api/v1/files/content?path="+q("/report.docx"), strings.NewReader("clobber"), nil); res.StatusCode != 423 {
		t.Fatalf("a write beside the editor: %d, want 423", res.StatusCode)
	}
	if r := wantStatus(t, "PutFile wrong lock", o.wopi(t, "POST", id, "/contents", token, map[string]string{"X-WOPI-Lock": "L9"}, []byte("x")), 409); r.header.Get("X-WOPI-Lock") != "L1" {
		t.Fatalf("PutFile conflict lock: %q", r.header.Get("X-WOPI-Lock"))
	}
	put := wantStatus(t, "PutFile", o.wopi(t, "POST", id, "/contents", token, map[string]string{"X-WOPI-Lock": "L1"}, []byte("second version")), 200)
	if put.header.Get("X-WOPI-ItemVersion") == "" || put.json()["LastModifiedTime"] == nil {
		t.Fatalf("PutFile answer: %v %s", put.header, put.body)
	}
	vs := must(t, alice.do("GET", "/api/v1/files/versions?path="+q("/report.docx"), nil), 200)
	if n := len(vs.body["versions"].([]any)); n != 1 {
		t.Fatalf("versions after a save: %d, want 1", n)
	}
	if got := o.wopi(t, "GET", id, "/contents", token, nil, nil); string(got.body) != "second version" {
		t.Fatalf("content after save: %q", got.body)
	}
	wantStatus(t, "UnlockAndRelock wrong old", lockOp("LOCK", "L3", "L9"), 409)
	wantStatus(t, "UnlockAndRelock", lockOp("LOCK", "L3", "L1"), 200)
	wantStatus(t, "REFRESH_LOCK wrong", lockOp("REFRESH_LOCK", "L1", ""), 409)
	wantStatus(t, "REFRESH_LOCK", lockOp("REFRESH_LOCK", "L3", ""), 200)
	wantStatus(t, "UNLOCK wrong", lockOp("UNLOCK", "L1", ""), 409)
	wantStatus(t, "UNLOCK", lockOp("UNLOCK", "L3", ""), 200)
	if r := alice.put("/report.docx", "after the editor"); r.status != 200 {
		t.Fatalf("write after unlock: %d", r.status)
	}
	wantStatus(t, "unknown override", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "DELETE"}, nil), 501)
}

// TestOfficeWOPITokens: the token is signed for one file, the proof must
// verify, and only allowed addresses may call.
func TestOfficeWOPITokens(t *testing.T) {
	o := newOfficeEnv(t, true)
	o.user("alice", false, "user")
	alice := o.client()
	must(t, alice.signin("alice", pw), 200)
	id := upload(t, alice, "/a.docx", "a")
	other := upload(t, alice, "/b.docx", "b")
	token, _ := o.open(t, alice, id, "edit")

	wantStatus(t, "token for another file", o.wopi(t, "GET", other, "", token, nil, nil), 401)
	wantStatus(t, "made-up token", o.wopi(t, "GET", id, "", "abc.def", nil, nil), 401)
	random, _, _ := strings.Cut(token, ".")
	wantStatus(t, "forged signature", o.wopi(t, "GET", id, "", random+".AAAAAAAAAAAAAAAAAAAAAAAA", nil, nil), 401)
	wantStatus(t, "no token", o.wopi(t, "GET", id, "", "", nil, nil), 401)

	// Unsigned, wrongly signed and stale requests are refused.
	full := fmt.Sprintf("%s/api/v1/wopi/files/%d?access_token=%s", o.base, id, url.QueryEscape(token))
	send := func(prep func(*http.Request)) int {
		req, _ := http.NewRequest("GET", full, nil)
		prep(req)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if s := send(func(*http.Request) {}); s != 500 {
		t.Fatalf("unsigned: %d, want 500", s)
	}
	if s := send(func(r *http.Request) { o.eng.sign(r, token, full+"&x=1", time.Now()) }); s != 500 {
		t.Fatalf("signed for another address: %d, want 500", s)
	}
	if s := send(func(r *http.Request) { o.eng.sign(r, token, full, time.Now().Add(-time.Hour)) }); s != 500 {
		t.Fatalf("an hour old: %d, want 500", s)
	}
	if s := send(func(r *http.Request) { o.eng.sign(r, token, full, time.Now()) }); s != 200 {
		t.Fatalf("signed: %d, want 200", s)
	}

	// The allow list.
	must(t, o.adminOffice(t), 200)
	if _, err := o.app.Office.Configure(context.Background(), true,
		office.EngineAddrs{URL: "https://office.example", InternalURL: o.eng.srv.URL}, o.base, []string{"10.9.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond) // the settings cache
	wantStatus(t, "from outside the allow list", o.wopi(t, "GET", id, "", token, nil, nil), 403)
	if _, err := o.app.Office.Configure(context.Background(), true,
		office.EngineAddrs{URL: "https://office.example", InternalURL: o.eng.srv.URL}, o.base, []string{"127.0.0.0/8", "::1"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	wantStatus(t, "from inside the allow list", o.wopi(t, "GET", id, "", token, nil, nil), 200)

	// A disabled account's token stops working.
	alUser, _ := o.app.Users.ByUsername(context.Background(), "alice")
	if err := o.app.Users.SetDisabled(context.Background(), auditActor(), alUser.ID, true); err != nil {
		t.Fatal(err)
	}
	// Refused for the account, or for the token once it is ended, which
	// happens a moment later.
	if r := o.wopi(t, "GET", id, "", token, nil, nil); r.status != 401 && r.status != 404 {
		t.Fatalf("disabled account: status %d, want 401 or 404", r.status)
	}
}

// adminOffice reads the Office settings as a new admin (a smoke check of
// the admin route).
func (o *officeEnv) adminOffice(t *testing.T) resp {
	t.Helper()
	o.user("officeadmin", true, "user")
	c := o.client()
	must(t, c.signin("officeadmin", pw), 200)
	return c.do("GET", "/api/v1/admin/office", nil)
}

// TestOfficeWOPIPermissions: what each person may do follows their access
// to the file now: a read-only share opens read only, a removed share
// stops the editor, someone without access gets nothing, and the admins'
// groups decide who may use Office at all.
func TestOfficeWOPIPermissions(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	bob := o.user("bob", false, "user")
	carol := o.user("carol", false, "user")
	o.user("dave", false, "user")
	al, bo, ca, da := o.client(), o.client(), o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	must(t, ca.signin("carol", pw), 200)
	must(t, da.signin("dave", pw), 200)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	id := upload(t, al, "/Team/plan.docx", "plan")
	ro := shareTo(t, al, map[string]any{"path": "/Team", "type": "user", "withId": bob.ID, "permissions": 1})
	shareTo(t, al, map[string]any{"path": "/Team", "type": "user", "withId": carol.ID, "permissions": 31})

	// Bob reads: asking to edit opens it read only.
	tb, sb := o.open(t, bo, id, "edit")
	if sb["mode"] != "view" || sb["canEdit"] != false {
		t.Fatalf("read-only share opened as %v", sb["mode"])
	}
	ib := wantStatus(t, "CheckFileInfo bob", o.wopi(t, "GET", id, "", tb, nil, nil), 200).json()
	if ib["UserCanWrite"] != false || ib["ReadOnly"] != true || ib["UserCanRename"] != false || ib["UserCanNotWriteRelative"] != true {
		t.Fatalf("bob's CheckFileInfo: %v", ib)
	}
	wantStatus(t, "bob saves", o.wopi(t, "POST", id, "/contents", tb, map[string]string{"X-WOPI-Lock": "B"}, []byte("no")), 401)
	wantStatus(t, "bob renames", o.wopi(t, "POST", id, "", tb, map[string]string{"X-WOPI-Override": "RENAME_FILE", "X-WOPI-RequestedName": "x"}, nil), 501)

	// Carol edits and saves through the share, under Alice's lock rules.
	tc, sc := o.open(t, ca, id, "edit")
	if sc["mode"] != "edit" {
		t.Fatalf("carol: %v", sc["mode"])
	}
	wantStatus(t, "carol locks", o.wopi(t, "POST", id, "", tc, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "C"}, nil), 200)
	wantStatus(t, "carol saves", o.wopi(t, "POST", id, "/contents", tc, map[string]string{"X-WOPI-Lock": "C"}, []byte("carol's")), 200)
	// Co-editing: a second editor's token saves under the same lock.
	ta, _ := o.open(t, al, id, "edit")
	wantStatus(t, "alice saves under the shared lock", o.wopi(t, "POST", id, "/contents", ta, map[string]string{"X-WOPI-Lock": "C"}, []byte("both")), 200)
	wantStatus(t, "carol unlocks", o.wopi(t, "POST", id, "", tc, map[string]string{"X-WOPI-Override": "UNLOCK", "X-WOPI-Lock": "C"}, nil), 200)

	// Dave has no access at all.
	must(t, da.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "edit"}), 404)

	// Removing Bob's share ends his editor at its next request.
	must(t, al.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", int64(ro.body["id"].(float64))), nil), 204)
	time.Sleep(3100 * time.Millisecond) // the mount table's cache
	wantStatus(t, "bob after unsharing", o.wopi(t, "GET", id, "", tb, nil, nil), 404)

	// Only a group's members: Carol is in it, Alice is not.
	ctx := context.Background()
	g, err := o.app.Users.CreateGroup(ctx, auditActor(), "office")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.app.Users.SetGroups(ctx, auditActor(), carol.ID, []int64{g.ID}); err != nil {
		t.Fatal(err)
	}
	v, err := o.app.Office.Admin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v.Settings.GroupIDs = []int64{g.ID}
	if _, err := o.app.Office.SetAdmin(ctx, v.Settings); err != nil {
		t.Fatal(err)
	}
	if r := al.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "edit"}); r.status != 403 || r.code() != "office_not_allowed" {
		t.Fatalf("alice outside the group: %d %s", r.status, r.raw)
	}
	wantStatus(t, "alice's old token outside the group", o.wopi(t, "GET", id, "", ta, nil, nil), 403)
	must(t, ca.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "edit"}), 200)
	if caps := must(t, al.do("GET", "/api/v1/office/capabilities", nil), 200); caps.body["enabled"] != false {
		t.Fatalf("alice's capabilities: %v", caps.body)
	}

	// The engine's origin and the background preparation (on by default),
	// for someone who may use Office; the admins' switch turns it off.
	if caps := must(t, ca.do("GET", "/api/v1/office/capabilities", nil), 200); caps.body["prime"] != true || caps.body["origin"] == nil || caps.body["origin"] == "" {
		t.Fatalf("carol's capabilities: %v", caps.body)
	}
	v.Settings.PrimeEditor = false
	if _, err := o.app.Office.SetAdmin(ctx, v.Settings); err != nil {
		t.Fatal(err)
	}
	if caps := must(t, ca.do("GET", "/api/v1/office/capabilities", nil), 200); caps.body["prime"] != false {
		t.Fatalf("carol's capabilities with the switch off: %v", caps.body)
	}
}

// TestOfficeCopyNames: what is typed in Save Copy as becomes a name Files
// takes, since the engine cannot say what is wrong with one.
func TestOfficeCopyNames(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/notes.docx", "notes")
	token, _ := o.open(t, al, id, "edit")
	long := strings.Repeat("a", 240)
	for _, c := range []struct{ typed, want string }{
		// Spaces only, as UTF-7 may write them ("+ACAAIA-" is two).
		{"+ACAAIA-.pdf", "notes.pdf"},
		{"a/b:c*?.pdf", "a-b:c*?.pdf"},
		{"a+AFw-b.pdf", "a-b.pdf"},
		{"+ACA-plan +ACA-.pdf", "plan.pdf"},
		{strings.Repeat("a", 260) + ".pdf", long + ".pdf"},
		// Taken: the number still fits.
		{strings.Repeat("a", 261) + ".pdf", long + " (2).pdf"},
		// Cut between letters, never inside one (é is two bytes).
		{"b" + strings.Repeat("+AOk-", 130) + ".pdf", "b" + strings.Repeat("é", 119) + ".pdf"},
	} {
		r := wantStatus(t, c.typed, o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-SuggestedTarget": c.typed}, []byte("%PDF")), 200).json()
		if r["Name"] != c.want {
			t.Errorf("%q became %q, want %q", c.typed, r["Name"], c.want)
		}
	}
}

// TestOfficeSaveAsAndRename: PutRelativeFile with suggested and exact
// names, and RenameFile keeping the extension and the lock.
func TestOfficeSaveAsAndRename(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/D"}), 201)
	id := upload(t, al, "/D/notes.docx", "notes")
	token, _ := o.open(t, al, id, "edit")

	r := wantStatus(t, "PutRelative extension", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-SuggestedTarget": ".pdf"}, []byte("%PDF")), 200).json()
	if r["Name"] != "notes.pdf" || !strings.Contains(r["Url"].(string), "/api/v1/wopi/files/") || !strings.Contains(r["Url"].(string), "access_token=") {
		t.Fatalf("PutRelative: %v", r)
	}
	r = wantStatus(t, "PutRelative suggested taken", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-SuggestedTarget": "notes.pdf"}, []byte("%PDF2")), 200).json()
	if r["Name"] != "notes (2).pdf" {
		t.Fatalf("PutRelative second: %v", r["Name"])
	}
	// UTF-7 names: "Café.docx" is Caf+AOk-.docx.
	r = wantStatus(t, "PutRelative UTF-7", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-RelativeTarget": "Caf+AOk-.docx"}, []byte("c")), 200).json()
	if r["Name"] != "Café.docx" {
		t.Fatalf("UTF-7 name: %v", r["Name"])
	}
	c := wantStatus(t, "PutRelative exact taken", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-RelativeTarget": "notes.pdf"}, []byte("x")), 409)
	if c.header.Get("X-WOPI-ValidRelativeTarget") == "" {
		t.Fatal("no valid target suggested")
	}
	wantStatus(t, "PutRelative overwrite", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE",
		"X-WOPI-RelativeTarget": "notes.pdf", "X-WOPI-OverwriteRelativeTarget": "true"}, []byte("%PDF3")), 200)
	wantStatus(t, "PutRelative both", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE",
		"X-WOPI-RelativeTarget": "a.docx", "X-WOPI-SuggestedTarget": "b.docx"}, []byte("x")), 400)
	wantStatus(t, "PutRelative bad name", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-RelativeTarget": "a/b.docx"}, []byte("x")), 400)

	// Rename with the lock held: the name changes, the lock follows.
	wantStatus(t, "LOCK", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "R"}, nil), 200)
	wantStatus(t, "Rename wrong lock", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "RENAME_FILE", "X-WOPI-Lock": "X", "X-WOPI-RequestedName": "minutes"}, nil), 409)
	rn := wantStatus(t, "Rename", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "RENAME_FILE", "X-WOPI-Lock": "R", "X-WOPI-RequestedName": "minutes"}, nil), 200).json()
	if rn["Name"] != "minutes" {
		t.Fatalf("rename answer: %v", rn)
	}
	info := wantStatus(t, "CheckFileInfo after rename", o.wopi(t, "GET", id, "", token, nil, nil), 200).json()
	if info["BaseFileName"] != "minutes.docx" {
		t.Fatalf("renamed to %v", info["BaseFileName"])
	}
	if res, _ := al.raw("PUT", "/api/v1/files/content?path="+q("/D/minutes.docx"), strings.NewReader("x"), nil); res.StatusCode != 423 {
		t.Fatalf("the lock did not follow the rename: %d", res.StatusCode)
	}
	wantStatus(t, "save after rename", o.wopi(t, "POST", id, "/contents", token, map[string]string{"X-WOPI-Lock": "R"}, []byte("renamed")), 200)
	wantStatus(t, "Rename taken", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "RENAME_FILE", "X-WOPI-Lock": "R", "X-WOPI-RequestedName": "notes (2)"}, nil), 200)
	wantStatus(t, "Rename to an existing name", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "RENAME_FILE", "X-WOPI-Lock": "R", "X-WOPI-RequestedName": "Café"}, nil), 400)
	wantStatus(t, "Rename bad", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "RENAME_FILE", "X-WOPI-Lock": "R", "X-WOPI-RequestedName": "a/b"}, nil), 400)
}

// TestOfficeHideDownload: a link that hides the download gives the editor
// no download, export or print, and no watermark; another link to the same
// file, and the people with rights of their own on it, keep them.
func TestOfficeHideDownload(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	al, visitor := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/memo.docx", "memo")
	check := func(what string, sess map[string]any, hidden bool) {
		t.Helper()
		f := sess["fields"].(map[string]any)
		cfg := f["docs_api_config"].(string)
		if sess["secure"] != false || strings.Contains(cfg, `"watermark"`) {
			t.Errorf("%s: secure view: %v %s", what, sess["secure"], cfg)
		}
		if strings.Contains(cfg, `"download":false`) != hidden || strings.Contains(cfg, `"print":false`) != hidden {
			t.Errorf("%s: permissions: %s", what, cfg)
		}
		info := wantStatus(t, what, o.wopi(t, "GET", id, "", f["access_token"].(string), nil, nil), 200).json()
		for _, k := range []string{"DisablePrint", "HidePrintOption", "DisableExport", "HideExportOption"} {
			if (info[k] == true) != hidden {
				t.Errorf("%s: %s is %v", what, k, info[k])
			}
		}
		if info["DisableCopy"] != nil {
			t.Errorf("%s: copying is off", what)
		}
	}
	for _, hide := range []bool{true, false} {
		for perm, mode := range map[int]string{1: "view", 3: "edit"} {
			l := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": perm, "hideDownload": hide}), 201)
			s := must(t, visitor.do("POST", "/api/v1/public/"+l.body["token"].(string)+"/office/open", map[string]any{"mode": mode, "path": "/", "visitor": "visitor-123456", "name": "Ann"}), 200)
			check(fmt.Sprintf("a link to %s, hidden %v", mode, hide), s.body, hide)
		}
	}
	_, sess := o.open(t, al, id, "edit")
	check("the owner", sess, false)
}

// meanwhile is a body during whose reading something else happens, once.
type meanwhile struct {
	io.Reader
	do func()
}

func (m *meanwhile) Read(p []byte) (int, error) {
	if m.do != nil {
		m.do()
		m.do = nil
	}
	return m.Reader.Read(p)
}

// TestOfficeCopiesAtOnce: a copy never takes the place of a file made under
// its name while it was being saved.
func TestOfficeCopiesAtOnce(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/notes.docx", "notes")
	token, _ := o.open(t, al, id, "edit")
	a, err := o.app.Office.Authorize(t.Context(), office.Request{FileID: id, Token: token, IP: netip.MustParseAddr("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	r, err := o.app.Office.PutRelative(t.Context(), a, office.RelativeRequest{Suggested: "notes.pdf", Size: 6,
		Body: &meanwhile{strings.NewReader("second"), func() { upload(t, al, "/notes.pdf", "first") }}})
	if err != nil || r.Status != 409 {
		t.Fatalf("the second copy: %d, %v", r.Status, err)
	}
	if _, b := al.raw("GET", "/api/v1/files/content?path="+q("/notes.pdf"), nil, nil); string(b) != "first" {
		t.Fatalf("the first copy is now %q", b)
	}
}

// TestOfficePublicLinks: a link opens its document read only or editable
// as the link allows; the visitor is named a guest and cannot share or
// rename.
func TestOfficePublicLinks(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/memo.docx", "memo")
	ro := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": 1}), 201)
	rw := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": 3}), 201)
	visitor := o.client()
	openLink := func(token, mode string) resp {
		return visitor.do("POST", "/api/v1/public/"+token+"/office/open", map[string]any{"mode": mode, "path": "/", "visitor": "visitor-123456", "name": "Ann"})
	}
	pub := must(t, visitor.do("GET", "/api/v1/public/"+ro.body["token"].(string), nil), 200)
	if office := pub.body["office"].([]any); len(office) == 0 || pub.body["officeEdit"] != false {
		t.Fatalf("public share's office: %v %v", pub.body["office"], pub.body["officeEdit"])
	}
	s := must(t, openLink(ro.body["token"].(string), "edit"), 200)
	if s.body["mode"] != "view" || s.body["path"] != "" {
		t.Fatalf("read-only link: %v", s.body)
	}
	// A link's visitor has no library: References is off for them, and no
	// Zotero key is anyone's to hand on.
	if cfg := s.body["fields"].(map[string]any)["docs_api_config"].(string); !strings.Contains(cfg, `"asc.{8D3C5B2A-1F4E-4A6B-9C7D-2E5F8A1B3C4D}":{"off":true}`) || strings.Contains(cfg, "apiKey") {
		t.Fatalf("a visitor's add-ins: %s", cfg)
	}
	tok := s.body["fields"].(map[string]any)["access_token"].(string)
	info := wantStatus(t, "link CheckFileInfo", o.wopi(t, "GET", id, "", tok, nil, nil), 200).json()
	if info["BaseFileName"] != "memo.docx" || info["UserCanWrite"] != false || info["UserFriendlyName"] != "Ann (guest)" ||
		info["FileSharingPostMessage"] != false || info["FileVersionPostMessage"] != false || info["UserId"] != fmt.Sprintf("link-%d-visitor-123456", int64(ro.body["id"].(float64))) {
		t.Fatalf("read-only link info: %v", info)
	}
	s = must(t, openLink(rw.body["token"].(string), "edit"), 200)
	if s.body["mode"] != "edit" {
		t.Fatalf("editable link: %v", s.body["mode"])
	}
	tok = s.body["fields"].(map[string]any)["access_token"].(string)
	info = wantStatus(t, "editable link CheckFileInfo", o.wopi(t, "GET", id, "", tok, nil, nil), 200).json()
	if info["UserCanWrite"] != true || info["UserCanRename"] != false || info["UserCanNotWriteRelative"] != true {
		t.Fatalf("editable link info: %v", info)
	}
	wantStatus(t, "link LOCK", o.wopi(t, "POST", id, "", tok, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "P"}, nil), 200)
	wantStatus(t, "link save", o.wopi(t, "POST", id, "/contents", tok, map[string]string{"X-WOPI-Lock": "P"}, []byte("edited by a visitor")), 200)
	wantStatus(t, "link UNLOCK", o.wopi(t, "POST", id, "", tok, map[string]string{"X-WOPI-Override": "UNLOCK", "X-WOPI-Lock": "P"}, nil), 200)
	if res, b := al.raw("GET", "/api/v1/files/content?path="+q("/memo.docx"), nil, nil); res.StatusCode != 200 || string(b) != "edited by a visitor" {
		t.Fatalf("owner sees: %d %q", res.StatusCode, b)
	}
	// Deleting the link ends the visitor's editor.
	must(t, al.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", int64(rw.body["id"].(float64))), nil), 204)
	wantStatus(t, "deleted link", o.wopi(t, "GET", id, "", tok, nil, nil), 404)
	must(t, visitor.do("POST", "/api/v1/public/nosuchtoken1/office/open", map[string]any{"mode": "view", "visitor": "visitor-123456"}), 404)
}

// TestOfficeNewDocuments: blank documents in the default format, shared
// templates, and the admin settings that shape them.
func TestOfficeNewDocuments(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("root", true, "user")
	o.user("alice", false, "user")
	admin, al := o.client(), o.client()
	must(t, admin.signin("root", pw), 200)
	must(t, al.signin("alice", pw), 200)

	n := must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "document", "name": "Letter"}), 201)
	if n.body["name"] != "Letter.docx" || n.body["size"].(float64) < 1000 {
		t.Fatalf("new document: %v", n.body)
	}
	n = must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "document", "name": "Letter.docx"}), 201)
	if n.body["name"] != "Letter (2).docx" {
		t.Fatalf("second new document: %v", n.body["name"])
	}
	for kind, want := range map[string]string{"spreadsheet": "Sheet.xlsx", "presentation": "Sheet.pptx"} {
		if n := must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": kind, "name": "Sheet"}), 201); n.body["name"] != want {
			t.Fatalf("new %s: %v", kind, n.body["name"])
		}
	}
	must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "drawing", "name": "x"}), 422)

	// The admins switch to OpenDocument.
	v := must(t, admin.do("GET", "/api/v1/admin/office", nil), 200)
	set := v.body["settings"].(map[string]any)
	set["defaultFormat"] = "odf"
	must(t, admin.do("PUT", "/api/v1/admin/office", set), 200)
	time.Sleep(2100 * time.Millisecond)
	if n := must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "spreadsheet", "name": "Budget"}), 201); n.body["name"] != "Budget.ods" {
		t.Fatalf("ODF spreadsheet: %v", n.body["name"])
	}

	// A shared template.
	tpl, _ := blankDocx(t, al)
	res, b := admin.raw("POST", "/api/v1/admin/office/templates?name="+q("Minutes.docx"), bytes.NewReader(tpl), nil)
	if res.StatusCode != 201 {
		t.Fatalf("template upload: %d %s", res.StatusCode, b)
	}
	var tm map[string]any
	_ = json.Unmarshal(b, &tm)
	if res, _ := admin.raw("POST", "/api/v1/admin/office/templates?name="+q("x.exe"), strings.NewReader("MZ"), nil); res.StatusCode != 422 {
		t.Fatalf("a bad template: %d", res.StatusCode)
	}
	if res, _ := al.raw("POST", "/api/v1/admin/office/templates?name="+q("y.docx"), bytes.NewReader(tpl), nil); res.StatusCode != 403 {
		t.Fatalf("a member uploading a template: %d", res.StatusCode)
	}
	list := must(t, al.do("GET", "/api/v1/office/templates", nil), 200)
	if l := list.body["templates"].([]any); len(l) != 1 || l[0].(map[string]any)["kind"] != "document" {
		t.Fatalf("templates: %v", list.body)
	}
	n = must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "document", "name": "From template", "templateId": tm["id"]}), 201)
	if n.body["name"] != "From template.docx" || n.body["size"].(float64) != float64(len(tpl)) {
		t.Fatalf("from template: %v", n.body)
	}
	must(t, al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "spreadsheet", "name": "x", "templateId": tm["id"]}), 422)
	must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/office/templates/%d", int64(tm["id"].(float64))), nil), 204)

	// Switched off: nothing opens or is made, refused as every app that is
	// off is (internal/appswitch).
	set["enabled"] = false
	must(t, admin.do("PUT", "/api/v1/admin/office", set), 200)
	time.Sleep(2100 * time.Millisecond)
	if r := al.do("POST", "/api/v1/office/new", map[string]any{"folder": "/", "kind": "document", "name": "Off"}); r.status != 403 || r.code() != "app_off" {
		t.Fatalf("office off: %d %s", r.status, r.raw)
	}
}

// blankDocx reads the blank document Hearth made for alice.
func blankDocx(t *testing.T, c *client) ([]byte, string) {
	t.Helper()
	res, b := c.raw("GET", "/api/v1/files/content?path="+q("/Letter.docx"), nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("read blank: %d", res.StatusCode)
	}
	return b, "Letter.docx"
}

// TestOfficeSettings: the admins' validation, the personal settings with
// their sealed secrets, and secure view in CheckFileInfo and the open
// request.
func TestOfficeSettings(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("root", true, "user")
	o.user("alice", false, "user")
	admin, al := o.client(), o.client()
	must(t, admin.signin("root", pw), 200)
	must(t, al.signin("alice", pw), 200)
	v := must(t, admin.do("GET", "/api/v1/admin/office", nil), 200)
	if st := v.body["status"].(map[string]any); st["ready"] != true || st["signed"] != false {
		t.Fatalf("status: %v", st)
	}
	set := v.body["settings"].(map[string]any)
	bad := func(field string, val any) {
		t.Helper()
		c := map[string]any{}
		for k, v := range set {
			c[k] = v
		}
		c[field] = val
		if r := admin.do("PUT", "/api/v1/admin/office", c); r.status != 422 {
			t.Fatalf("%s=%v accepted: %d %s", field, val, r.status, r.raw)
		}
	}
	bad("wopiUrl", "ftp://x")
	bad("wopiAllow", []string{"not a network"})
	bad("extensions", []string{"exe"})
	bad("watermark", map[string]any{"enabled": true, "text": " ", "groupIds": []int64{}, "tagIds": []int64{}})

	// Secure view for read-only documents.
	set["watermark"] = map[string]any{"enabled": true, "text": "{user} {date}", "readOnly": true, "groupIds": []int64{}, "tagIds": []int64{}}
	must(t, admin.do("PUT", "/api/v1/admin/office", set), 200)
	time.Sleep(2100 * time.Millisecond)
	id := upload(t, al, "/secret.docx", "s")
	tEdit, sEdit := o.open(t, al, id, "edit")
	if sEdit["secure"] != false {
		t.Fatal("secure view while editing")
	}
	if info := o.wopi(t, "GET", id, "", tEdit, nil, nil).json(); info["DisablePrint"] != nil {
		t.Fatalf("secure view while editing: %v", info)
	}
	tView, sView := o.open(t, al, id, "view")
	cfg := sView["fields"].(map[string]any)["docs_api_config"].(string)
	if sView["secure"] != true || !strings.Contains(cfg, `"watermark"`) || !strings.Contains(cfg, `"download":false`) {
		t.Fatalf("secure view open: %v %s", sView["secure"], cfg)
	}
	info := o.wopi(t, "GET", id, "", tView, nil, nil).json()
	if !strings.Contains(cfg, `"text":"alice 20`) || info["DisablePrint"] != true || info["DisableExport"] != true {
		t.Fatalf("secure view CheckFileInfo: %v", info)
	}

	// OfficePersonal settings: secrets are sealed and only said to be set.
	p := must(t, al.do("PUT", "/api/v1/me/office", map[string]any{"interface": "compact", "theme": "dark", "zoteroKey": "zk-123"}), 200)
	if p.body["zoteroSet"] != true || strings.Contains(string(p.raw), "zk-123") || p.body["interface"] != "compact" {
		t.Fatalf("personal: %s", p.raw)
	}
	must(t, al.do("PUT", "/api/v1/me/office", map[string]any{"interface": "compact", "theme": "dark", "signCert": "nope", "signKey": "nope"}), 422)
	_, s := o.open(t, al, id, "edit")
	cfg = s["fields"].(map[string]any)["docs_api_config"].(string)
	if !strings.Contains(cfg, `"compactToolbar":true`) || !strings.Contains(cfg, "theme-hearth-dark") {
		t.Fatalf("personal settings not sent: %s", cfg)
	}
	// The add-ins: References started and given Hearth's origin, the Zotero
	// plugin the person's own key (in their own open request only), the
	// assistant told it is off.
	var api struct {
		EditorConfig struct {
			Plugins struct {
				Autostart []string                  `json:"autostart"`
				Options   map[string]map[string]any `json:"options"`
			} `json:"plugins"`
		} `json:"editorConfig"`
	}
	if err := json.Unmarshal([]byte(cfg), &api); err != nil {
		t.Fatal(err)
	}
	pl := api.EditorConfig.Plugins
	// The Thesaurus (offline) and References start; the AI Tools,
	// Spelling and grammar (no LanguageTool here) and Speech input (no
	// model proxy here) are told they are off.
	if len(pl.Autostart) != 2 || pl.Autostart[0] != "asc.{6E0B4F2D-7C1A-4E93-B8D5-2F4A9C3E1B70}" ||
		pl.Autostart[1] != "asc.{8D3C5B2A-1F4E-4A6B-9C7D-2E5F8A1B3C4D}" ||
		pl.Options["asc.{A4C2E8F1-3B5D-4F7A-9E6C-1D8B2A5F3C90}"]["off"] != true ||
		pl.Options["asc.{C7D3A1B9-5E2F-4C8A-B6D4-9F1E3A7C5B28}"]["off"] != true ||
		pl.Options["asc.{8D3C5B2A-1F4E-4A6B-9C7D-2E5F8A1B3C4D}"]["hearthOrigin"] != o.base ||
		pl.Options["asc.{BFC5D5C6-89DE-4168-9565-ABD8D1E48711}"]["apiKey"] != "zk-123" ||
		pl.Options["asc.{3F6A1C9E-52B7-4D0A-8E4B-7A1D9C0F2B61}"]["off"] != true {
		t.Fatalf("add-ins: %+v", pl)
	}
	var row struct{ Z []byte }
	if err := o.app.Pool.QueryRow(context.Background(), "SELECT zotero_key FROM user_office").Scan(&row.Z); err != nil || bytes.Contains(row.Z, []byte("zk-123")) {
		t.Fatalf("zotero key stored in the clear (%v)", err)
	}
}

// TestOfficeAssistant: the editor's AI Tools start with the document
// while the admins have the assistant on. The switch and the model are the
// Copilot's settings, shown on the Office screen.
func TestOfficeAssistant(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"model_name":"ds-deepseek-v4.1-flash","model_info":{"mode":"chat"}}]}`)
	}))
	defer llm.Close()
	o := newOfficeEnv(t, false, func(c *config.Config) {
		c.LiteLLM = config.LiteLLM{URL: llm.URL, Key: "litellm-secret"}
	})
	ctx := context.Background()
	if v, _ := o.app.Office.Admin(ctx); !v.Status.AssistantPossible || v.Status.Assistant {
		t.Fatalf("with LiteLLM, before the switch: %+v", v.Status)
	}
	if _, err := o.app.Copilot.SetAdmin(ctx, copilot.CopilotAdmin{Enabled: true, Office: true, Model: "ds-deepseek-v4.1-flash"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := o.app.Office.Admin(ctx); !v.Status.Assistant || v.Status.AssistantModel != "ds-deepseek-v4.1-flash" {
		t.Fatalf("the Office screen does not show the shared settings: %+v", v.Status)
	}
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/a.docx", "a")
	_, sess := o.open(t, al, id, "edit")
	if !strings.Contains(sess["fields"].(map[string]any)["docs_api_config"].(string), "3F6A1C9E-52B7-4D0A-8E4B-7A1D9C0F2B61") {
		t.Fatal("the assistant is not started with the document")
	}
}

// TestOfficeStandby: what keeping an editor ready needs, for a signed-in
// person only, for a type the engine edits: the edit page without a file
// (the phone editor's when asked) and the settings an open of such a file
// posts (the dark theme when the page is dark and the person follows
// Hearth's); never a token.
func TestOfficeStandby(t *testing.T) {
	o := newOfficeEnv(t, true)
	o.user("alice", false, "user")
	alice := o.client()
	must(t, alice.signin("alice", pw), 200)

	r := must(t, alice.do("POST", "/api/v1/office/standby", map[string]any{"ext": "DOCX"}), 200)
	action, cfg := r.body["action"].(string), r.body["config"].(string)
	if !strings.HasPrefix(action, "https://office.example/hosting/wopi/word/edit") || strings.Contains(action, "WOPISrc") ||
		strings.Contains(action, "<") || r.body["engineOrigin"] != "https://office.example" {
		t.Fatalf("standby: %v", r.body)
	}
	if !strings.Contains(cfg, "theme-hearth-light") || !strings.Contains(cfg, `"forcesave":true`) || strings.Contains(cfg, "access_token") {
		t.Fatalf("config: %s", cfg)
	}
	// The same settings an open posts.
	id := upload(t, alice, "/a.docx", "x")
	_, sess := o.open(t, alice, id, "edit")
	if got := sess["fields"].(map[string]any)["docs_api_config"].(string); got != cfg {
		t.Fatalf("open posts %s, standby has %s", got, cfg)
	}
	dark := must(t, alice.do("POST", "/api/v1/office/standby", map[string]any{"ext": "xlsx", "dark": true}), 200)
	// (The fake engine's discovery opens every type at the word action.)
	if !strings.Contains(dark.body["action"].(string), "/edit") || !strings.Contains(dark.body["config"].(string), "theme-hearth-dark") {
		t.Fatalf("dark sheet: %v", dark.body)
	}
	// A phone (Hearth's native apps): the phone editor's page, as an open
	// with phone gets; the same settings.
	phone := must(t, alice.do("POST", "/api/v1/office/standby", map[string]any{"ext": "docx", "phone": true}), 200)
	if !strings.Contains(phone.body["action"].(string), "mobile=1") || phone.body["config"] != cfg {
		t.Fatalf("phone: %v", phone.body)
	}
	if strings.Contains(action, "mobile=1") {
		t.Fatalf("a computer's standby has the phone editor: %s", action)
	}
	if r := alice.do("POST", "/api/v1/office/standby", map[string]any{"ext": "exe"}); r.status < 400 || r.status >= 500 {
		t.Fatalf("an unknown type: %d", r.status)
	}
	if r := o.client().do("POST", "/api/v1/office/standby", map[string]any{"ext": "docx"}); r.status != 401 {
		t.Fatalf("signed out: %d", r.status)
	}
}

// TestOfficeOpenInApp: an open from Hearth's native apps (app) tells the
// engine to leave the file's name out of its own header
// (customization.toolbarHideFileName), since the app's bar already shows
// it; an open from a browser, and the editor kept ready, keep the name.
func TestOfficeOpenInApp(t *testing.T) {
	o := newOfficeEnv(t, true)
	o.user("alice", false, "user")
	alice := o.client()
	must(t, alice.signin("alice", pw), 200)
	id := upload(t, alice, "/a.docx", "x")

	const hide = `"toolbarHideFileName":true`
	for _, mode := range []string{"edit", "view"} {
		r := must(t, alice.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": mode, "phone": true, "app": true}), 200)
		if cfg := r.body["fields"].(map[string]any)["docs_api_config"].(string); !strings.Contains(cfg, hide) {
			t.Fatalf("%s in the app: the engine's header keeps the name: %s", mode, cfg)
		}
	}
	r := must(t, alice.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "edit", "phone": true}), 200)
	if cfg := r.body["fields"].(map[string]any)["docs_api_config"].(string); strings.Contains(cfg, "toolbarHideFileName") {
		t.Fatalf("a phone's browser loses the name: %s", cfg)
	}
	s := must(t, alice.do("POST", "/api/v1/office/standby", map[string]any{"ext": "docx", "phone": true}), 200)
	if strings.Contains(s.body["config"].(string), "toolbarHideFileName") {
		t.Fatalf("the editor kept ready has the app's setting: %s", s.body["config"])
	}
}
