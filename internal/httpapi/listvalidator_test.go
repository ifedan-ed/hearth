package httpapi

import (
	"fmt"
	"testing"
	"time"

	"hearth/internal/files"
)

// BenchmarkListValidator measures what the listing's ETag adds to a folder
// of 10,000 entries (go test -run - -bench ListValidator ./internal/httpapi).
func BenchmarkListValidator(b *testing.B) {
	kids := make([]FileItem, 10000)
	for i := range kids {
		name := fmt.Sprintf("file %05d.txt", i)
		kids[i] = FileItem{Node: files.Node{ID: int64(i), Name: name, Path: "/Big/" + name, Size: int64(i), MTime: time.Unix(1795615402, 0), ETag: fmt.Sprintf("e%016x", i), Mime: "text/plain"}, Tags: []files.Tag{}}
	}
	for b.Loop() {
		if _, err := listValidator(FileItem{}, kids); err != nil {
			b.Fatal(err)
		}
	}
}
