package linkfetch

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fileServer is a test server for Save: one file, served with ranges
// (http.ServeContent: Accept-Ranges, ETag, If-Range) or without, and
// faults on demand: answers cut off after some bytes (the connection
// dropped), answers that stall, 503s, a file replaced mid-way.
type fileServer struct {
	mu   sync.Mutex
	data []byte
	etag string
	// noRanges: Range is ignored, the whole file sent with 200 and no
	// Accept-Ranges; noValidator: no ETag either.
	noRanges, noValidator bool
	// chunked: whole-file answers carry no length.
	chunked bool
	// cut answers this many of the next answers after cutAt bytes,
	// stall stalls this many after stallAt bytes for stallFor; fail
	// answers this many with 503.
	cut, stall, fail int
	cutAt, stallAt   int64
	stallFor         time.Duration
	// throttle is a pause per 64 KB written (a time.Duration).
	throttle atomic.Int64
	// onRequest runs first for every request (under no lock).
	onRequest                 func(n int32, r *http.Request)
	requests, active, busiest atomic.Int32
	served                    atomic.Int64
	ranges                    []string
}

func (s *fileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := s.requests.Add(1)
	a := s.active.Add(1)
	defer s.active.Add(-1)
	for b := s.busiest.Load(); a > b && !s.busiest.CompareAndSwap(b, a); b = s.busiest.Load() {
	}
	if r.URL.Path != "/f.bin" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	hook := s.onRequest
	s.mu.Unlock()
	if hook != nil {
		hook(n, r)
	}
	s.mu.Lock()
	data, etag := s.data, s.etag
	s.ranges = append(s.ranges, r.Header.Get("Range"))
	fw := &faultWriter{ResponseWriter: w, s: s, ctx: r.Context(), limit: -1}
	switch {
	case s.fail > 0:
		s.fail--
		s.mu.Unlock()
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	case s.cut > 0:
		s.cut--
		fw.limit, fw.cut = s.cutAt, true
	case s.stall > 0:
		s.stall--
		fw.limit, fw.stallFor = s.stallAt, s.stallFor
	}
	s.mu.Unlock()
	if !s.noValidator {
		w.Header().Set("ETag", etag)
	}
	if s.noRanges || (s.chunked && r.Header.Get("Range") == "") {
		w.Header().Set("Content-Type", "application/octet-stream")
		if !s.chunked {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		}
		_, _ = fw.Write(data)
		return
	}
	http.ServeContent(fw, r, "f.bin", time.Time{}, bytes.NewReader(data))
}

// faultWriter writes an answer's body, cut (the connection dropped) or
// stalled after limit bytes, throttled when asked.
type faultWriter struct {
	http.ResponseWriter
	s        *fileServer
	ctx      context.Context
	limit, n int64
	cut      bool
	stallFor time.Duration
}

func (f *faultWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		k := min(len(p), 64<<10)
		if f.limit >= 0 && f.n+int64(k) > f.limit {
			k = int(f.limit - f.n)
		}
		if k > 0 {
			m, err := f.ResponseWriter.Write(p[:k])
			written += m
			f.n += int64(m)
			f.s.served.Add(int64(m))
			if err != nil {
				return written, err
			}
			p = p[k:]
		}
		if d := time.Duration(f.s.throttle.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-f.ctx.Done():
				return written, f.ctx.Err()
			}
		}
		if f.limit >= 0 && f.n >= f.limit && len(p) > 0 {
			f.ResponseWriter.(http.Flusher).Flush()
			if f.cut {
				panic(http.ErrAbortHandler)
			}
			select {
			case <-time.After(f.stallFor):
			case <-f.ctx.Done():
			}
			panic(http.ErrAbortHandler)
		}
	}
	return written, nil
}

func randomBytes(n int, seed uint64) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(seed, seed+1))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// saveEnv is a server of one file and a fetcher that takes the test
// server as the internet, with short waits.
func saveEnv(t *testing.T, fs *fileServer) (f *Fetcher, url string) {
	t.Helper()
	port := serve(t, fs.ServeHTTP)
	d := &dns{answers: map[string][]netip.Addr{"files.test": addrs("127.0.0.1"), "inside.test": addrs("127.0.0.2")}}
	return NewWith(judge, d.lookup, 300*time.Millisecond), "http://files.test:" + port + "/f.bin"
}

