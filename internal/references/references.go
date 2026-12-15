// Package references is Hearth's reference library, its own alternative
// to Zotero (Maintainer, 2026-11-24): a library for each person and for each
// team, collections for projects, records stored as CSL-JSON with their
// identifiers, tags and Markdown notes, PDFs linked from Files, search
// over all of it, imports and exports in the usual formats, and PubMed
// through internal/ncbi. Every record is checked at its source as it is
// added (check.go). Citations in Office documents, Notes and Spaces are
// made from it.
//
// Access: a person's own library is theirs alone; a team's library is
// shared with the team, with the team's roles (Authorize, access.go).
// Every operation names a library, or a record, collection, note or
// linked file inside one, and the API's access middleware calls
// Authorize before the handler runs.
//
// The record is the CSL item; the columns beside it in ref_items (title,
// authors, year, identifiers, duplicate keys, the search vector) are
// derived from it on every write here (derive.go) and never edited on
// their own, so they cannot drift.
package references

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/ncbi"
	"hearth/internal/secretbox"
)

// Refusals the API shows as they are.
var (
	ErrNotFound  = fault.NotFound
	ErrForbidden = fault.Forbidden
)

// Actor is who is acting.
type Actor struct {
	ID       int64
	Username string
	Guest    bool
}

// FileUser is the actor as the files core knows them (linked PDFs are
// seen through the actor's own access to Files).
func (a Actor) FileUser() files.User {
	return files.User{ID: a.ID, Username: a.Username, Guest: a.Guest}
}

// Service is the reference library.
type Service struct {
	pool  *pgxpool.Pool
	q     *store.Queries
	files *files.Service
	// lit reaches PubMed, PMC, the DOI registries, Open Library and
	// OpenAlex; nil when Hearth was started without it (no PubMed search,
	// no lookups by identifier, no checks).
	lit *ncbi.Service
	// arxiv looks arXiv numbers up; nil, like lit, turns checks off.
	arxiv Arxiv
	// box seals people's own NCBI keys.
	box *secretbox.Box
	// origin is Hearth's address, for the item URIs written into
	// documents.
	origin string
	now    func() time.Time
}

// New makes the Service. lit and arxiv may be nil (see Service.lit).
func New(pool *pgxpool.Pool, fs *files.Service, lit *ncbi.Service, arxiv Arxiv, box *secretbox.Box, origin string) *Service {
	return &Service{pool: pool, q: store.New(pool), files: fs, lit: lit, arxiv: arxiv, box: box, origin: origin, now: time.Now}
}

// ErrNoLiterature: PubMed and DOI lookups are not set up on this server.
var ErrNoLiterature = fault.New(503, "references_no_literature", "PubMed and DOI lookups are not set up on this server")

// literature is the literature services as this person uses them (their
// own NCBI key or the deployment's: ncbi.Service.For), or
// ErrNoLiterature.
func (s *Service) literature(ctx context.Context, a Actor) (*ncbi.Client, error) {
	if s.lit == nil {
		return nil, ErrNoLiterature
	}
	return s.lit.For(ctx, a.ID)
}

// keyAlphabet is Zotero's: digits and capitals without 0, 1 and O, so a
// key read aloud or retyped is not mistaken.
const keyAlphabet = "23456789ABCDEFGHIJKLMNPQRSTUVWXYZ"

// newKey is a random record key (8 characters, about 40 bits).
func newKey() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	for i := range b {
		b[i] = keyAlphabet[int(b[i])%len(keyAlphabet)]
	}
	return string(b[:])
}

// newUID is a library's random name (12 lower-case letters and digits).
func newUID() string {
	const a = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = a[int(b[i])%len(a)]
	}
	return string(b[:])
}
