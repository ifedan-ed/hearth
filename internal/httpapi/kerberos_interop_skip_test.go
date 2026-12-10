//go:build !kerberos_interop

package httpapi_test

import "testing"

// The directory interop tests (kerberos_interop_test.go) start an Active
// Directory DC and a FreeIPA server in Docker: minutes and gigabytes, so
// they build only with -tags kerberos_interop. Elsewhere they say so.
const interopSkip = "needs -tags kerberos_interop and Docker (an AD DC and a FreeIPA server in containers): " +
	"the test runner go-test WORKTREE ./internal/httpapi/ -tags kerberos_interop -run 'TestKerberos(ActiveDirectory|FreeIPA)'"

func TestKerberosActiveDirectory(t *testing.T) { t.Skip(interopSkip) }
func TestKerberosFreeIPA(t *testing.T)         { t.Skip(interopSkip) }