// testOptions split files over 1 MB into 256 KB pieces at least.
func testOptions() Options {
	return Options{Max: 1 << 30, Over: errOver, SplitOver: 1 << 20, MinPiece: 256 << 10, Backoff: time.Millisecond}
}

func saveFile(t *testing.T) *os.File {
	t.Helper()
	out, err := os.Create(filepath.Join(t.TempDir(), "part"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	return out
}

func save(t *testing.T, f *Fetcher, url string, out *os.File, prior *State, opt Options) (State, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return f.NewSaver(url, out, prior, opt).Run(ctx)
}

func sameFile(t *testing.T, out *os.File, want []byte) {
	t.Helper()
	got, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the file differs: %d bytes, want %d", len(got), len(want))
	}
}

// A small file comes over one connection in one request, named and
// typed as Open names it.
func TestSaveSmallFile(t *testing.T) {
	fs := &fileServer{data: randomBytes(300<<10, 1), etag: `"v1"`}
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	st, err := save(t, f, url, out, nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	if fs.requests.Load() != 1 || len(st.Parts) != 1 || st.Name != "f.bin" || st.Size != int64(len(fs.data)) || st.Validator != `"v1"` {
		t.Fatalf("requests %d, state %+v", fs.requests.Load(), st)
	}
}

// A large file whose server takes ranges is fetched over four
// connections at once, assembled in order; never more than four.
func TestSaveSplitsLargeFile(t *testing.T) {
	fs := &fileServer{data: randomBytes(4<<20, 2), etag: `"v1"`}
	fs.throttle.Store(int64(time.Millisecond))
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	st, err := save(t, f, url, out, nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	if b := fs.busiest.Load(); b < 2 || b > 4 {
		t.Fatalf("%d connections at once", b)
	}
	if len(st.Parts) < 4 {
		t.Fatalf("parts %+v", st.Parts)
	}
	// The first request asked for no range; the others for theirs.
	if fs.ranges[0] != "" || !strings.HasPrefix(fs.ranges[1], "bytes=") {
		t.Fatalf("ranges asked %q", fs.ranges)
	}
	// Each byte was sent about once (the first answer is cut at its
	// part's end, so a little more is in flight).
	if s := fs.served.Load(); s > int64(len(fs.data))*3/2 {
		t.Fatalf("served %d bytes for %d", s, len(fs.data))
	}
}

// Dropped connections are resumed from the byte reached, in one part
// and in several.
func TestSaveResumesDroppedConnections(t *testing.T) {
	for _, size := range []int{900 << 10, 4 << 20} {
		fs := &fileServer{data: randomBytes(size, 3), etag: `"v1"`, cut: 5, cutAt: 200 << 10}
		f, url := saveEnv(t, fs)
		out := saveFile(t)
		if _, err := save(t, f, url, out, nil, testOptions()); err != nil {
			t.Fatalf("%d: %v", size, err)
		}
		sameFile(t, out, fs.data)
		resumed := false
		for _, r := range fs.ranges {
			if strings.HasPrefix(r, "bytes=") && !strings.HasPrefix(r, "bytes=0-") {
				resumed = true
			}
		}
		if !resumed {
			t.Fatalf("%d: never resumed: %q", size, fs.ranges)
		}
		if s := fs.served.Load(); s > int64(size)*2 {
			t.Fatalf("%d: served %d bytes", size, s)
		}
	}
}

// A connection that stalls is dropped after the idle time and resumed.
func TestSaveResumesStalls(t *testing.T) {
	fs := &fileServer{data: randomBytes(900<<10, 4), etag: `"v1"`, stall: 2, stallAt: 100 << 10, stallFor: 5 * time.Second}
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	start := time.Now()
	if _, err := save(t, f, url, out, nil, testOptions()); err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("took %v: the stall was waited out", d)
	}
}

// 503s are tried again; a 404 is not.
func TestSaveServerErrors(t *testing.T) {
	fs := &fileServer{data: randomBytes(100<<10, 5), etag: `"v1"`, fail: 3}
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	if _, err := save(t, f, url, out, nil, testOptions()); err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	fs.mu.Lock()
	fs.fail = 100
	fs.mu.Unlock()
	if _, err := save(t, f, url, saveFile(t), nil, testOptions()); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("a server always down: %v", err)
	}
	if _, err := save(t, f, strings.Replace(url, "f.bin", "gone", 1), saveFile(t), nil, testOptions()); err == nil {
		t.Fatal("a 404 was taken")
	} else if n := fs.requests.Load(); n > 200 {
		t.Fatalf("%d requests", n)
	}
	// A name with no address is not tried again.
	d := &dns{answers: map[string][]netip.Addr{"files.test": addrs("127.0.0.1")}}
	f = NewWith(judge, d.lookup, time.Second)
	if _, err := save(t, f, "http://nowhere.test/f.bin", saveFile(t), nil, testOptions()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no such host: %v", err)
	}
	if n := d.calls.Load(); n != 1 {
		t.Fatalf("a name with no address looked up %d times", n)
	}
	// A name server that fails for a moment is asked again.
	fs.mu.Lock()
	fs.fail = 0
	fs.mu.Unlock()
	d.failing = 2
	out = saveFile(t)
	if _, err := save(t, f, url, out, nil, testOptions()); err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
}

// A link that leads to an address good for a while only: when that one
// ends on the way, the parts still to ask for go through the link again and
// the bytes already here are kept. When the link itself gives no new one,
// the download ends with the refusal.
func TestSaveFollowsTheLinkAgain(t *testing.T) {
	fs := &fileServer{data: randomBytes(4<<20, 21), etag: `"v1"`}
	var (
		mu         sync.Mutex
		sig, whole int
		gone       bool
	)
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		now, ended := strconv.Itoa(sig), gone
		if r.URL.Path == "/f.bin" && r.URL.Query().Get("sig") == now && r.Header.Get("Range") == "" {
			// Whoever has this address has had it for long enough.
			sig, whole = sig+1, whole+1
		}
		mu.Unlock()
		switch {
		case r.URL.Path == "/get" && ended && r.Header.Get("Range") != "":
			w.WriteHeader(http.StatusGone)
		case r.URL.Path == "/get":
			http.Redirect(w, r, "/f.bin?sig="+now, http.StatusFound)
		case r.URL.Query().Get("sig") != now:
			w.WriteHeader(http.StatusForbidden)
		default:
			fs.ServeHTTP(w, r)
		}
	})
	d := &dns{answers: map[string][]netip.Addr{"files.test": addrs("127.0.0.1")}}
	f := NewWith(judge, d.lookup, time.Second)
	link := "http://files.test:" + port + "/get"
	out := saveFile(t)
	st, err := save(t, f, link, out, nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	mu.Lock()
	if whole != 1 || !strings.HasSuffix(st.URL, "?sig=1") {
		t.Fatalf("begun %d times, kept address %s", whole, st.URL)
	}
	gone = true
	mu.Unlock()
	if _, err := save(t, f, link, saveFile(t), nil, testOptions()); err == nil || !strings.Contains(err.Error(), "410") {
		t.Fatalf("a link that ended: %v", err)
	}
}

