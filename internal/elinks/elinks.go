// Package elinks keeps end-to-end public links: links to a file or
// folder inside an end-to-end folder (docs/encryption.md, "Public links
// (end to end)"; decisions.md, "End-to-end public links").
//
// The server never holds the key. The maker's browser makes the link's
// secret (the address's fragment), seals a manifest of what the link
// shows under the key derived from it (and from a password, if the link
// has one), and sends the sealed manifest, a verifier (SHA-256 of the
// access proof derived from the key) and a keep (the secrets sealed under
// the folder key, for the folder's members). A visitor's browser sends the
// proof once (Unlock): the server compares its hash with the verifier, on
// the link password ladder, and answers with the sealed manifest and a
// cookie that lets the following ranged reads of sealed bytes through
// without the ladder.
//
// What is checked here: the maker reaches the item and may share it, the
// generation is the folder's current one, the organisation's sharing
// policy (O5) at making and at every opening, the end, and that the bytes
// asked for are below the linked item. A new folder generation deletes
// older links in the statement that stores it (files.PutE2EEMetadata).
//
// This is not a share (internal/shares): a share's token also opens
// WebDAV, the sync apps' public paths and server previews, none of
// which can or should serve these bytes.
package elinks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/e2ee"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/orgpolicy"
)

// Sizes of what a link holds (docs/encryption.md).
const (
	// MaxManifest bounds a sealed manifest: the core's 16 MiB limit for
	// its JSON, plus its header and tag.
	MaxManifest = 16<<20 + 5 + 12 + 16
	keepLen     = 5 + 12 + 64 + 16
	saltLen     = 16
	verifierLen = 32
	proofLen    = 32
	tokenLen    = 22
)

// Refusals.
var (
	ErrGone        = fault.New(404, "link_not_found", "This link does not exist or has expired")
	ErrWrongKey    = fault.New(403, "wrong_password", "Wrong password")
	ErrLocked      = fault.New(401, "link_locked", "Open the link first")
	ErrNotE2EE     = fault.Invalid("elink_not_e2ee", "Only items in an end-to-end encrypted folder get these links")
	ErrStale       = fault.Conflict("elink_stale", "The folder changed its key; open it again")
	ErrBadLink     = fault.Invalid("elink_invalid", "The link's data is not valid")
	ErrTokenTaken  = fault.Conflict("elink_token", "Try again")
	ErrNotAllowed  = fault.Forbidden
	errBadPathPart = fault.Invalid("elink_path", "Not a path inside the link")
)

// tokenRE is a token's shape: 22 of publink's letters and digits.
var tokenRE = regexp.MustCompile(`^[A-HJ-NP-Za-km-z2-9]{22}$`)

// nameRE is a server name inside an end-to-end folder.
var nameRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidToken says whether s has a token's shape.
func ValidToken(s string) bool { return tokenRE.MatchString(s) }

// link is a link's row without its sealed manifest, which may have 16 MiB:
// Unlock alone reads that.
type link store.E2EELinkByTokenRow

// ELink is an end-to-end link as the folder's members see it (never its
// verifier; its manifest and keep travel only where they are needed).
type ELink struct {
	ID          int64      `json:"id"`
	Token       string     `json:"token"`
	Entry       int64      `json:"entry"`
	Folder      int64      `json:"folder"`
	Gen         int64      `json:"gen"`
	Dir         bool       `json:"dir"`
	HasPassword bool       `json:"hasPassword"`
	Download    bool       `json:"download"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	// Mine: the asker made it.
	Mine bool `json:"mine"`
}

func linkOut(r link, asker int64) ELink {
	return ELink{ID: r.ID, Token: r.Token, Entry: r.EntryID, Folder: r.FolderID, Gen: r.Gen, Dir: r.IsDir, HasPassword: r.Salt != nil,
		Download: r.Download, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, Mine: r.CreatedBy == asker}
}

// LinkInfo is what a visitor's page learns before the key is proven: enough
// to ask for a password and derive the key, nothing about the contents.
type LinkInfo struct {
	Token       string     `json:"token"`
	Dir         bool       `json:"dir"`
	HasPassword bool       `json:"hasPassword"`
	Salt        []byte     `json:"salt,omitempty"`
	Download    bool       `json:"download"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
}

// Service keeps the links.
type Service struct {
	pool  *pgxpool.Pool
	files *files.Service
	tries *tries.Counter
	// policy is the people's policies (O5); nil: none (tests).
	policy *orgpolicy.Cache
	// cookieKey signs the cookie that remembers an unlock.
	cookieKey []byte
	now       func() time.Time
}

