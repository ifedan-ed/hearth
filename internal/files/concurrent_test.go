package files_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"hearth/internal/files"
)

// TestConcurrentWritesOneFile has eight writers replace one file forty
// times each at once (a sync client and the web app racing): every write
// succeeds (two of them in one microsecond once failed on the version's
// id, and a version's bytes were once removed by another writer's
// thinning before they were in place), and the file ends whole, as one of
// the contents written.
func TestConcurrentWritesOneFile(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("ada")
	written := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				b := fmt.Sprintf("hot %d %d", g, i)
				mu.Lock()
				written[b] = true
				mu.Unlock()
				if _, _, err := e.svc.Write(e.ctx, u, "/hot.txt", strings.NewReader(b), int64(len(b)), files.WriteOptions{}); err != nil {
					t.Errorf("writer %d, write %d: %v", g, i, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if got := e.read(u, "/hot.txt"); !written[got] {
		t.Fatalf("the file holds %q, none of the contents written", got)
	}
}