// The file replaced on its server mid-way (another ETag): the ranges
// asked with If-Range come back whole, and the download starts again
// from zero, ending with the new file only.
func TestSaveFileChangedMidway(t *testing.T) {
	v2 := randomBytes(3<<20, 7)
	fs := &fileServer{data: randomBytes(4<<20, 6), etag: `"v1"`}
	fs.throttle.Store(int64(2 * time.Millisecond))
	fs.onRequest = func(n int32, _ *http.Request) {
		if n == 2 {
			fs.mu.Lock()
			fs.data, fs.etag = v2, `"v2"`
			fs.mu.Unlock()
		}
	}
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	st, err := save(t, f, url, out, nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, v2)
	if st.Validator != `"v2"` || st.Size != int64(len(v2)) {
		t.Fatalf("state %+v", st)
	}
	// Changing every time: given up, in words.
	fs.mu.Lock()
	fs.onRequest = func(n int32, _ *http.Request) {
		fs.mu.Lock()
		fs.etag = `"v` + strconv.Itoa(int(n)) + `"`
		fs.mu.Unlock()
	}
	fs.mu.Unlock()
	if _, err := save(t, f, url, saveFile(t), nil, testOptions()); !errors.Is(err, ErrChanged) {
		t.Fatalf("always changing: %v", err)
	}
}

