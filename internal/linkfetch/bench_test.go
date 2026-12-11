package linkfetch

// The resource figures of docs/performance.md, "From a link: retries,
// resume and parts": a 1 GB file from a server in another process
// (ranges and ETag; throttled per connection, or dropping connections, on
// demand), fetched the way main did (Open, the body read ahead into four
// 1 MB buffers and written to the store) and the way Save does (into a
// staged file over up to four connections, then copied to the store),
// each with the store's write stood in for by a file written and synced.
// Measured in this process: wall time, processor time (getrusage), peak
// resident memory above the start (VmHWM after clear_refs), and bytes
// written to disk (/proc/self/io write_bytes).
//
//	go test ./internal/linkfetch -run TestLinkBench -v -args -linkbench
//
// Skipped unless -linkbench is given (it writes about 3 GB).

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var (
	linkBench      = flag.Bool("linkbench", false, "run the 1 GB download measurements")
	linkBenchServe = flag.String("linkbench-serve", "", "serve this file (the bench's server process)")
)

// TestLinkBenchServer is the bench's server when started by TestLinkBench
// with -linkbench-serve: the file with ranges and an ETag; ?rate= limits
// each connection to that many bytes a second, ?cut=N&at=B cuts the
// first N answers after B bytes.
func TestLinkBenchServer(t *testing.T) {
	if *linkBenchServe == "" {
		t.Skip("the bench's server process only")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("PORT", ln.Addr().(*net.TCPAddr).Port)
	var cuts sync.Map // the cuts made, by the query's "way"
	_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := os.Open(*linkBenchServe)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer f.Close()
		q := r.URL.Query()
		rate, _ := strconv.ParseInt(q.Get("rate"), 10, 64)
		limit := int64(-1)
		c, _ := cuts.LoadOrStore(q.Get("way"), new(atomic.Int64))
		if n, _ := strconv.ParseInt(q.Get("cut"), 10, 64); n > 0 && c.(*atomic.Int64).Add(1) <= n {
			limit, _ = strconv.ParseInt(q.Get("at"), 10, 64)
		}
		w.Header().Set("ETag", `"bench"`)
		http.ServeContent(&paced{ResponseWriter: w, rate: rate, limit: limit, start: time.Now()}, r, "big.bin", time.Time{}, f)
	}))
}

// paced writes at most rate bytes a second (0: no limit) and drops the
// connection after limit bytes (-1: never).
type paced struct {
	http.ResponseWriter
	rate, limit, n int64
	start          time.Time
}

func (p *paced) Write(b []byte) (int, error) {
	if p.limit >= 0 && p.n+int64(len(b)) > p.limit {
		k, _ := p.ResponseWriter.Write(b[:p.limit-p.n])
		p.n += int64(k)
		p.ResponseWriter.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	k, err := p.ResponseWriter.Write(b)
	p.n += int64(k)
	if p.rate > 0 {
		if due := time.Duration(float64(p.n) / float64(p.rate) * float64(time.Second)); due > time.Since(p.start) {
			time.Sleep(due - time.Since(p.start))
		}
	}
	return k, err
}

type usage struct {
	wall          time.Duration
	cpu           time.Duration
	peakRSS, rss0 int64
	// peakGo is the most of the Go heap and stacks in use above the
	// start, sampled every 2 ms.
	peakGo  uint64
	written int64
}

func goInUse() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse + m.StackInuse
}

func procValue(file, key string) int64 {
	f, err := os.Open(file)
	if err != nil {
		return -1
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), key); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
			return n
		}
	}
	return -1
}

func cpuNow() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// measure runs fn and gives what it used.
func measure(fn func() error) (usage, error) {
	debug.FreeOSMemory()
	_ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0)
	u := usage{rss0: procValue("/proc/self/status", "VmRSS:")}
	base := goInUse()
	stop := make(chan struct{})
	sampled := make(chan uint64)
	go func() {
		var peak uint64
		t := time.NewTicker(2 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				sampled <- peak
				return
			case <-t.C:
				if g := goInUse(); g > base && g-base > peak {
					peak = g - base
				}
			}
		}
	}()
	w0, c0, t0 := procValue("/proc/self/io", "write_bytes:"), cpuNow(), time.Now()
	err := fn()
	close(stop)
	u.peakGo = <-sampled
	u.wall, u.cpu = time.Since(t0), cpuNow()-c0
	u.written = procValue("/proc/self/io", "write_bytes:") - w0
	u.peakRSS = procValue("/proc/self/status", "VmHWM:")
	return u, err
}

