package mailsrc

// Test doubles: an in-memory JMAP account and a LiteLLM whose vectors are
// a bag of words, so mail about the same thing is close and a test can
// say which mail a search must find.

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/jmap"
)

// fakeMail is one account of a JMAP server, newest mail first in its ids.
type fakeMail struct {
	mu       sync.Mutex
	acct     string
	username string
	state    int
	emails   map[string]jmap.Email
	order    []string // newest first
	// log[i] is what changed to reach state i+1.
	log     []change
	forget  bool // answer the next Email/changes with cannotCalculateChanges
	queries atomic.Int32
	// midway happens once, after the next page of a listing is answered.
	midway func()
	// gets counts Email/get requests (reading for the index; batch.go).
	gets atomic.Int32
	// blobs are the files' bytes by blob id; downloads counts fetches.
	blobs     map[string]string
	downloads atomic.Int32
}

type change struct{ created, destroyed []string }

func newFakeMail(acct string) *fakeMail {
	return &fakeMail{acct: acct, username: acct + "@example.org", emails: map[string]jmap.Email{}}
}

// add delivers a mail from Ann: it becomes the newest.
func (f *fakeMail) add(id, subject, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.put(id, subject, body)
}

// put is add for who holds the lock (midway).
func (f *fakeMail) put(id, subject, body string) {
	f.emails[id] = jmap.Email{ID: id, Subject: subject, From: []jmap.Address{{Name: "Ann", Email: "Ann@example.org"}},
		To:         []jmap.Address{{Email: f.username}},
		ReceivedAt: "2026-11-20T10:00:00Z", TextBody: []jmap.BodyPart{{PartID: "1", Type: "text/plain"}},
		BodyValues: map[string]jmap.BodyValue{"1": {Value: body}}}
	f.order = append([]string{id}, f.order...)
	f.log = append(f.log, change{created: []string{id}})
	f.state++
}

// attach gives a mail a file; inBody puts it between the paragraphs, as an
// iPhone sends a photo.
func (f *fakeMail) attach(id, part, name, typ, data string, inBody bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blobs == nil {
		f.blobs = map[string]string{}
	}
	blob := id + "~" + part
	f.blobs[blob] = data
	e := f.emails[id]
	p := jmap.BodyPart{PartID: part, BlobID: blob, Name: name, Type: typ, Size: int64(len(data))}
	if inBody {
		e.TextBody, e.HTMLBody = append(e.TextBody, p), append(e.HTMLBody, p)
	} else {
		p.Disposition = "attachment"
		e.Attachments = append(e.Attachments, p)
	}
	f.emails[id] = e
}

func (f *fakeMail) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.emails, id)
	f.order = slices.DeleteFunc(f.order, func(x string) bool { return x == id })
	f.log = append(f.log, change{destroyed: []string{id}})
	f.state++
}

func (f *fakeMail) Session(context.Context) (*jmap.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &jmap.Session{Username: f.username, PrimaryAccounts: map[string]string{jmap.CapMail: f.acct}}, nil
}

func (f *fakeMail) Do(_ context.Context, body []byte) ([]byte, error) {
	var req jmap.Request
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out jmap.Response
	for _, c := range req.MethodCalls {
		var a map[string]any
		_ = json.Unmarshal(c.Args, &a)
		out.MethodResponses = append(out.MethodResponses, f.answer(c.Name, a, c.ID))
	}
	return json.Marshal(out)
}

