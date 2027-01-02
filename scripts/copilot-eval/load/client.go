// Package load puts the evaluation corpus into a Hearth through its own
// API, as people would put it there: the two accounts (made by the admin),
// a team and two team folders, every file uploaded, notes imported, mail
// appended to a test mailbox that Ada connects, events and contacts
// imported, tasks added, three sites with pages and an equipment
// register, and two files shared with Ada and unshared again.
//
// It refuses any address but localhost: the corpus goes into throwaway
// test servers only, never a live one.
package load

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"time"
)

// Client is one signed-in person on the Hearth under test.
type Client struct {
	base string
	hc   *http.Client
	csrf string
	// ID is the account's id.
	ID int64
}

// SignIn signs a person in.
func SignIn(base, login, password string) (*Client, error) {
	jar, _ := cookiejar.New(nil)
	c := &Client{base: base, hc: &http.Client{Jar: jar, Timeout: 5 * time.Minute}}
	var out struct {
		CSRF string `json:"csrf"`
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	if err := c.JSON("POST", "/api/v1/auth/signin", map[string]string{"login": login, "password": password}, &out); err != nil {
		return nil, fmt.Errorf("signing in %s: %w", login, err)
	}
	c.csrf, c.ID = out.CSRF, out.User.ID
	return c, nil
}

// Error is an answer that was not a success.
type Error struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %.300s", e.Method, e.Path, e.Status, e.Body)
}

// Do sends a request with a body of the given type and returns the
// answer's body (an error for anything but 2xx).
func (c *Client) Do(method, path, contentType string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Origin", c.base)
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		return nil, &Error{Method: method, Path: path, Status: res.StatusCode, Body: string(raw)}
	}
	return raw, nil
}

// Stream sends a JSON request and returns the open answer (the
// Copilot's event stream); the caller closes it.
func (c *Client) Stream(path string, in any) (*http.Response, error) {
	raw, _ := json.Marshal(in)
	req, err := http.NewRequest("POST", c.base+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.base)
	req.Header.Set("X-CSRF-Token", c.csrf)
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return nil, &Error{Method: "POST", Path: path, Status: res.StatusCode, Body: string(b)}
	}
	return res, nil
}

// JSON sends in as JSON (nil: no body) and decodes the answer into out
// (nil: ignored).
func (c *Client) JSON(method, path string, in, out any) error {
	var body io.Reader
	ct := ""
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ct = bytes.NewReader(raw), "application/json"
	}
	raw, err := c.Do(method, path, ct, body)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// q escapes a query value.
func q(s string) string { return url.QueryEscape(s) }
