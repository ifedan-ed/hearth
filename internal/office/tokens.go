package office

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/kv"
)

// An access token is what the engine presents on every WOPI request on
// behalf of one person and one file. It is two parts: 24 random bytes and
// a signature (HMAC-SHA256 with a key derived from the master key) over
// them and the file's id, so a token made up or used for another file is
// refused before anything is read. What it stands for (the Grant) lives in
// Valkey under the token's SHA-256, so it can be revoked and carries
// nothing to read.
//
// Lifetime: tokenIdle after its last use (the engine refreshes its lock
// every ten minutes while a document is open, so an open editor keeps its
// token), and never past tokenMax from when it was issued, the lifetime
// WOPI suggests and the engine is told (access_token_ttl).
const (
	tokenIdle = time.Hour
	tokenMax  = 10 * time.Hour
)

// Grant is what an access token stands for.
type Grant struct {
	FileID int64 `json:"f"`
	// UserID is the person (0 for a public link's visitor).
	UserID int64 `json:"u,omitempty"`
	// ShareID is the public link the document was opened through.
	ShareID int64 `json:"s,omitempty"`
	// Visitor is a link visitor's per-browser id, so co-editors can tell
	// two guests apart.
	Visitor string `json:"v,omitempty"`
	// Name is who the editor shows.
	Name string `json:"n"`
	// Write: the person asked to edit and could when the token was made.
	// The current permission is checked again on every request.
	Write bool `json:"w"`
	// Approved: the document is the approved version of a library's file
	// (approved.go), never the file as it is now.
	Approved bool `json:"a,omitempty"`
	// Expires is the hard end (Unix milliseconds).
	Expires int64 `json:"x"`
}

var errToken = fault.New(401, "bad_token", "The access token is not valid")

// deriveKey makes a purpose-bound key from the master key.
func deriveKey(master []byte, purpose string) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte(purpose))
	return m.Sum(nil)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// tokenKey is where a token's grant is kept.
func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return kv.Prefix + "office:tok:" + hex.EncodeToString(sum[:])
}

// sign is the token's signature part for its random part and file.
func (s *Service) sign(random string, fileID int64) string {
	m := hmac.New(sha256.New, s.signKey)
	m.Write([]byte("wopi\x00" + random + "\x00" + itoa(fileID)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

// issue makes a token for g and keeps the grant.
func (s *Service) issue(ctx context.Context, g Grant) (token string, ttl int64, err error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", 0, err
	}
	random := base64.RawURLEncoding.EncodeToString(b)
	token = random + "." + s.sign(random, g.FileID)
	g.Expires = s.now().Add(tokenMax).UnixMilli()
	raw, err := json.Marshal(g)
	if err != nil {
		return "", 0, err
	}
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(tokenKey(token)).Value(string(raw)).Ex(tokenIdle).Build()).Error(); err != nil {
		return "", 0, err
	}
	return token, g.Expires, nil
}

// grantOf checks a token for a file and returns its grant, extending its
// idle time.
func (s *Service) grantOf(ctx context.Context, token string, fileID int64) (Grant, error) {
	random, mac, ok := strings.Cut(token, ".")
	if !ok || len(token) > 128 || !hmac.Equal([]byte(mac), []byte(s.sign(random, fileID))) {
		return Grant{}, errToken
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(tokenKey(token)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return Grant{}, errToken
	}
	if err != nil {
		return Grant{}, err
	}
	var g Grant
	if json.Unmarshal(raw, &g) != nil || g.FileID != fileID {
		return Grant{}, errToken
	}
	left := time.Until(time.UnixMilli(g.Expires))
	if left <= 0 {
		_ = s.kv.Do(ctx, s.kv.B().Del().Key(tokenKey(token)).Build()).Error()
		return Grant{}, errToken
	}
	_ = s.kv.Do(ctx, s.kv.B().Expire().Key(tokenKey(token)).Seconds(int64(min(left, tokenIdle).Seconds())+1).Build()).Error()
	return g, nil
}

// revoke ends a token at once.
func (s *Service) revoke(ctx context.Context, token string) error {
	return s.kv.Do(ctx, s.kv.B().Del().Key(tokenKey(token)).Build()).Error()
}
