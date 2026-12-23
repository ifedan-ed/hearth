package files_test

import (
	"testing"

	"hearth/internal/files"
)

func TestWebLink(t *testing.T) {
	for p, want := range map[string]string{
		"": "/files/all", "/": "/files/all", "/Docs": "/files/all/Docs", "Docs/": "/files/all/Docs",
		"/Restored 12 Dec/Q&A #1?.pdf": "/files/all/Restored%2012%20Dec/Q&A%20%231%3F.pdf",
		"/Été/100%":                    "/files/all/%C3%89t%C3%A9/100%25",
	} {
		if got := files.WebLink(p); got != want {
			t.Errorf("%q: %s, want %s", p, got, want)
		}
	}
}
