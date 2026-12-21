// Command typst-registry is a stand-in Typst Universe for the browser
// tests (scripts/e2e-server.sh): two small packages, "hello" and "greet"
// (which imports hello), served at the registry's addresses, so the
// mirror and the preview's packages are tested with no network.
//
//	typst-registry 127.0.0.1:PORT
package main

import (
	"archive/tar"
	"encoding/json"
	"log"
	"net/http"
	"os"

	"hearth/internal/typstpkg/typstpkgtest"
	"hearth/scripts/internal/e2eport"
)

type entry = typstpkgtest.Entry

func main() {
	archives := map[string][]byte{
		"/preview/hello-0.1.0.tar.gz": typstpkgtest.Archive(typstpkgtest.Manifest("hello", "0.1.0", "lib.typ"),
			entry{Name: "lib.typ", Body: "#let hello(who) = text(fill: rgb(\"#1565c0\"))[Hello, #who, from a package!]\n"}),
		"/preview/greet-0.2.0.tar.gz": typstpkgtest.Archive(typstpkgtest.Manifest("greet", "0.2.0", "src/lib.typ"),
			entry{Name: "src", Type: tar.TypeDir}, entry{Name: "src/lib.typ", Body: "#import \"@preview/hello:0.1.0\": hello\n#let greet(who) = block(stroke: 1pt, inset: 8pt, hello(who))\n"}),
	}
	index, _ := json.Marshal([]map[string]string{{"name": "hello", "version": "0.1.0"}, {"name": "greet", "version": "0.2.0"}})
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview/index.json" {
			_, _ = w.Write(index)
			return
		}
		if a, ok := archives[r.URL.Path]; ok {
			_, _ = w.Write(a)
			return
		}
		http.NotFound(w, r)
	})
	log.Fatal(e2eport.Serve(os.Args, nil))
}
