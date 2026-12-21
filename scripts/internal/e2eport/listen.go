// Package e2eport starts browser-test helpers on the socket the kernel
// selected. The listener stays open while the parent learns its port.
package e2eport

import (
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
)

// Listen leaves room for services whose ports the test workers already
// know, even when those services start later (notably browser push).
func Listen(address string) (net.Listener, error) {
	_, port, err := net.SplitHostPort(address)
	if err != nil || port != "0" {
		return net.Listen("tcp", address)
	}
	planned := make(map[int]bool)
	for _, name := range []string{
		"E2E_PORT", "E2E_WEBPUSH_PORT", "E2E_PDF_TSA_PORT",
		"E2E_CLAMD_PORT", "E2E_CLAMD_CONTROL_PORT", "E2E_CALLS_PORT", "E2E_CALLS_TCP_PORT",
	} {
		if p, err := strconv.Atoi(os.Getenv(name)); err == nil {
			planned[p] = true
		}
	}
	return pick(address, func(p int) bool { return planned[p] })
}

func pick(address string, reserved func(int) bool) (net.Listener, error) {
	for {
		ln, err := net.Listen("tcp", address)
		if err != nil {
			return nil, err
		}
		if !reserved(ln.Addr().(*net.TCPAddr).Port) {
			return ln, nil
		}
		// Keep rejected sockets until the next choice is bound. Each
		// planned port can therefore be returned at most once.
		defer ln.Close()
	}
}

// Serve accepts the original ADDRESS argument and an optional file for
// the assigned port. A failed bind writes no readiness signal.
func Serve(args []string, handler http.Handler) error {
	ln, err := open(args)
	if err != nil {
		return err
	}
	return http.Serve(ln, handler)
}

func open(args []string) (net.Listener, error) {
	if len(args) != 2 && len(args) != 3 {
		return nil, errors.New("expected ADDRESS [PORT_FILE]")
	}
	ln, err := Listen(args[1])
	if err != nil {
		return nil, err
	}
	if len(args) == 3 {
		port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
		if err := os.WriteFile(args[2], []byte(port), 0o600); err != nil {
			ln.Close()
			return nil, err
		}
	}
	return ln, nil
}
