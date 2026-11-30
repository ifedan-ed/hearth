package ncimport

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"hearth/internal/importkit"
)

// readMethods are the only HTTP methods the importer may send to the
// source: reading, listing, querying. Anything else (PUT, DELETE, MOVE,
// PROPPATCH, POST, ...) could change the Nextcloud being copied, which the
// importer must never be able to do, whatever a later change to it does.
// importkit's transport applies it before the network.
var readMethods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodOptions: true,
	"PROPFIND": true, "REPORT": true, "SEARCH": true,
}

func readOnly(method, _ string) bool { return readMethods[method] }

// Client talks to one Nextcloud account as a client would, with an app
// password, through importkit's read-only, polite client.
type Client struct {
	*importkit.Client
	base string
	user string
}

// NewClient makes the client for base (https://cloud.example.org) and the
// account user, with secret its app password. parallel is how many
// requests may run at once.
func NewClient(base, user, secret string, parallel int, transport http.RoundTripper) (*Client, error) {
	if user == "" || secret == "" {
		return nil, errors.New("the Nextcloud account and its app password are both needed")
	}
	c, err := importkit.NewClient(base, importkit.ClientOptions{Allow: readOnly, Parallel: parallel, Transport: transport,
		Auth: func(r *http.Request) { r.SetBasicAuth(user, secret) },
		// Nextcloud's OCS and app APIs answer JSON only to callers that
		// say they are one.
		Header: map[string]string{"OCS-APIRequest": "true"}})
	if errors.Is(err, importkit.ErrBadURL) {
		return nil, fmt.Errorf("--url: give the Nextcloud's address, as https://cloud.example.org")
	}
	if err != nil {
		return nil, err
	}
	return &Client{Client: c, base: strings.TrimRight(base, "/"), user: user}, nil
}
