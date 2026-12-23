// standin-archivebox serves the stand-in ArchiveBox
// (internal/savedpages/archivebox/standin) for the browser tests: a
// made-up collection, never anyone's real archive. It listens on the
// address given (127.0.0.1:0 picks a port), writes the address it took to
// the file named second and plays the video named third.
//
//	standin-archivebox 127.0.0.1:0 /path/to/addr /path/to/clip.webm
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"hearth/internal/savedpages/archivebox/standin"
	"hearth/scripts/internal/e2eport"
)

func main() {
	if len(os.Args) != 4 {
		log.Fatal("usage: standin-archivebox ADDR ADDR_FILE VIDEO")
	}
	video, err := os.ReadFile(os.Args[3])
	if err != nil {
		log.Fatal(err)
	}
	ln, err := e2eport.Listen(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[2], []byte(ln.Addr().String()), 0o600); err != nil {
		log.Fatal(err)
	}
	// Changes only under the name people use, as the real one has it.
	log.Fatal(http.Serve(ln, standin.New(standin.Options{Host: "archive.example.org", Video: video, SaveIn: 5 * time.Second})))
}