// A server that refuses ranges (no Accept-Ranges, Range ignored): one
// connection, and a drop starts again from zero; so does one with no
// validator at all, without even asking for a range.
func TestSaveWithoutRanges(t *testing.T) {
	for _, fs := range []*fileServer{
		{data: randomBytes(4<<20, 8), etag: `"v1"`, noRanges: true, cut: 2, cutAt: 1 << 20},
		{data: randomBytes(4<<20, 9), noValidator: true, noRanges: true, cut: 2, cutAt: 1 << 20},
	} {
		f, url := saveEnv(t, fs)
		out := saveFile(t)
		st, err := save(t, f, url, out, nil, testOptions())
		if err != nil {
			t.Fatal(err)
		}
		sameFile(t, out, fs.data)
		if fs.busiest.Load() != 1 || len(st.Parts) != 1 {
			t.Fatalf("busiest %d, parts %+v", fs.busiest.Load(), st.Parts)
		}
		for _, r := range fs.ranges {
			if fs.noValidator && r != "" {
				t.Fatalf("a range asked with no validator: %q", fs.ranges)
			}
		}
	}
}

// A file of unknown size (no Content-Length) is resumed with an open
// range, and its size is known at its end.
func TestSaveUnknownSize(t *testing.T) {
	fs := &fileServer{data: randomBytes(900<<10, 10), etag: `"v1"`, chunked: true, cut: 1, cutAt: 300 << 10}
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	st, err := save(t, f, url, out, nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	if st.Size != int64(len(fs.data)) || fs.ranges[len(fs.ranges)-1] == "" {
		t.Fatalf("state %+v, ranges %q", st, fs.ranges)
	}
	// Over the limit as it comes: refused.
	opt := testOptions()
	opt.Max = 500 << 10
	if _, err := save(t, f, url, saveFile(t), nil, opt); !errors.Is(err, errOver) {
		t.Fatalf("over the limit: %v", err)
	}
}

// Too big by its announced size: refused before it is read.
func TestSaveTooBig(t *testing.T) {
	fs := &fileServer{data: randomBytes(2<<20, 11), etag: `"v1"`}
	f, url := saveEnv(t, fs)
	opt := testOptions()
	opt.Max = 1 << 20
	if _, err := save(t, f, url, saveFile(t), nil, opt); !errors.Is(err, errOver) {
		t.Fatalf("too big: %v", err)
	}
}

// A run stopped mid-way (a deploy) leaves its State; a new Saver given
// it goes on from the bytes in the file, asking only for what is
// missing, and ends with the whole file.
func TestSaveResumesAfterRestart(t *testing.T) {
	fs := &fileServer{data: randomBytes(4<<20, 12), etag: `"v1"`}
	fs.throttle.Store(int64(10 * time.Millisecond))
	f, url := saveEnv(t, fs)
	out := saveFile(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := f.NewSaver(url, out, nil, testOptions())
	go func() {
		for s.Received() < 1<<20 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := s.Run(ctx); err == nil {
		t.Fatal("the stopped run ended well")
	}
	st := s.State()
	got := st.Received()
	if got < 1<<20 || got >= 4<<20 {
		t.Fatalf("received %d", got)
	}
	fs.throttle.Store(0)
	fs.served.Store(0)
	fs.mu.Lock()
	fs.ranges = nil
	fs.mu.Unlock()
	if _, err := save(t, f, url, out, &st, testOptions()); err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
	for _, r := range fs.ranges {
		if r == "" {
			t.Fatalf("the resumed run asked for the whole file: %q", fs.ranges)
		}
	}
	// Each part not complete was asked for from the byte it reached
	// (later requests are halves taken over by a free connection).
	asked := map[string]bool{}
	for _, r := range fs.ranges {
		from, _, _ := strings.Cut(strings.TrimPrefix(r, "bytes="), "-")
		asked[from] = true
	}
	for _, p := range st.Parts {
		if !p.complete() && !asked[strconv.FormatInt(p.at(), 10)] {
			t.Fatalf("part %+v not resumed from its byte: %q", p, fs.ranges)
		}
	}
	// The file replaced while the process was down: a new start.
	fs.mu.Lock()
	fs.data, fs.etag = randomBytes(1<<20, 13), `"v9"`
	fs.mu.Unlock()
	if _, err := save(t, f, url, out, &st, testOptions()); err != nil {
		t.Fatal(err)
	}
	sameFile(t, out, fs.data)
}

// Every hop and every part is judged: a part's range request that
// redirects to a private address (by name or as typed), a redirect
// chain that reaches one, and a resumed download whose name now points
// inside are all refused, never tried again, and the private address
// is never connected to.
func TestSaveRefusesPrivateOnEveryHopAndPart(t *testing.T) {
	data := randomBytes(4<<20, 14)
	var port string
	var private atomic.Int32
	inner := &fileServer{data: data, etag: `"v1"`}
	h := func(target string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Host == "inside.test:"+port || strings.HasPrefix(r.Host, "127.0.0.2") {
				private.Add(1)
			}
			switch {
			case r.URL.Path == "/hop":
				http.Redirect(w, r, "/hop2", http.StatusFound)
			case r.URL.Path == "/hop2":
				http.Redirect(w, r, target, http.StatusFound)
			case r.Header.Get("Range") != "":
				http.Redirect(w, r, target, http.StatusFound)
			default:
				inner.ServeHTTP(w, r)
			}
		}
	}
	for _, target := range []string{"http://inside.test:%s/f.bin", "http://127.0.0.2:%s/f.bin"} {
		var handler http.HandlerFunc
		port = serve(t, func(w http.ResponseWriter, r *http.Request) { handler(w, r) })
		handler = h(strings.Replace(target, "%s", port, 1))
		d := &dns{answers: map[string][]netip.Addr{"files.test": addrs("127.0.0.1"), "inside.test": addrs("127.0.0.2")}}
		f := NewWith(judge, d.lookup, 300*time.Millisecond)
		base := "http://files.test:" + port
		before := inner.requests.Load()
		if _, err := save(t, f, base+"/f.bin", saveFile(t), nil, testOptions()); !errors.Is(err, ErrPrivate) {
			t.Fatalf("%s: a part redirected inside: %v", target, err)
		}
		if n := inner.requests.Load() - before; n != 1 {
			t.Fatalf("%s: the file was asked %d times (tried again?)", target, n)
		}
		if _, err := save(t, f, base+"/hop", saveFile(t), nil, testOptions()); !errors.Is(err, ErrPrivate) {
			t.Fatalf("%s: a second hop inside: %v", target, err)
		}
	}
	// A resumed download: its host now resolves inside.
	port = serve(t, inner.ServeHTTP)
	d := &dns{answers: map[string][]netip.Addr{"files.test": addrs("127.0.0.2")}}
	f := NewWith(judge, d.lookup, 300*time.Millisecond)
	st := State{URL: "http://files.test:" + port + "/f.bin", Name: "f.bin", Size: int64(len(data)), Validator: `"v1"`, Ranges: true,
		Parts: []Part{{Start: 0, End: int64(len(data)), Done: 1000}}}
	if _, err := save(t, f, st.URL, saveFile(t), &st, testOptions()); !errors.Is(err, ErrPrivate) {
		t.Fatalf("resumed inside: %v", err)
	}
	if private.Load() != 0 {
		t.Fatalf("a private address was reached %d times", private.Load())
	}
}

// contentRange reads the header's forms.
func TestContentRange(t *testing.T) {
	for v, want := range map[string][3]int64{
		"bytes 0-99/100": {0, 100, 1}, "bytes 5-9/*": {5, -1, 1}, "bytes */100": {0, 0, 0}, "items 0-1/2": {0, 0, 0}, "": {0, 0, 0},
	} {
		s, total, ok := contentRange(v)
		if ok != (want[2] == 1) || ok && (s != want[0] || total != want[1]) {
			t.Errorf("%q: %d %d %v", v, s, total, ok)
		}
	}
}

// A free connection taking half of a running part shortens that part to
// where the new one starts, so no byte is fetched twice and the bytes
// counted are the file's. The plan's parts fill their slice exactly, so
// the first split always grows it: the part shortened must be the one in
// the grown slice.
func TestClaimSplitShortensTheRunningPart(t *testing.T) {
	opt := testOptions()
	opt.defaults()
	st := State{URL: "http://files.test/f.bin", Size: 8 << 20, Validator: `"v1"`, Ranges: true}
	s := &Saver{opt: opt}
	st.Parts = s.plan(st)
	s.st = st
	s.claimed = make([]bool, len(st.Parts))
	for i := range s.claimed {
		s.claimed[i] = true
	}
	s.st.Parts[0].Done = s.st.Parts[0].End - s.st.Parts[0].Start // done
	i, ok := s.claim()
	if !ok {
		t.Fatal("no part to take")
	}
	got := s.State()
	taken := got.Parts[i]
	var total int64
	for k, p := range got.Parts {
		total += p.End - p.Start
		if k != i && p.Start < taken.End && taken.Start < p.End {
			t.Fatalf("part %d %+v overlaps the part taken %+v (parts %+v)", k, p, taken, got.Parts)
		}
	}
	if total != st.Size {
		t.Fatalf("the parts cover %d bytes of a %d-byte file: %+v", total, st.Size, got.Parts)
	}
}