// New makes the Service. masterKey keys the unlock cookies (derived for
// this purpose alone).
func New(pool *pgxpool.Pool, fs *files.Service, t *tries.Counter, masterKey []byte) *Service {
	m := hmac.New(sha256.New, masterKey)
	m.Write([]byte("hearth e2ee link cookie v1"))
	return &Service{pool: pool, files: fs, tries: t, cookieKey: m.Sum(nil), now: time.Now}
}

// SetPolicy wires in the organisation's sharing policy. Start-up only.
func (s *Service) SetPolicy(c *orgpolicy.Cache) { s.policy = c }

func (s *Service) sharingOf(ctx context.Context, userID int64) (orgpolicy.Sharing, error) {
	if s.policy == nil {
		return orgpolicy.Sharing{}, nil
	}
	e, err := s.policy.For(ctx, userID)
	return e.Sharing, err
}

// ------------------------------------------------------------ members --

// CreateRequest is a new link as the maker's device made it.
type CreateRequest struct {
	// Path is the item, in the maker's tree.
	Path string
	// Token is the link's name, chosen on the device (it is sealed into
	// the manifest and keep, so it must be known before them).
	Token string
	// Gen is the folder key generation the keep is sealed under.
	Gen      int64
	Salt     []byte
	Verifier []byte
	Manifest []byte
	Keep     []byte
	Download bool
	Expires  *time.Time
}

// folderOf finds the end-to-end folder at or above p as u sees it, with
// its current generation.
func (s *Service) folderOf(ctx context.Context, u files.User, p string) (files.E2EEFolder, int64, error) {
	f, err := s.files.E2EEMetadata(ctx, u, p)
	if err != nil {
		if errors.Is(err, files.ErrNotFound) {
			return f, 0, ErrNotE2EE
		}
		return f, 0, err
	}
	return f, e2ee.EnvelopeGen(f.Envelope), nil
}

// Create stores a new link, made by u.
func (s *Service) Create(ctx context.Context, u files.User, r CreateRequest) (ELink, error) {
	if !ValidToken(r.Token) || len(r.Verifier) != verifierLen || (r.Salt != nil && len(r.Salt) != saltLen) ||
		!sealed(r.Manifest, "HRTL", MaxManifest) || len(r.Keep) != keepLen || !bytes.HasPrefix(r.Keep, []byte("HRTN\x01")) {
		return ELink{}, ErrBadLink
	}
	if r.Expires != nil && !r.Expires.After(s.now()) {
		return ELink{}, fault.Invalid("link_expires", "The end must be in the future")
	}
	n, err := s.files.Stat(ctx, u, r.Path)
	if err != nil {
		return ELink{}, err
	}
	if !n.Perm.Has(files.PermShare) {
		return ELink{}, ErrNotAllowed
	}
	f, gen, err := s.folderOf(ctx, u, r.Path)
	if err != nil {
		return ELink{}, err
	}
	if gen != r.Gen {
		return ELink{}, ErrStale
	}
	sh, err := s.sharingOf(ctx, u.ID)
	if err != nil {
		return ELink{}, err
	}
	end, err := sh.NewLink(r.Salt != nil, r.Expires, s.now())
	if err != nil {
		return ELink{}, err
	}
	var row link
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// The generation once more, with the folder's metadata held: a new
		// one stored since it was read above ends the older one's links.
		env, err := q.LockCryptMetadata(ctx, f.ID)
		if db.NotFound(err) || err == nil && e2ee.EnvelopeGen(env) != gen {
			return ErrStale
		}
		if err != nil {
			return err
		}
		made, err := q.CreateE2EELink(ctx, store.CreateE2EELinkParams{Token: r.Token, FolderID: f.ID, EntryID: n.ID, Gen: gen,
			IsDir: n.IsDir, Salt: r.Salt, Verifier: r.Verifier, Manifest: r.Manifest, Keep: r.Keep, Download: r.Download, ExpiresAt: end,
			CreatedBy: u.ID})
		row = link(made)
		return err
	})
	if isUnique(err) {
		return ELink{}, ErrTokenTaken
	}
	return linkOut(row, u.ID), err
}