// store stands in for the store's write: the bytes copied into a file,
// synced.
func store(dir string, r io.Reader) error {
	f, err := os.Create(filepath.Join(dir, "stored"))
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.CopyBuffer(f, r, make([]byte, 64<<10)); err != nil {
		return err
	}
	return f.Sync()
}

// before is main's way: Open, read ahead into four 1 MB buffers by a
// goroutine, written as they fill.
func before(f *Fetcher, url, dir string) error {
	dl, err := f.Open(context.Background(), url, 2<<30, errOver)
	if err != nil {
		return err
	}
	defer dl.Body.Close()
	pr, pw := io.Pipe()
	full, free := make(chan []byte, 4), make(chan []byte, 4)
	for range 4 {
		free <- make([]byte, 1<<20)
	}
	go func() {
		defer close(full)
		for {
			buf := <-free
			n, err := io.ReadFull(dl.Body, buf)
			if n > 0 {
				full <- buf[:n]
			}
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
					pw.CloseWithError(err)
				}
				return
			}
		}
	}()
	go func() {
		for b := range full {
			if _, err := pw.Write(b); err != nil {
				return
			}
			free <- b[:cap(b)]
		}
		pw.Close()
	}()
	return store(dir, pr)
}

// after is Save's way: into the staged file, then to the store (the
// second phase's time in stored).
func after(f *Fetcher, url, dir string, stored *time.Duration) error {
	part, err := os.Create(filepath.Join(dir, "part"))
	if err != nil {
		return err
	}
	defer part.Close()
	st, err := f.NewSaver(url, part, nil, Options{Max: 2 << 30, Over: errOver}).Run(context.Background())
	if err != nil {
		return err
	}
	t := time.Now()
	defer func() { *stored = time.Since(t) }()
	return store(dir, io.NewSectionReader(part, 0, st.Size))
}

func TestLinkBench(t *testing.T) {
	if !*linkBench {
		t.Skip("-linkbench not given")
	}
	dir, err := os.MkdirTemp(".", "linkbench-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "big.bin")
	sf, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(sf, rand.Reader, 1<<30); err != nil {
		t.Fatal(err)
	}
	sf.Close()
	abs, _ := filepath.Abs(src)
	srv := exec.Command(os.Args[0], "-test.run=^TestLinkBenchServer$", "-linkbench-serve="+abs)
	out, _ := srv.StdoutPipe()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Process.Kill()
	var port string
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if p, ok := strings.CutPrefix(sc.Text(), "PORT "); ok {
			port = p
			break
		}
	}
	go func() { _, _ = io.Copy(io.Discard, out) }()
	f := NewWith(func(netip.Addr) bool { return true }, func(context.Context, string) ([]netip.Addr, error) {
		return addrs("127.0.0.1"), nil
	}, IdleTimeout)
	base := "http://bench.test:" + port + "/big.bin"
	for _, sc := range []struct{ name, query string }{
		{"unthrottled", ""},
		{"50 MB/s per connection", "?rate=52428800"},
		{"dropped every 200 MB (first 4 answers)", "?cut=4&at=209715200"},
		{"dropped, and 50 MB/s per connection", "?cut=4&at=209715200&rate=52428800"},
	} {
		for _, way := range []string{"before", "after"} {
			url := base + sc.query
			if strings.Contains(sc.query, "cut") {
				// Each way meets its own cuts.
				url += "&way=" + way
			}
			var stored time.Duration
			u, err := measure(func() error {
				if way == "before" {
					return before(f, url, dir)
				}
				return after(f, url, dir, &stored)
			})
			res := "ok"
			if err != nil {
				res = err.Error()
			}
			t.Logf("%-40s %-6s wall %6.2fs (store copy %5.2fs) cpu %5.2fs  Go heap+stacks +%5.1f MB  RSS peak +%5.1f MB  disk written %5.0f MB  %s",
				sc.name, way, u.wall.Seconds(), stored.Seconds(), u.cpu.Seconds(), float64(u.peakGo)/(1<<20),
				float64(u.peakRSS-u.rss0)/1024, float64(u.written)/(1<<20), res)
			os.Remove(filepath.Join(dir, "part"))
			os.Remove(filepath.Join(dir, "stored"))
		}
	}
}
