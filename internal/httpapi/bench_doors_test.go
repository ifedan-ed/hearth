package httpapi_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"hearth/internal/db"
)

// TestBenchDoors measures what the frequent requests of a sync client
// cost: a WebDAV PUT, MOVE and PROPFIND and the sync feed's two reads, in
// time (median and 95th percentile) and in database statements. It runs
// only when asked (BENCH_DOORS=1) and asserts nothing: it is for
// comparing two builds, run in turn against the same test database
// (docs/performance.md says how and holds the figures). It uses nothing
// but what the first sync merge already had, so the same file runs on the
// build before a change and on the one after.
func TestBenchDoors(t *testing.T) {
	if os.Getenv("BENCH_DOORS") == "" {
		t.Skip("set BENCH_DOORS=1 to measure")
	}
	n := 80
	if v, err := strconv.Atoi(os.Getenv("BENCH_DOORS_N")); err == nil && v > 0 {
		n = v
	}
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Bench")
	call := func(method, path string, body []byte, h map[string]string) int {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, _ := http.NewRequest(method, e.base+path, rd)
		req.Header.Set("Authorization", "Bearer "+d.token)
		req.Header.Set("X-Hearth-Sync-Api", "1")
		req.Header.Set("User-Agent", "hearth-sync/0.0.1 (linux; bench)")
		for k, v := range h {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	want := func(got int, ok ...int) {
		t.Helper()
		for _, s := range ok {
			if got == s {
				return
			}
		}
		t.Fatalf("status %d, want one of %v", got, ok)
	}
	dav := "/remote.php/dav/files/dan"
	want(call("MKCOL", dav+"/bench", nil, nil), 201)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 256) // 4 KB
	for i := 0; i < 130; i++ {
		want(call("PUT", fmt.Sprintf("%s/bench/f%03d.txt", dav, i), payload, nil), 201)
	}
	tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	cursor := tree.body["cursor"].(string)

	measure := func(name string, one func(i int)) {
		times := make([]time.Duration, n)
		before := db.QueryCount()
		for i := 0; i < n; i++ {
			start := time.Now()
			one(i)
			times[i] = time.Since(start)
		}
		statements := float64(db.QueryCount()-before) / float64(n)
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
		// One line a script can read: BENCH name p50 p95 statements.
		fmt.Printf("BENCH %-10s p50 %7.1f ms  p95 %7.1f ms  statements %5.1f\n", name, ms(times[n/2]), ms(times[n*95/100]), statements)
	}
	measure("PUT", func(i int) {
		payload[0] = byte('a' + i%26) // other bytes each time: a real replace, with a version
		want(call("PUT", dav+"/bench/f000.txt", payload, nil), 204, 201)
	})
	measure("MOVE", func(i int) {
		from, to := "f001.txt", "moved.txt"
		if i%2 == 1 {
			from, to = to, from
		}
		want(call("MOVE", dav+"/bench/"+from, nil, map[string]string{"Destination": e.base + dav + "/bench/" + to}), 201, 204)
	})
	measure("PROPFIND", func(int) {
		want(call("PROPFIND", dav+"/bench/", nil, map[string]string{"Depth": "1"}), 207)
	})
	measure("changes", func(int) {
		want(call("GET", "/api/v1/sync/changes?mount=home&cursor="+cursor, nil, nil), 200)
	})
	measure("tree", func(int) {
		want(call("GET", "/api/v1/sync/tree?mount=home", nil, nil), 200)
	})
}
