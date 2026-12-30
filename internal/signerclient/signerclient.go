// Package signerclient is Hearth's side of the profile signer
// (cmd/hearth-signer, internal/signer): it sends the contacts and
// calendars profile to be signed, and carries Administration's view and
// choices to the signer. Hearth holds only the address and the shared
// secret (SIGNER_URL, SIGNER_SECRET_FILE), never a signing key.
package signerclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"hearth/internal/signer/api"
	"hearth/internal/telemetry"
)

// ErrUnsigned is Sign's answer when the signer signs nothing now (the
// admins chose Unsigned, or the chosen certificate is missing or not
// usable): the profile goes out unsigned, as without a signer.
var ErrUnsigned = errors.New("signerclient: the signer signs nothing now")

// Refused is the signer's answer for a request it will not do: a profile
// that is not a contacts or calendar profile for this server, a
// certificate upload it cannot use, a mode it cannot choose. Message is
// the signer's own words, fit for an admin.
type Refused struct {
	Status  int
	Code    string
	Message string
}

func (e *Refused) Error() string {
	return fmt.Sprintf("signer refused (%d %s): %s", e.Status, e.Code, e.Message)
}

// Client talks to one signer.
type Client struct {
	base   string
	secret string
	http   *http.Client
}

// New is a client for the signer at base with the shared secret; nil when
// base is empty (no signer: profiles go out unsigned).
func New(base, secret string) *Client {
	if base == "" {
		return nil
	}
	// The signer answers in milliseconds; a profile download waits for it,
	// so it may not wait long.
	return &Client{base: strings.TrimRight(base, "/"), secret: secret, http: &http.Client{Timeout: 5 * time.Second, Transport: telemetry.Transport("signer", nil)}}
}

// Sign answers the profile signed (CMS signed-data, DER), ErrUnsigned, a
// *Refused, or an error reaching the signer.
func (c *Client) Sign(ctx context.Context, profile []byte) ([]byte, error) {
	resp, err := c.do(ctx, http.MethodPost, api.PathSign, api.MediaProfile, profile)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		// A signed profile is the plist plus a few certificates: well under
		// four times the plist's own cap.
		return readCapped(resp.Body, 4*api.MaxProfile)
	}
	return nil, refusal(resp)
}

// Status is what the signer has.
func (c *Client) Status(ctx context.Context) (api.Status, error) {
	return c.status(ctx, http.MethodGet, api.PathStatus, nil)
}

// SetMode chooses the certificate (api.ModeName).
func (c *Client) SetMode(ctx context.Context, m api.ModeName) (api.Status, error) {
	return c.status(ctx, http.MethodPut, api.PathMode, api.ModeRequest{Mode: m})
}

// Upload gives the signer a certificate and key (a PKCS #12 file with its
// password, or PEM) and makes it the mode. Hearth keeps no copy.
func (c *Client) Upload(ctx context.Context, file []byte, password string) (api.Status, error) {
	return c.status(ctx, http.MethodPut, api.PathUploaded, api.UploadRequest{File: file, Password: password})
}

// RemoveUploaded has the signer forget the uploaded certificate.
func (c *Client) RemoveUploaded(ctx context.Context) (api.Status, error) {
	return c.status(ctx, http.MethodDelete, api.PathUploaded, nil)
}

// status sends a JSON request (body nil: none) and reads a Status.
func (c *Client) status(ctx context.Context, method, path string, body any) (api.Status, error) {
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return api.Status{}, err
		}
	}
	resp, err := c.do(ctx, method, path, "application/json", raw)
	if err != nil {
		return api.Status{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return api.Status{}, refusal(resp)
	}
	var st api.Status
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return api.Status{}, fmt.Errorf("signerclient: status: %w", err)
	}
	return st, nil
}

func (c *Client) do(ctx context.Context, method, path, contentType string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("signerclient: %w", err)
	}
	return resp, nil
}

// refusal turns an answer other than 200 into ErrUnsigned or *Refused.
func refusal(resp *http.Response) error {
	var e api.Error
	_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&e)
	if resp.StatusCode == http.StatusConflict && e.Code == api.CodeUnsigned {
		return ErrUnsigned
	}
	if e.Code == "" {
		e.Code, e.Message = "http", http.StatusText(resp.StatusCode)
	}
	return &Refused{Status: resp.StatusCode, Code: e.Code, Message: e.Message}
}

// readCapped reads at most limit bytes and refuses more.
func readCapped(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("signerclient: the signed profile is larger than expected")
	}
	return b, nil
}
