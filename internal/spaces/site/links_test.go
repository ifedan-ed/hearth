package site

import (
	"testing"

	"hearth/internal/spaces"
)

// A page's links on a public page: the space's signed-in addresses
// become the link's own where it shows the thing, and are dropped where
// it does not; the web and mail stay; nothing else gets through.
func TestPublicHref(t *testing.T) {
	p := &spaces.Publication{Token: "T", Kind: "space", SpaceSlug: "garden", News: true, Lists: []spaces.LinkPart{{ID: 4, Title: "Events"}},
		Pages:  []spaces.PubPage{{ID: 7, Kind: "wiki", Slug: "how-it-works", Title: "How it works"}},
		Folder: &spaces.PubFolder{LibraryID: 5, Path: "/Public", Title: "Public"}}
	for in, want := range map[string]string{
		"/spaces/garden":                            "/p/s/T",
		"/spaces/garden/wiki":                       "/p/s/T/-/wiki",
		"/spaces/garden/pages":                      "/p/s/T/-/pages",
		"/spaces/garden/news":                       "/p/s/T/-/news",
		"/spaces/garden/lists/4":                    "/p/s/T/-/tables/4",
		"/spaces/garden/lists/4?item=9":             "/p/s/T/-/tables/4",
		"/spaces/garden/libraries/5":                "/p/s/T/-/files/5/Public/",
		"/spaces/garden/libraries/5?path=/Public/a": "/p/s/T/-/files/5/Public/a/",
		"/spaces/garden/libraries/5?path=/Other":    "/p/s/T/-/files/5/Public/",
		"/p/s/T/how-it-works":                       "/p/s/T/how-it-works",
		"https://example.org/x":                     "https://example.org/x",
		"mailto:club@example.org":                   "mailto:club@example.org",
	} {
		if got, ok := publicHref(p, in); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"/spaces/garden/libraries/6", "/spaces/gardener/wiki", "/spaces/other/wiki", "/files/x",
		"/p/s/U/x", "//evil.example/x", "javascript:alert(1)", "JaVaScRiPt:x", "data:text/html,x", "relative/path", "/spaces/garden/lists/3"} {
		if got, ok := publicHref(p, in); ok {
			t.Errorf("%s leads to %q", in, got)
		}
	}
}
