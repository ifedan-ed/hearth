// Command standin-translate serves the LibreTranslate stand-in
// (internal/translate/translatetest) for the browser tests
// (scripts/e2e-server.sh): every text comes back tagged with its target
// and source, a quarter second late, so the reader's Look up is seen
// streaming. It listens where the kernel puts it and writes its address
// to the file given.
//
//	go run ./scripts/standin-translate ADDRESS-FILE
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"hearth/internal/translate/translatetest"
	"hearth/scripts/internal/e2eport"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: standin-translate ADDRESS-FILE")
	}
	ln, err := e2eport.Listen("127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[1], []byte("http://"+ln.Addr().String()), 0o600); err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Handler: &translatetest.Server{Delay: 250 * time.Millisecond}, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.Serve(ln))
}
