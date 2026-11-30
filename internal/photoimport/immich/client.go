// Package immich reads one Immich account through Immich's own API, for
// `hearth import immich` (internal/photoimport), and can do nothing else.
//
// Read only, twice over (docs/photos.md 9.2):
//
//  1. The transport (policy below): GET and HEAD to the handful of
//     addresses the importer reads, and POST to exactly one,
//     /api/search/metadata (Immich's listing is a search sent by POST; it
//     changes nothing). Every other method and address is refused inside
//     this process, before the network, whatever code asks
//     (TestPolicyRefusesEveryWrite sends every operation in Immich's API
//     document).
//  2. The key (Check): Immich lets a key's permissions be read back
//     (GET /api/api-keys/me). A key holding "all", or any permission that
//     changes something, is refused before anything is read, with the
//     list to tick instead; so is a key that lacks one the run needs.
//
// Built against Immich 3.4 (its OpenAPI document at the v3.4.2 tag and a
// throwaway server of that version, never Maintainer's): the server's major
// version is checked first, and another is refused until tested.
package immich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"hearth/internal/importkit"
)

// Parallel is how many requests go to Immich at once: few, because it is
// a live system in use while the import runs.
const Parallel = 4

// TestedMajor is the Immich major version this reader was built and
// tested against.
const TestedMajor = 3

// uuid is Immich's id form.
const uuid = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

// reads are the addresses GET (and HEAD) may reach: exactly what this
// package asks, nothing more. An allow list, not "any GET": a few of
// Immich's GET addresses start work on the server (a video stream makes
// a transcoding session), and none of those is needed here.
var reads = regexp.MustCompile(`^/api/(` + strings.Join([]string{
	`server/version`,
	`api-keys/me`,
	`users/me`,
	`partners`,
	`assets/statistics`,
	`assets/` + uuid,
	`assets/` + uuid + `/original`,
	`albums`,
	`albums/` + uuid,
	`stacks`,
	`faces`,
}, "|") + `)$`)

// searchPath is the one POST: the listing.
const searchPath = "/api/search/metadata"

// policy is the transport's rule (importkit.Policy).
func policy(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return reads.MatchString(path)
	case http.MethodPost:
		return path == searchPath
	}
	return false
}

// Client is one Immich account, read through its API key.
type Client struct {
	kit  *importkit.Client
	base string
}

// NewClient makes the client for base (https://photos.example.org) with
// key, an API key of the account to copy. transport is nil but in tests.
func NewClient(base, key string, transport http.RoundTripper) (*Client, error) {
	if key == "" {
		return nil, errors.New("the Immich API key is empty")
	}
	c, err := importkit.NewClient(base, importkit.ClientOptions{Allow: policy, Parallel: Parallel, Transport: transport,
		Header: map[string]string{"x-api-key": key, "Accept": "application/json"}})
	if errors.Is(err, importkit.ErrBadURL) {
		return nil, fmt.Errorf("--url: give Immich's address, as https://photos.example.org")
	}
	if err != nil {
		return nil, err
	}
	return &Client{kit: c, base: strings.TrimRight(base, "/")}, nil
}

// Base is the address the client reads.
func (c *Client) Base() string { return c.base }

// getJSON reads one answer into v.
func (c *Client) getJSON(ctx context.Context, path string, v any) error {
	res, err := c.kit.Do(ctx, importkit.Request{Method: http.MethodGet, Path: path}, http.StatusOK)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return decode(res.Body, v)
}

// postJSON sends the one query there is (the search) and reads its answer.
func (c *Client) postJSON(ctx context.Context, path string, body, v any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	res, err := c.kit.Do(ctx, importkit.Request{Method: http.MethodPost, Path: path, Body: string(b),
		Header: map[string]string{"Content-Type": "application/json"}}, http.StatusOK)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return decode(res.Body, v)
}

// decode reads at most 256 MiB of JSON (a page of a thousand assets with
// their details is a few MB).
func decode(r io.Reader, v any) error {
	if err := json.NewDecoder(io.LimitReader(r, 256<<20)).Decode(v); err != nil {
		return fmt.Errorf("immich: reading the answer: %w", err)
	}
	return nil
}

// readPermissions are the permissions a key may hold for the importer to
// use it: each only reads. Anything else (asset.update, album.create,
// "all", ...) could change Immich, so a key holding it is refused, even
// though the transport would refuse the request anyway: the key is
// Maintainer's to make, and one that cannot write is the second wall.
var readPermissions = []string{
	"asset.read", "asset.view", "asset.download", "asset.statistics", "assetFile.read", "assetFile.download",
	"album.read", "album.statistics", "archive.read", "face.read", "person.read", "person.statistics", "stack.read",
	"tag.read", "memory.read", "partner.read", "timeline.read", "user.read", "server.about", "library.read",
}

// Needs is what a run reads, so the key can be checked for exactly that.
type Needs struct {
	Albums, People bool
}

// Required are the permissions a run needs.
func Required(n Needs) []string {
	out := []string{"asset.read", "asset.download", "asset.statistics", "user.read", "stack.read", "partner.read"}
	if n.Albums {
		out = append(out, "album.read")
	}
	if n.People {
		out = append(out, "person.read", "face.read")
	}
	return out
}

// ErrKey is a key refused by Check.
var ErrKey = errors.New("immich: the API key is refused")

// Version is the server's version.
type Version struct {
	Major, Minor, Patch int
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Check reads the server's version and the key's permissions and refuses
// anything but a tested major version and a key that only reads (and
// holds what n needs). It is the first thing a run does.
func (c *Client) Check(ctx context.Context, n Needs) (Version, error) {
	var v Version
	if err := c.getJSON(ctx, "/api/server/version", &v); err != nil {
		return v, fmt.Errorf("reading Immich's version: %w", err)
	}
	if v.Major != TestedMajor {
		return v, fmt.Errorf("Immich %s: this importer is tested with Immich %d.x only", v, TestedMajor)
	}
	var key struct {
		Permissions []string `json:"permissions"`
	}
	if err := c.getJSON(ctx, "/api/api-keys/me", &key); err != nil {
		if importkit.IsStatus(err, http.StatusUnauthorized) || importkit.IsStatus(err, http.StatusForbidden) {
			return v, fmt.Errorf("%w: Immich does not accept it (%v)", ErrKey, err)
		}
		return v, fmt.Errorf("reading the key's permissions: %w", err)
	}
	return v, checkPermissions(key.Permissions, Required(n))
}

// checkPermissions is Check's rule: only read permissions, and every one
// required.
func checkPermissions(have, required []string) error {
	var writes, missing []string
	for _, p := range have {
		if !slices.Contains(readPermissions, p) {
			writes = append(writes, p)
		}
	}
	for _, p := range required {
		if !slices.Contains(have, p) {
			missing = append(missing, p)
		}
	}
	switch {
	case len(writes) > 0:
		return fmt.Errorf("%w: it may change Immich (%s). Make a key in Immich (Account settings, API keys) with only these: %s",
			ErrKey, strings.Join(writes, ", "), strings.Join(required, ", "))
	case len(missing) > 0:
		return fmt.Errorf("%w: it lacks %s. Make a key with only these: %s", ErrKey, strings.Join(missing, ", "), strings.Join(required, ", "))
	}
	return nil
}
