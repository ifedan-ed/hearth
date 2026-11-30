// Command clamd-standin is the switchable clamd of internal/scan/scantest
// for the browser tests (scripts/e2e-server.sh, E2E_CLAMD=1): clamd's
// protocol on one address and, on a second, POST /off and POST /on to stop
// and start it as a clamd container stops and starts, and POST /db?n=2 to
// raise its signature database's number as an update does.
//
//	go run ./scripts/clamd-standin 127.0.0.1:18950 127.0.0.1:18951
package main

import (
	"log"
	"net/http"
	"os"
	"strconv"

	"hearth/internal/scan/scantest"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: clamd-standin CLAMD_ADDRESS CONTROL_ADDRESS")
	}
	c, err := scantest.Listen(os.Args[1], "")
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /off", func(w http.ResponseWriter, _ *http.Request) { c.Set(false) })
	mux.HandleFunc("POST /on", func(w http.ResponseWriter, _ *http.Request) { c.Set(true) })
	// POST /db?n=2: a signature update (the database number VERSION reports).
	mux.HandleFunc("POST /db", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil {
			http.Error(w, "n", http.StatusBadRequest)
			return
		}
		c.SetDB(n)
	})
	log.Fatal(http.ListenAndServe(os.Args[2], mux))
}
