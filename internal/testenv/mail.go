package testenv

import (
	"os"
	"strings"
	"testing"
)

// Mail returns the named settings of the throwaway mail server
// (scripts/mail-server.sh prints them: MAIL_TEST_JMAP_URL,
// MAIL_TEST_ADMIN_TOKEN, MAIL_TEST_IMAP, ...), in the order asked.
//
// A test without one of them is skipped, as tests without Postgres are:
// a plain `go test` has no mail server, and another JMAP server chosen
// with MAIL_TEST_IMAGE may lack a part (Stalwart 1.0 has no plain
// listeners). But when the server is a Hearth Mail build the script says
// so (MAIL_TEST_HEARTH_MAIL names the image), and then a missing setting
// fails the test: Hearth Mail is the server Hearth is proven against, and
// a run against it must never pass by skipping what it was started for.
func Mail(t testing.TB, keys ...string) []string {
	t.Helper()
	out, missing := make([]string, len(keys)), []string{}
	for i, k := range keys {
		if out[i] = os.Getenv(k); out[i] == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return out
	}
	if image := os.Getenv("MAIL_TEST_HEARTH_MAIL"); image != "" {
		t.Fatalf("%s not set though the mail server is Hearth Mail (%s): scripts/mail-server.sh gives it", strings.Join(missing, ", "), image)
	}
	t.Skipf("%s not set; run scripts/test.sh (it starts scripts/mail-server.sh)", strings.Join(missing, ", "))
	return nil
}
