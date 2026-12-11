package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/testpdf"
)

// TestPDFReadWhileUndo reads a PDF's content over and over while comments
// are added to it and undone (an undo writes back a shorter file): every
// answer arrives whole, in time, as many bytes as it says, and is one of
// the versions the file had. A read made during an undo once got its
// headers and then no body (pdf-stress.spec.ts, "Undo takes back a page
// turned in Pages").
func TestPDFReadWhileUndo(t *testing.T) {
	e, _, _ := signingEnv(t)
	dan := e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	original := testpdf.Layout([]testpdf.Run{{X: 72, Y: 700, S: "Read while undone"}})
	n, _, err := e.app.Files.Write(context.Background(), files.User{ID: dan.ID, Username: "dan"}, "/race.pdf", bytes.NewReader(original), int64(len(original)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id := n.ID

	var (
		mu     sync.Mutex
		faults []string
		reads  int
	)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.base+"/api/v1/files/content?path=%2Frace.pdf", nil)
				res, err := c.hc.Do(req)
				var fault string
				if err != nil {
					fault = "request: " + err.Error()
				} else {
					b, rerr := io.ReadAll(res.Body)
					res.Body.Close()
					said, _ := strconv.Atoi(res.Header.Get("Content-Length"))
					switch {
					case rerr != nil:
						fault = fmt.Sprintf("body after %d of %d bytes: %v", len(b), said, rerr)
					case res.StatusCode != 200:
						fault = fmt.Sprintf("status %d", res.StatusCode)
					case len(b) != said:
						fault = fmt.Sprintf("%d bytes, said %d", len(b), said)
					case !bytes.HasPrefix(b, original):
						fault = "not a version of the file"
					}
				}
				cancel()
				mu.Lock()
				reads++
				if fault != "" && len(faults) < 10 {
					faults = append(faults, fault)
				}
				mu.Unlock()
			}
		}()
	}
	for i := range 40 {
		etag := info(t, c, id).body["etag"].(string)
		r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{{"op": "note", "page": 1, "point": []float64{100, 100 + float64(i)}, "text": "x"}}}), 200)
		must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": r.body["etag"], "undo": r.body["undo"]}), 200)
	}
	close(stop)
	wg.Wait()
	t.Logf("%d reads during 40 changes and undos", reads)
	for _, f := range faults {
		t.Error(f)
	}
}
