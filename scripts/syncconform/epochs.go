package main

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// epochWrites is 8.1's epoch on every write (changelog (l), feature
// `epoch-writes`), with a second device of its own, so that the run's
// device stays one that never sends the header (a client built before
// the feature) and is seen to write as before:
//
//   - a malformed header: 400 bad_request;
//   - every write on an epoch that is not the storage's (the folder, a
//     create, a replace, a change of mtime, a move, a copy, a delete, an
//     upload's start and finish, a block upload's start and finish):
//     412 epoch, and the entry is as it was;
//   - the same writes on the present epoch: made;
//   - having sent it, the device is held to it (428 with
//     `details.condition` epoch); the run's device is not;
//   - with --sharer, changelog (m)'s C1: a storage the write touches
//     whose epoch was not named is judged by its ordinary conditions
//     (unnamedStorage);
//   - on a throwaway server (--epoch-cmd): a replace planned before new
//     epochs and sent after them is refused and the file keeps its
//     content; on the new epoch it is made.
//
// It works in a folder of its own, removed at the end with the device.
func (r *run) epochWrites(m map[string]any) {
	sync := "/api/v1/sync"
	first := r.token
	defer func() { r.token = first }()
	g, v, _ := r.startGrant("syncconform epochs", "browser")
	r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{})
	p := r.poll(g, v)
	tok, _ := p.body["token"].(string)
	dev, _ := p.body["device"].(map[string]any)
	if !r.check("8.1", "a device for the epochs' checks", p.status == 200 && tok != "" && dev != nil, p) {
		return
	}
	defer r.web("DELETE", "/api/v1/security/devices/"+fmt.Sprint(dev["id"]), nil)
	r.token = tok
	epoch := r.homeEpoch()
	stale := "e_" + strings.Repeat("0", 32)
	root := str(m, "root")
	stamp := time.Now().UnixNano()
	dirName := fmt.Sprintf("syncconform-e-%d", stamp)
	// with sends q with the epoch header ep ("" leaves it out).
	with := func(ep string, q req) answer {
		h := map[string]string{}
		for k, val := range q.header {
			h[k] = val
		}
		if ep != "" {
			h["X-Hearth-Epoch"] = ep
		}
		q.header = h
		return r.do(q)
	}
	create := func(ep, parent, name string, body []byte) answer {
		return with(ep, req{method: "PUT", path: sync + "/files?parent=" + parent + "&name=" + name, body: body, header: map[string]string{
			"If-None-Match": "*", "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(time.Now().UnixMicro(), 10)}})
	}
	replace := func(ep string, f map[string]any, body []byte) answer {
		return with(ep, req{method: "PUT", path: sync + "/files/" + str(f, "id") + "/content", body: body, header: map[string]string{
			"If-Match": `"` + str(f, "etag") + `"`, "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(time.Now().UnixMicro(), 10)}})
	}
	entry := func(id string) map[string]any { return entryOf(r.do(req{method: "GET", path: sync + "/files/" + id})) }
	refused := func(what string, a answer) {
		r.check("8.1", what+" on an epoch that is not the storage's: 412 epoch", a.status == 412 && a.code() == "epoch", a)
	}

	a := with(epoch, req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": root, "name": dirName}})
	if !r.check("8.1", "a folder made on the present epoch", a.status == 201, a) {
		return
	}
	defer r.dav("DELETE", "/"+dirName, nil, nil)
	dirID := str(entryOf(a), "id")
	a = with(epoch, req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": dirID, "name": "sub"}})
	subID := str(entryOf(a), "id")
	a = create(epoch, dirID, "f.txt", []byte("one"))
	f := entryOf(a)
	r.check("8.1", "a create on the present epoch: 201", a.status == 201, a)

	a = with(epoch, req{method: "POST", path: sync + "/files/" + subID + "/move", body: map[string]any{"parent": dirID, "name": "sub2", "ifSeq": entry(subID)["seq"]}})
	r.check("9.5", "a folder renamed on its number, its storage's epoch named: 200", a.status == 200, a)

	a = create("not an epoch!", dirID, "x.txt", []byte("x"))
	r.check("8.1", "a malformed X-Hearth-Epoch: 400 bad_request", a.status == 400 && a.code() == "bad_request", a)

	refused("a folder", with(stale, req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": dirID, "name": "new"}}))
	refused("a create", create(stale, dirID, "s.txt", []byte("s")))
	refused("a replace", replace(stale, f, []byte("two")))
	refused("a change of mtime", with(stale, req{method: "PATCH", path: sync + "/files/" + str(f, "id"), body: map[string]any{"ifMatch": str(f, "etag"), "mtime": 1700000000000000}}))
	refused("a move", with(stale, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/move", body: map[string]any{"parent": subID, "name": "f.txt", "ifMatch": str(f, "etag")}}))
	refused("a copy", with(stale, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/copy", body: map[string]any{"parent": dirID, "name": "c.txt", "ifHash": str(f, "hash")}}))
	refused("a delete", with(stale, req{method: "DELETE", path: sync + "/files/" + str(f, "id"), header: map[string]string{"If-Match": `"` + str(f, "etag") + `"`}}))
	small := []byte("an upload session of one chunk")
	start := map[string]any{"id": fmt.Sprintf("u_epoch%d", stamp%1e12), "target": map[string]any{"parent": dirID, "name": "u.bin"}, "size": len(small),
		"hash": hashOf(small), "chunkSize": 8 << 20, "mtime": time.Now().UnixMicro(), "ifNoneMatch": "*"}
	refused("an upload's start", with(stale, req{method: "POST", path: sync + "/uploads", body: start}))
	blob := noise(9<<20+77, uint64(stamp))
	man := cut(blob)
	bstart := map[string]any{"id": fmt.Sprintf("b_epoch%d", stamp%1e12), "target": map[string]any{"parent": dirID, "name": "b.bin"}, "manifest": manifestJSON(man),
		"mtime": time.Now().UnixMicro(), "ifNoneMatch": "*"}
	refused("a block upload's start", with(stale, req{method: "POST", path: sync + "/blocks/uploads", body: bstart}))
	now := entry(str(f, "id"))
	r.check("8.1", "after the refusals the file is as it was", str(now, "etag") == str(f, "etag") && now["seq"] == f["seq"], now)

	// Sessions started on the present epoch, finished on another.
	a = with(epoch, req{method: "POST", path: sync + "/uploads", body: start})
	sid := str(upload(a), "id")
	r.check("10.1", "an upload started on the present epoch", a.status == 201, a)
	with(epoch, req{method: "PUT", path: sync + "/uploads/" + sid + "/1", body: small, header: map[string]string{"X-Hearth-Hash": hashOf(small)}})
	refused("an upload's finish", with(stale, req{method: "POST", path: sync + "/uploads/" + sid + "/finish"}))
	a = with(epoch, req{method: "POST", path: sync + "/blocks/uploads", body: bstart})
	bid := str(upload(a), "id")
	r.check("21.5", "a block upload started on the present epoch", a.status == 201, a)
	for _, i := range needOf(a) {
		c := chunkOf(man, blob, i)
		with(epoch, req{method: "PUT", path: sync + "/blocks/uploads/" + bid + "/chunks/" + strconv.Itoa(i), body: c, header: map[string]string{"X-Hearth-Hash": hashOf(c)}})
	}
	refused("a block upload's finish", with(stale, req{method: "POST", path: sync + "/blocks/uploads/" + bid + "/finish"}))

	// The same writes on the present epoch.
	a = with(epoch, req{method: "POST", path: sync + "/uploads/" + sid + "/finish"})
	r.check("8.1", "the upload's finish on the present epoch: 201", a.status == 201, a)
	a = with(epoch, req{method: "POST", path: sync + "/blocks/uploads/" + bid + "/finish"})
	r.check("8.1", "the block upload's finish on the present epoch: 201", a.status == 201, a)
	a = replace(epoch, f, []byte("two"))
	f = entryOf(a)
	r.check("8.1", "a replace on the present epoch: 200", a.status == 200, a)
	a = with(epoch, req{method: "PATCH", path: sync + "/files/" + str(f, "id"), body: map[string]any{"ifMatch": str(f, "etag"), "mtime": 1700000000000000}})
	f = entryOf(a)
	r.check("8.1", "a change of mtime on the present epoch: 200", a.status == 200, a)
	a = with(epoch, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/copy", body: map[string]any{"parent": dirID, "name": "c.txt", "ifHash": str(f, "hash")}})
	r.check("8.1", "a copy on the present epoch: 201", a.status == 201, a)
	a = with(epoch, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/move", body: map[string]any{"parent": subID, "name": "f.txt", "ifMatch": str(f, "etag")}})
	f = entryOf(a)
	r.check("8.1", "a move on the present epoch: 200", a.status == 200, a)
	a = create(epoch, dirID, "d.txt", []byte("d"))
	d := entryOf(a)
	a = with(epoch, req{method: "DELETE", path: sync + "/files/" + str(d, "id"), header: map[string]string{"If-Match": `"` + str(d, "etag") + `"`}})
	r.check("8.1", "a delete on the present epoch: 200", a.status == 200, a)

	a = create("", dirID, "h.txt", []byte("h"))
	r.check("8.1", "having sent the header, a write without it: 428 precondition_required, condition epoch",
		a.status == 428 && a.code() == "precondition_required" && a.details()["condition"] == "epoch", a)
	r.token = first
	a = create("", dirID, "legacy.txt", []byte("legacy"))
	r.check("8.1", "a device that never sent it writes without it as before: 201", a.status == 201, a)
	r.token = tok
	r.unnamedStorage(epoch, dirID, subID, dirName, with)

	if r.epochCmd == "" {
		fmt.Println("skip  8.1    a write planned before new epochs (no --epoch-cmd: not on a live server)")
		return
	}
	base := entry(str(f, "id"))
	out, err := exec.Command("sh", "-c", r.epochCmd).CombinedOutput()
	if !r.check("6.8", "hearth sync new-epoch", err == nil, string(out)) {
		return
	}
	refused("a replace planned before new epochs and sent after", replace(epoch, base, []byte("overwrite")))
	now = entry(str(f, "id"))
	r.check("8.1", "the file keeps the content it had", str(now, "hash") == str(base, "hash") && str(now, "etag") == str(base, "etag"), now)
	fresh := r.homeEpoch()
	a = replace(fresh, base, []byte("after the resync"))
	r.check("8.1", "on the new epoch the replace is made", fresh != epoch && a.status == 200, a)
}

// homeEpoch is the home mount's epoch as the mounts answer gives it.
func (r *run) homeEpoch() string {
	a := r.do(req{method: "GET", path: "/api/v1/sync/mounts"})
	ms, _ := a.body["mounts"].([]any)
	for _, x := range ms {
		if mm, ok := x.(map[string]any); ok && mm["id"] == "home" {
			return str(mm, "epoch")
		}
	}
	return ""
}

// unnamedStorage is changelog (m), the simulator's C1, with a folder the
// second account (--sharer) shares with the run's account: the device
// plans a move inside its home mount while the web moves the same file
// into the share; the device's move, naming home's epoch alone, touches
// the share's storage too, which its plan never read. No restore
// happened: the ordinary 412 with the entry, never 412 epoch. A copy
// whose source is in the share, with home's epoch alone, is judged by its
// ifHash. A stale epoch named beside the present one is still 412 epoch.
func (r *run) unnamedStorage(epoch, dirID, subID, dirName string, with func(string, req) answer) {
	if r.sharer == "" {
		fmt.Println("skip  8.1    a storage the write touches but did not name (no --sharer)")
		return
	}
	sync := "/api/v1/sync"
	o := &run{base: r.base, user: r.sharer, password: r.sharerPassword}
	jar, _ := cookiejar.New(nil)
	o.browser = &http.Client{Jar: jar}
	a := o.web("POST", "/api/v1/auth/signin", map[string]string{"login": o.user, "password": o.password})
	if !r.check("8.1", "the second account signs in in the browser", a.status == 200 && a.body["signedIn"] == true, a) {
		return
	}
	folder := fmt.Sprintf("/syncconform-share-%d", time.Now().UnixNano())
	a = o.web("POST", "/api/v1/files/folder", map[string]string{"path": folder})
	if !r.check("8.1", "the second account makes a folder", a.status == 201, a) {
		return
	}
	defer o.web("DELETE", "/api/v1/files?path="+url.QueryEscape(folder), nil)
	var with0 float64
	people, _ := o.web("GET", "/api/v1/shares/recipients?q="+url.QueryEscape(r.user), nil).body["people"].([]any)
	for _, p := range people {
		if pm, ok := p.(map[string]any); ok && pm["sub"] == r.user {
			with0, _ = pm["id"].(float64)
		}
	}
	a = o.web("POST", "/api/v1/shares", map[string]any{"path": folder, "type": "user", "withId": with0, "permissions": 31})
	// Ids may be above 2^32 (new epochs move the sequences on): no float
	// exponent form.
	sidf, _ := a.body["id"].(float64)
	sid := strconv.FormatFloat(sidf, 'f', -1, 64)
	if !r.check("8.1", "the folder shared with the run's account, all rights", a.status == 201 && with0 != 0, a) {
		return
	}
	defer o.web("DELETE", "/api/v1/shares/"+sid, nil)
	a = r.web("POST", "/api/v1/shares/"+sid+"/place", nil)
	placed, _ := a.body["path"].(string)
	if !r.check("8.1", "the share added to the run's files", a.status == 200 && placed != "", a) {
		return
	}
	var share map[string]any
	ms, _ := r.do(req{method: "GET", path: sync + "/mounts"}).body["mounts"].([]any)
	for _, x := range ms {
		if mm, ok := x.(map[string]any); ok && "/"+strings.TrimPrefix(str(mm, "path"), "/") == placed {
			share = mm
		}
	}
	if !r.check("4", "the share is a mount of its own storage, with its own epoch", share != nil && str(share, "epoch") != epoch, ms) {
		return
	}

	body := []byte("planned in home, moved into the share")
	a = with(epoch, req{method: "PUT", path: sync + "/files?parent=" + dirID + "&name=c1.txt", body: body, header: map[string]string{
		"If-None-Match": "*", "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(time.Now().UnixMicro(), 10)}})
	f := entryOf(a)
	if !r.check("8.1", "a file made in home", a.status == 201, a) {
		return
	}
	a = r.web("POST", "/api/v1/files/move", map[string]any{"from": "/" + dirName + "/c1.txt", "to": placed + "/c1.txt"})
	if !r.check("8.1", "the web moves it into the share", a.status == 200, a) {
		return
	}
	a = with(epoch, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/move", body: map[string]any{"parent": subID, "name": "c1.txt", "ifMatch": str(f, "etag")}})
	ent, _ := a.details()["entry"].(map[string]any)
	r.check("8.1", "C1: the device's move inside home, after the web's into the share, naming home's epoch alone: the ordinary 412 with the entry, not epoch",
		a.status == 412 && a.code() == "precondition" && a.details()["failed"] == "ifMatch" && ent != nil && str(ent, "id") == str(f, "id"), a)
	a = with(epoch, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/copy", body: map[string]any{"parent": dirID, "name": "c1-bad.txt", "ifHash": "sha256:" + strings.Repeat("0", 64)}})
	r.check("8.1", "a copy from the share, its epoch not named, on another hash: the ordinary 412 ifHash",
		a.status == 412 && a.code() == "precondition" && a.details()["failed"] == "ifHash", a)
	a = with(epoch, req{method: "POST", path: sync + "/files/" + str(f, "id") + "/copy", body: map[string]any{"parent": dirID, "name": "c1-copy.txt", "ifHash": str(f, "hash")}})
	r.check("8.1", "a copy from the share, its epoch not named, on its hash: 201", a.status == 201, a)
	a = with(epoch+",e_"+strings.Repeat("0", 32), req{method: "POST", path: sync + "/files/" + str(f, "id") + "/move", body: map[string]any{"parent": subID, "name": "c1.txt", "ifMatch": str(ent, "etag")}})
	r.check("8.1", "a stale epoch named beside the present one: 412 epoch", a.status == 412 && a.code() == "epoch", a)
	a = with(epoch+","+str(share, "epoch"), req{method: "POST", path: sync + "/files/" + str(f, "id") + "/move", body: map[string]any{"parent": subID, "name": "c1.txt", "ifMatch": str(ent, "etag")}})
	r.check("8.1", "planned again on the refusal's entry: the move is made", a.status == 200, a)
}
