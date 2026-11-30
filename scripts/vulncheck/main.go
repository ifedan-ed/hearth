// Command vulncheck runs govulncheck's JSON output through the list of
// accepted findings (scripts/vulncheck/accepted.txt: one OSV id per line
// with the reason after it) and fails on anything else that the code
// actually reaches. CI runs:
//
//	go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -format json ./... | go run ./scripts/vulncheck
//
// A scan that never loaded the code (govulncheck built with an older Go
// than go.mod asks for, a package that does not compile) prints only its
// config and errors on stderr, and the pipe would pass on that silence.
// govulncheck writes its SBOM message only once the packages have loaded,
// so input without one is a failed scan, never a clean one.
package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

//go:embed accepted.txt
var acceptedList string

func main() {
	accepted := map[string]bool{}
	for _, line := range strings.Split(acceptedList, "\n") {
		if f := strings.Fields(line); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
			accepted[f[0]] = true
		}
	}
	dec := json.NewDecoder(bufio.NewReader(os.Stdin))
	found := map[string]bool{}
	scanned := false
	for {
		var msg struct {
			SBOM    json.RawMessage `json:"SBOM"`
			Finding *struct {
				OSV   string `json:"osv"`
				Trace []struct {
					Function string `json:"function"`
				} `json:"trace"`
			} `json:"finding"`
		}
		if err := dec.Decode(&msg); err == io.EOF {
			break
		} else if err != nil {
			fmt.Fprintln(os.Stderr, "vulncheck: bad input:", err)
			os.Exit(2)
		}
		if msg.SBOM != nil {
			scanned = true
		}
		// Only findings the code reaches (a trace down to a function).
		if f := msg.Finding; f != nil && len(f.Trace) > 0 && f.Trace[0].Function != "" {
			found[f.OSV] = true
		}
	}
	if !scanned {
		fmt.Fprintln(os.Stderr, "vulncheck: govulncheck did not scan the code (no SBOM message); see its errors above")
		os.Exit(2)
	}
	var bad []string
	for id := range found {
		if accepted[id] {
			fmt.Println("accepted:", id)
		} else {
			bad = append(bad, id)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		fmt.Println("vulnerable:", strings.Join(bad, " "), "(see https://pkg.go.dev/vuln/<id>)")
		os.Exit(1)
	}
	fmt.Println("no unaccepted vulnerabilities")
}
