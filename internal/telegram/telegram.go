// Package telegram is the little of Telegram's Bot API that Hearth uses:
// reading a sticker set and downloading its files, for Talk's sticker
// packs (internal/talk stickersets.go; docs/decisions.md, "Talk: sticker
// packs from Telegram"). Only the server ever calls Telegram, with the
// bot token the admin set (TELEGRAM_BOT_TOKEN); a browser or an app
// never does.
//
// The token is part of every address the Bot API has
// (/bot<token>/<method>), and Go's HTTP errors quote the address they
// failed on, so no error from this package carries one: each is made
// here from the method's name and what went wrong (TestNoTokenInErrors).
// Redirects are never followed: an answer that sends the token's address
// elsewhere is an error.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// API is Telegram's own Bot API server; TELEGRAM_API_URL names another
// only for a Bot API server someone runs themselves.
const API = "https://api.telegram.org"

// Client calls the Bot API as one bot.
type Client struct {
	base, token string
	http        *http.Client
}

// New makes a client for the Bot API at base (API, or a self-run
// server's address) with the bot's token. An empty token is no client:
// the caller offers no import then.
func New(base, token string) *Client {
	if token == "" {
		return nil
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// What a caller tells apart.
var (
	// ErrNoSet: Telegram knows no sticker set of that name.
	ErrNoSet = errors.New("telegram: no such sticker set")
	// ErrToken: Telegram refused the bot token (wrong or revoked).
	ErrToken = errors.New("telegram: the bot token was refused")
	// ErrTooLarge: a file is over the caller's limit.
	ErrTooLarge = errors.New("telegram: the file is too large")
)

// Busy is Telegram asking the bot to wait (HTTP 429).
type Busy struct{ After time.Duration }

func (b *Busy) Error() string { return fmt.Sprintf("telegram: asked to wait %s", b.After) }

// Sticker is one sticker of a set as Telegram describes it.
type Sticker struct {
	FileID   string `json:"file_id"`
	Emoji    string `json:"emoji"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Animated bool   `json:"is_animated"`
	Video    bool   `json:"is_video"`
	Size     int64  `json:"file_size"`
}

// Kinds of sticker file.
const (
	Still    = "still"    // a WebP (older sets: a PNG)
	Animated = "animated" // .tgs: a gzipped Lottie animation
	Video    = "video"    // .webm: VP9, maybe with transparency
)

// Kind says which of Telegram's three files a sticker is.
func (s Sticker) Kind() string {
	switch {
	case s.Animated:
		return Animated
	case s.Video:
		return Video
	}
	return Still
}

// Set is a sticker set.
type Set struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Type is "regular" for a set of stickers; "mask" and "custom_emoji"
	// are other things under the same method.
	Type     string    `json:"sticker_type"`
	Stickers []Sticker `json:"stickers"`
}

// setName is what Telegram allows a set's name to be.
var setName = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// SetName reads a set's name from what a person pasted: the name itself,
// or a link to the set (https://t.me/addstickers/<name>, telegram.me,
// tg://addstickers?set=<name>), in lower case. "" when it is neither.
func SetName(pasted string) string {
	s := strings.TrimSpace(pasted)
	if setName.MatchString(s) {
		return strings.ToLower(s)
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	name := ""
	switch host := strings.TrimPrefix(strings.ToLower(u.Host), "www."); {
	case u.Scheme == "tg" && host == "addstickers":
		name = u.Query().Get("set")
	case (u.Scheme == "https" || u.Scheme == "http") && (host == "t.me" || host == "telegram.me"):
		rest, ok := strings.CutPrefix(u.Path, "/addstickers/")
		if !ok {
			return ""
		}
		name = strings.TrimSuffix(rest, "/")
	}
	if !setName.MatchString(name) {
		return ""
	}
	return strings.ToLower(name)
}

// answer is the Bot API's envelope.
type answer struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Code        int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// call asks one method and decodes its result into out.
func (c *Client) call(ctx context.Context, method string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/bot"+c.token+"/"+method+"?"+params.Encode(), nil)
	if err != nil {
		return fmt.Errorf("telegram: %s: the address is not valid", method)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return c.failed(ctx, method, err)
	}
	defer res.Body.Close()
	var a answer
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&a); err != nil {
		return fmt.Errorf("telegram: %s: the answer (HTTP %d) was not understood", method, res.StatusCode)
	}
	switch {
	case a.OK:
		if err := json.Unmarshal(a.Result, out); err != nil {
			return fmt.Errorf("telegram: %s: the result was not understood", method)
		}
		return nil
	case a.Code == http.StatusUnauthorized || a.Code == http.StatusNotFound:
		// 401 for a token Telegram does not know, 404 for one that is
		// not shaped like a token at all.
		return ErrToken
	case a.Code == http.StatusTooManyRequests:
		return &Busy{After: time.Duration(max(a.Parameters.RetryAfter, 1)) * time.Second}
	case a.Code == http.StatusBadRequest && strings.Contains(a.Description, "STICKERSET_INVALID"):
		return ErrNoSet
	}
	return fmt.Errorf("telegram: %s: %d %s", method, a.Code, strings.ReplaceAll(a.Description, c.token, "<token>"))
}

// failed words a request that got no answer, without the address (which
// holds the token).
func (c *Client) failed(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("telegram: %s: %s", what, strings.ReplaceAll(err.Error(), c.token, "<token>"))
}

// StickerSet reads a set by its name.
func (c *Client) StickerSet(ctx context.Context, name string) (Set, error) {
	var s Set
	if !setName.MatchString(name) {
		return s, ErrNoSet
	}
	err := c.call(ctx, "getStickerSet", url.Values{"name": {name}}, &s)
	return s, err
}

// File downloads a file by its id: at most limit bytes, or ErrTooLarge.
func (c *Client) File(ctx context.Context, fileID string, limit int64) ([]byte, error) {
	var f struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	if err := c.call(ctx, "getFile", url.Values{"file_id": {fileID}}, &f); err != nil {
		return nil, err
	}
	// The path is Telegram's to choose; it is only ever joined under the
	// bot's own file address.
	if f.Path == "" || strings.Contains(f.Path, "..") || strings.ContainsAny(f.Path, "?#\\") {
		return nil, errors.New("telegram: getFile: the file's path was not understood")
	}
	if f.Size > limit {
		return nil, ErrTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/file/bot"+c.token+"/"+strings.TrimLeft(f.Path, "/"), nil)
	if err != nil {
		return nil, errors.New("telegram: the file's address is not valid")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.failed(ctx, "the file", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("telegram: the file: HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, c.failed(ctx, "the file", err)
	}
	if int64(len(b)) > limit {
		return nil, ErrTooLarge
	}
	return b, nil
}
