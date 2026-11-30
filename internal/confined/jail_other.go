//go:build !amd64

package confined

import (
	"errors"

	"golang.org/x/sys/unix"
)

// jailFilter: only x86-64 has the jail's list so far (Hearth's server);
// elsewhere the jail refuses to start a program rather than run it
// without its filter.
func jailFilter() ([]unix.SockFilter, error) {
	return nil, errors.New("no system call filter for this architecture")
}