func (f *fakeMail) answer(name string, a map[string]any, id string) jmap.Invocation {
	fail := func(t string) jmap.Invocation { return jmap.Call("error", map[string]string{"type": t}, id) }
	if a["accountId"] != f.acct {
		return fail("accountNotFound")
	}
	state := strconv.Itoa(f.state)
	switch name {
	case "Email/get":
		f.gets.Add(1)
		var list []jmap.Email
		for _, x := range a["ids"].([]any) {
			if e, ok := f.emails[x.(string)]; ok {
				list = append(list, e)
			}
		}
		return jmap.Call(name, map[string]any{"state": state, "list": list}, id)
	case "Email/query":
		f.queries.Add(1)
		start := 0
		if anchor, ok := a["anchor"].(string); ok {
			i := slices.Index(f.order, anchor)
			if i < 0 {
				return fail("anchorNotFound")
			}
			start = i + 1
		}
		end := min(start+int(a["limit"].(float64)), len(f.order))
		page := jmap.Call(name, map[string]any{"ids": f.order[start:end], "total": len(f.order)}, id)
		if f.midway != nil {
			f.midway()
			f.midway = nil
		}
		return page
	case "Email/changes":
		if f.forget {
			// Once: the state a client reads afterwards is one the
			// server knows.
			f.forget = false
			return fail("cannotCalculateChanges")
		}
		since, _ := strconv.Atoi(a["sinceState"].(string))
		ch := jmap.Changes{OldState: a["sinceState"].(string), NewState: state, Created: []string{}, Destroyed: []string{}}
		for _, c := range f.log[since:] {
			ch.Created = append(ch.Created, c.created...)
			ch.Destroyed = append(ch.Destroyed, c.destroyed...)
		}
		return jmap.Call(name, ch, id)
	}
	return fail("unknownMethod")
}

func (f *fakeMail) Upload(context.Context, string, string, io.Reader) (jmap.Blob, error) {
	return jmap.Blob{}, errors.New("read-only")
}
func (f *fakeMail) Download(_ context.Context, acct, blob string) (io.ReadCloser, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.blobs[blob]
	if !ok || acct != f.acct {
		return nil, "", errors.New("no such blob")
	}
	f.downloads.Add(1)
	return io.NopCloser(strings.NewReader(data)), "application/octet-stream", nil
}
func (f *fakeMail) Watch(context.Context, []string, func(jmap.StateChange)) error {
	return jmap.ErrNoPush
}
func (f *fakeMail) Close() error { return nil }

// fakeAccounts is the provider, as internal/mailapp is: the indexed
// accounts from the database's own rule, and their Conns.
type fakeAccounts struct {
	q     *store.Queries
	conns map[int64]jmap.Conn
}

func (f *fakeAccounts) Indexed(ctx context.Context) ([]Account, error) {
	rows, err := f.q.SemanticMailAccounts(ctx)
	out := make([]Account, len(rows))
	for i, r := range rows {
		out[i] = Account{UserID: r.UserID, AccountID: r.ID}
	}
	return out, err
}

func (f *fakeAccounts) Open(_ context.Context, id int64) (jmap.Conn, error) {
	c, ok := f.conns[id]
	if !ok {
		return nil, errors.New("no such account")
	}
	return c, nil
}

// dims is the fake model's vector size.
const dims = 64

// bagOfWords is the fake model: each word of four letters or more adds
// to one dimension, normalised. Header words (Subject, From) are left out
// so mails are near only by what they say.
func bagOfWords(text string) []float32 {
	v := make([]float32, dims)
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return r < 'a' || r > 'z' }) {
		if len(w) < 4 || w == "subject" || w == "from" || w == "example" {
			continue
		}
		h := fnv.New32a()
		h.Write([]byte(w))
		v[h.Sum32()%dims]++
	}
	var n float64
	for _, x := range v {
		n += float64(x * x)
	}
	if n == 0 {
		v[0] = 1
		return v
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(n))
	}
	return v
}

// fakeLiteLLM answers /model/info (model "bge" is an embedding model,
// "chat" is not) and /v1/embeddings with bag-of-words vectors, counting
// the texts embedded. down makes it answer 502.
type fakeLiteLLM struct {
	srv   *httptest.Server
	texts atomic.Int32
	calls atomic.Int32
	down  atomic.Bool
}

func newFakeLiteLLM(t *testing.T) *fakeLiteLLM {
	f := &fakeLiteLLM{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.Header.Get("Authorization") != "Bearer key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"bge","model_info":{"mode":"embedding"}},{"model_name":"chat","model_info":{"mode":"chat"}}]}`))
		case "/v1/embeddings":
			f.calls.Add(1)
			var req struct {
				Model string   `json:"model"`
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Model != "bge" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.texts.Add(int32(len(req.Input)))
			type d struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			}
			out := []d{}
			// Backwards, to prove the client orders by index.
			for i := len(req.Input) - 1; i >= 0; i-- {
				out = append(out, d{i, bagOfWords(req.Input[i])})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": out})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}