// sealed checks a sealed blob's shape: its magic and version, and size.
func sealed(b []byte, magic string, max int) bool {
	return len(b) > 5+12+16 && len(b) <= max && bytes.HasPrefix(b, append([]byte(magic), 1))
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// Of lists the links of the end-to-end folder at or above p, for someone
// who can read its metadata.
func (s *Service) Of(ctx context.Context, u files.User, p string) ([]ELink, error) {
	f, _, err := s.folderOf(ctx, u, p)
	if err != nil {
		return nil, err
	}
	rows, err := store.New(s.pool).E2EELinksOfFolder(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ELink, len(rows))
	for i, r := range rows {
		out[i] = linkOut(link(r), u.ID)
	}
	return out, nil
}

// manage finds a link that u may change: its maker, or someone who may
// share the end-to-end folder it is in (its owner).
func (s *Service) manage(ctx context.Context, u files.User, id int64) (link, error) {
	row, err := store.New(s.pool).E2EELink(ctx, id)
	r := link(row)
	if db.NotFound(err) {
		return r, fault.NotFound
	}
	if err != nil || r.CreatedBy == u.ID {
		return r, err
	}
	p, _, err := s.files.PathOfID(ctx, u, r.FolderID)
	if err != nil {
		return r, fault.NotFound
	}
	n, err := s.files.Stat(ctx, u, p)
	if err != nil || !n.Perm.Has(files.PermShare) {
		return r, fault.NotFound
	}
	return r, nil
}

// SetOptions changes a link's view only or download, and its end; the
// end is judged against the maker's policy, counted from the making.
func (s *Service) SetOptions(ctx context.Context, u files.User, id int64, download bool, expires *time.Time) (ELink, error) {
	r, err := s.manage(ctx, u, id)
	if err != nil {
		return ELink{}, err
	}
	if expires != nil && !expires.After(s.now()) {
		return ELink{}, fault.Invalid("link_expires", "The end must be in the future")
	}
	sh, err := s.sharingOf(ctx, r.CreatedBy)
	if err != nil {
		return ELink{}, err
	}
	end, err := sh.NewLink(r.Salt != nil, expires, r.CreatedAt)
	if err != nil {
		return ELink{}, err
	}
	row, err := store.New(s.pool).SetE2EELinkOptions(ctx, store.SetE2EELinkOptionsParams{ID: id, Download: download, ExpiresAt: end})
	return linkOut(link(row), u.ID), err
}

// Revoke deletes a link: its address stops working at once.
func (s *Service) Revoke(ctx context.Context, u files.User, id int64) error {
	if _, err := s.manage(ctx, u, id); err != nil {
		return err
	}
	_, err := store.New(s.pool).DeleteE2EELink(ctx, id)
	return err
}

// SetManifest stores a manifest a member's device sealed again after it
// changed the folder (path: the folder, as that member sees it). Only
// someone who may change the folder, and only for a link of the folder's
// current generation.
func (s *Service) SetManifest(ctx context.Context, u files.User, p string, id int64, manifest []byte) error {
	if !sealed(manifest, "HRTL", MaxManifest) {
		return ErrBadLink
	}
	f, gen, err := s.folderOf(ctx, u, p)
	if err != nil {
		return err
	}
	if !f.Write {
		return ErrNotAllowed
	}
	n, err := store.New(s.pool).SetE2EELinkManifest(ctx, store.SetE2EELinkManifestParams{Manifest: manifest, ID: id, FolderID: f.ID, Gen: gen})
	if err == nil && n == 0 {
		return fault.NotFound
	}
	return err
}

// ------------------------------------------------------------ visitors --

// live is a link a visitor may use now: it exists, has not ended, its
// maker's policy allows it, and its maker is still an account.
func (s *Service) live(ctx context.Context, token string) (link, files.User, error) {
	if !ValidToken(token) {
		return link{}, files.User{}, ErrGone
	}
	q := store.New(s.pool)
	row, err := q.E2EELinkByToken(ctx, token)
	r := link(row)
	if db.NotFound(err) {
		return r, files.User{}, ErrGone
	}
	if err != nil {
		return r, files.User{}, err
	}
	if r.ExpiresAt != nil && !r.ExpiresAt.After(s.now()) {
		return r, files.User{}, ErrGone
	}
	sh, err := s.sharingOf(ctx, r.CreatedBy)
	if err != nil {
		return r, files.User{}, err
	}
	if !sh.LinkWorks(r.Salt != nil, r.CreatedAt, r.ExpiresAt) {
		return r, files.User{}, ErrGone
	}
	maker, err := q.GetUser(ctx, r.CreatedBy)
	if err != nil || maker.DisabledAt != nil {
		return r, files.User{}, ErrGone
	}
	return r, files.User{ID: maker.ID, Username: maker.Username}, nil
}

// lent is where the linked item is for the link's maker, who must still
// reach it and may still share it on (a share taken away or lowered, a
// folder moved out of reach): otherwise the link is gone, as any other
// link is (files.Standing).
func (s *Service) lent(ctx context.Context, maker files.User, r link) (string, error) {
	perm, err := s.files.RightsOf(ctx, maker, r.EntryID)
	if err != nil || !perm.Has(files.PermShare) {
		return "", ErrGone
	}
	p, _, err := s.files.PathOfID(ctx, maker, r.EntryID)
	if err != nil {
		return "", ErrGone
	}
	return p, nil
}

// Peek is a link's LinkInfo for its page.
func (s *Service) Peek(ctx context.Context, token string) (LinkInfo, error) {
	r, _, err := s.live(ctx, token)
	if err != nil {
		return LinkInfo{}, err
	}
	return LinkInfo{Token: r.Token, Dir: r.IsDir, HasPassword: r.Salt != nil, Salt: r.Salt, Download: r.Download, ExpiresAt: r.ExpiresAt}, nil
}

// Opened is what a proven visitor gets: the sealed manifest, and the
// cookie value that lets their reads of bytes through.
type Opened struct {
	Info     LinkInfo
	Manifest []byte
	Cookie   string
}

// CookieName is the cookie that remembers an unlocked link.
func CookieName(token string) string { return "hearth_elink_" + token }

// cookieValue proves an unlock of this link as it is now: a link made
// again under the same token (impossible by its uniqueness) or with a
// new verifier makes old cookies worthless.
func (s *Service) cookieValue(r link) string {
	m := hmac.New(sha256.New, s.cookieKey)
	m.Write([]byte(r.Token))
	m.Write([]byte{0})
	m.Write(r.Verifier)
	return hex.EncodeToString(m.Sum(nil))
}

// Unlock checks a visitor's access proof. A link with a password counts
// wrong proofs on the link password ladder (per link and network); one
// without has a 256-bit secret behind its proof, which nobody guesses,
// and is spared the round trip.
func (s *Service) Unlock(ctx context.Context, ip netip.Addr, token string, proof []byte) (Opened, error) {
	r, maker, err := s.live(ctx, token)
	if err != nil {
		return Opened{}, err
	}
	var try *tries.Try
	if r.Salt != nil && s.tries != nil {
		if try, err = s.tries.BeginLink(ctx, "e2e:"+token, ip); err != nil {
			return Opened{}, err
		}
	}
	sum := sha256.Sum256(proof)
	if len(proof) != proofLen || subtle.ConstantTimeCompare(sum[:], r.Verifier) != 1 {
		if try != nil {
			return Opened{}, try.Wrong(ctx, ErrWrongKey)
		}
		return Opened{}, ErrWrongKey
	}
	if try != nil {
		try.Right(ctx)
	}
	if _, err := s.lent(ctx, maker, r); err != nil {
		return Opened{}, err
	}
	manifest, err := store.New(s.pool).E2EELinkManifest(ctx, r.ID)
	if db.NotFound(err) {
		return Opened{}, ErrGone
	}
	if err != nil {
		return Opened{}, err
	}
	return Opened{Info: LinkInfo{Token: r.Token, Dir: r.IsDir, HasPassword: r.Salt != nil, Salt: r.Salt, Download: r.Download, ExpiresAt: r.ExpiresAt},
		Manifest: manifest, Cookie: s.cookieValue(r)}, nil
}

// Item is one sealed file a link serves, opened for reading.
type Item struct {
	Body io.ReadCloser
	// Size is the sealed file's whole size; Offset and Length the part
	// in Body.
	Size, Offset, Length int64
	ETag                 string
}

// Ranger turns a Range header into a part of a file of size (the API's
// parseRange): start, length, whether it is partial.
type Ranger func(size int64) (start, length int64, partial bool, err error)

// Read opens sealed bytes below the link for a visitor holding its
// cookie: rel is the path of server names below the linked folder ("" for
// a file's link), read as the maker.
func (s *Service) Read(ctx context.Context, token, cookie, rel string, ranger Ranger) (Item, bool, error) {
	r, maker, err := s.live(ctx, token)
	if err != nil {
		return Item{}, false, err
	}
	if !hmac.Equal([]byte(cookie), []byte(s.cookieValue(r))) {
		return Item{}, false, ErrLocked
	}
	if (rel == "") == r.IsDir {
		return Item{}, false, errBadPathPart
	}
	if rel != "" {
		for _, part := range strings.Split(rel, "/") {
			if !nameRE.MatchString(part) {
				return Item{}, false, errBadPathPart
			}
		}
	}
	base, err := s.lent(ctx, maker, r)
	if err != nil {
		return Item{}, false, err
	}
	p := base
	if rel != "" {
		p = strings.TrimSuffix(base, "/") + "/" + rel
	}
	n, err := s.files.Stat(ctx, maker, p)
	if err != nil {
		return Item{}, false, err
	}
	if n.IsDir {
		return Item{}, false, files.ErrIsDir
	}
	start, length, partial, err := ranger(n.Size)
	if err != nil {
		return Item{}, false, err
	}
	body, n, err := s.files.Read(ctx, maker, p, start, length)
	if err != nil {
		return Item{}, false, err
	}
	return Item{Body: body, Size: n.Size, Offset: start, Length: length, ETag: n.ETag}, partial, nil
}
