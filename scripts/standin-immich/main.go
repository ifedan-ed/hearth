// standin-immich serves the stand-in Immich (internal/immichlive/standin)
// for the browser tests: made-up libraries, one for each key (a small one,
// one of a hundred thousand pictures), never anyone's real Immich.
// It listens on the address given (127.0.0.1:0 picks a port) and writes
// the address it took to the file named second.
//
//	standin-immich 127.0.0.1:0 /path/to/addr
package main

import (
	"log"
	"net/http"
	"os"

	"hearth/internal/immichlive/standin"
	"hearth/scripts/internal/e2eport"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: standin-immich ADDR ADDR_FILE")
	}
	ln, err := e2eport.Listen(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[2], []byte(ln.Addr().String()), 0o600); err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.Serve(ln, standin.Hub()))
}
