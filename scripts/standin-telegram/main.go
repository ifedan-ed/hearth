// standin-telegram serves the stand-in Bot API (internal/telegram/tgtest)
// for the browser tests: made-up sticker sets, never Telegram itself. It
// listens on the address given (127.0.0.1:0 picks a port), accepts the
// bot token given and writes the address it took to the file named last.
//
//	standin-telegram 127.0.0.1:0 TOKEN /path/to/addr
package main

import (
	"log"
	"net/http"
	"os"

	"hearth/internal/telegram/tgtest"
	"hearth/scripts/internal/e2eport"
)

func main() {
	if len(os.Args) != 4 {
		log.Fatal("usage: standin-telegram ADDR TOKEN ADDR_FILE")
	}
	ln, err := e2eport.Listen(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	s := tgtest.New(os.Args[2])
	s.Sample()
	if err := os.WriteFile(os.Args[3], []byte(ln.Addr().String()), 0o600); err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.Serve(ln, s))
}
