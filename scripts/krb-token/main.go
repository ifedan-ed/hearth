// Command krb-token makes Kerberos test material for the browser tests
// (web/e2e/kerberos.spec.ts): a test realm's service keytab and fresh
// Negotiate headers for its users, as a browser on one of its computers
// would send them, from internal/kerberos/krbtest. No KDC is involved;
// the proof against a real one is internal/httpapi's TestKerberosRealKDC.
//
//	go run ./scripts/krb-token -realm CORP.EXAMPLE -host localhost -user alice -n 3
//
// prints {"keytab": "<base64>", "spn": "HTTP/localhost@CORP.EXAMPLE",
// "headers": ["Negotiate ...", ...]}. Each header is good once: Hearth
// refuses a replay. Never for a real realm: the keytab's key is fixed.
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"hearth/internal/kerberos/krbtest"
)

// fail is krbtest's TB for a program: a failure ends it.
type fail struct{}

func (fail) Helper()                        {}
func (fail) Fatal(args ...any)              { fmt.Fprintln(os.Stderr, args...); os.Exit(1) }
func (fail) Fatalf(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...); os.Exit(1) }

func main() {
	realm := flag.String("realm", "CORP.EXAMPLE", "the test realm")
	host := flag.String("host", "localhost", "the host browsers open (the service principal is HTTP/<host>)")
	user := flag.String("user", "", "the user the headers are for")
	n := flag.Int("n", 1, "how many headers")
	flag.Parse()
	r := krbtest.New(fail{}, *realm, *host)
	out := struct {
		Keytab  string   `json:"keytab"`
		SPN     string   `json:"spn"`
		Headers []string `json:"headers"`
	}{Keytab: base64.StdEncoding.EncodeToString(r.Keytab(fail{})), SPN: r.SPN(), Headers: []string{}}
	for range *n {
		if *user != "" {
			out.Headers = append(out.Headers, r.Token(fail{}, krbtest.Ticket{Client: *user}).Header())
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}
