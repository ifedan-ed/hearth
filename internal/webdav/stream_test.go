package webdav

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAnswersAreNotHeldWhole: a 207 answer goes to the client as it is
// made; a large folder's would otherwise stand in memory whole.
func TestAnswersAreNotHeldWhole(t *testing.T) {
	rec := httptest.NewRecorder()
	const parts, size = 100, 80 << 10
	err := (&Handler{}).multistatus(&request{w: rec}, func(b *bufio.Writer) {
		for i := range parts {
			b.WriteString(strings.Repeat("x", size))
			if sent := rec.Body.Len(); sent < i*size {
				t.Fatalf("after %d parts only %d bytes were sent", i+1, sent)
			}
		}
	})
	if err != nil || rec.Code != http.StatusMultiStatus || !strings.HasSuffix(rec.Body.String(), "</d:multistatus>") {
		t.Fatalf("%v, status %d", err, rec.Code)
	}
}
