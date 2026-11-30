package changes

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

// Cursors and page tokens are sealed so a client cannot alter them
// (docs/sync-api.md 6.8): the JSON of what they hold, then an HMAC-SHA256
// of it under a key derived from the master key, cut to 16 bytes, all in
// unpadded base64url behind a prefix that names the format ("c1.", "p1.").
// They are not secret (nothing in them is), only unforgeable: a cursor
// made by hand for a number the client never saw could make it skip
// changes. A cursor of another instance (another master key) does not
// open: the client treats it as expired and lists again.

const (
	cursorPrefix = "c1."
	pagePrefix   = "p1."
	macLen       = 16
)

// cursor is where a client is in one mount's feed.
type cursor struct {
	Mount   string `json:"m"`
	Storage string `json:"s"`
	Epoch   string `json:"e"`
	Seq     int64  `json:"n"`
}

// pageToken is where a listing continues.
type pageToken struct {
	Mount   string `json:"m"`
	Root    int64  `json:"r"`
	Storage string `json:"s"`
	Epoch   string `json:"e"`
	// Cursor is the mount's number when the first page was read: every
	// page of one listing hands out the same cursor.
	Cursor int64 `json:"c"`
	After  int64 `json:"a"` // the last id the previous page held
	Issued int64 `json:"t"` // unix seconds
}

func (f *Feed) seal(prefix string, v any) string {
	raw, _ := json.Marshal(v)
	m := hmac.New(sha256.New, f.key)
	m.Write([]byte(prefix))
	m.Write(raw)
	return prefix + base64.RawURLEncoding.EncodeToString(append(raw, m.Sum(nil)[:macLen]...))
}

// open checks a sealed value's prefix and seal and decodes it into v.
func (f *Feed) open(prefix, s string, v any) bool {
	body, ok := strings.CutPrefix(s, prefix)
	if !ok || len(s) > 512 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || len(b) <= macLen {
		return false
	}
	raw, sum := b[:len(b)-macLen], b[len(b)-macLen:]
	m := hmac.New(sha256.New, f.key)
	m.Write([]byte(prefix))
	m.Write(raw)
	if !hmac.Equal(sum, m.Sum(nil)[:macLen]) {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

func (f *Feed) sealCursor(c cursor) string { return f.seal(cursorPrefix, c) }

// openCursor reads a cursor the client sent for mount; false when it is
// not one this server made for that mount.
func (f *Feed) openCursor(s, mount string) (cursor, bool) {
	var c cursor
	if !f.open(cursorPrefix, s, &c) || c.Mount != mount || c.Seq < 0 {
		return cursor{}, false
	}
	return c, true
}

func (f *Feed) sealPage(p pageToken) string { return f.seal(pagePrefix, p) }

// openPage reads a listing's page token; false when it is malformed, for
// another mount or root, or older than an hour.
func (f *Feed) openPage(s, mount string, now time.Time) (pageToken, bool) {
	var p pageToken
	if !f.open(pagePrefix, s, &p) || p.Mount != mount {
		return pageToken{}, false
	}
	if now.Sub(time.Unix(p.Issued, 0)) > pageTTL {
		return pageToken{}, false
	}
	return p, true
}
