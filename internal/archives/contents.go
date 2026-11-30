package archives

import (
	"context"
	"errors"
	"io"
	"time"

	"hearth/internal/archive"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Looking inside an archive without extracting it. The request waits on
// this, in the web process, so it is bounded: a zip's directory is read
// (the directory alone, never the files), a stream format (tar.*, RAR)
// is walked for listMax entries or listTime at most and then says it is
// partial.

const (
	listMax  = 5000
	listTime = 3 * time.Second
)

// ArchiveItem is one entry as Contents lists it.
type ArchiveItem struct {
	Path string `json:"path" doc:"Where it would go (\"\" when it cannot: an unsafe name)"`
	Name string `json:"name" doc:"The name as stored"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size" doc:"Bytes when extracted; -1 when the archive does not say"`
	// Encrypted: needs the password.
	Encrypted bool `json:"encrypted,omitempty"`
	// Skipped: a link or an unsafe name, never extracted.
	Skipped bool      `json:"skipped,omitempty"`
	MTime   time.Time `json:"mtime"`
}

// ArchiveListing is an archive's contents.
type ArchiveListing struct {
	Kind  string `json:"kind"`
	Items []ArchiveItem `json:"items"`
	// Partial: more entries than were listed (listMax, or listTime of a
	// stream format).
	Partial bool `json:"partial,omitempty"`
	// Encrypted: some entries need the password; NeedsPassword: so do
	// the names themselves (and none were listed).
	Encrypted     bool  `json:"encrypted,omitempty"`
	NeedsPassword bool  `json:"needsPassword,omitempty"`
	Bytes         int64 `json:"bytes" doc:"The listed files' sizes together"`
}

// opened is an archive opened as the person, read at its etag.
type opened struct {
	node files.Node
	kind archive.Kind
	src  *archive.StreamAt
	read *readCount
}

// readCount counts the archive's bytes read (an extraction's progress).
type readCount struct{ n int64 }

// open finds the archive, refuses what it may not open, and gives its
// bytes as a Source read through internal/files at its present etag (a
// file replaced meanwhile fails rather than mixing two versions).
func (s *Service) open(ctx context.Context, u files.User, p string) (*opened, error) {
	n, err := s.files.Stat(ctx, u, p)
	if err != nil {
		return nil, err
	}
	kind, ok := archive.KindOf(n.Name)
	if n.IsDir || !ok {
		return nil, ErrNotArchive
	}
	if err := s.endToEnd(ctx, u, p); err != nil {
		return nil, err
	}
	o := &opened{node: n, kind: kind, read: &readCount{}}
	o.src = archive.NewStreamAt(n.Size, func(off int64) (io.ReadCloser, error) {
		rc, _, err := s.files.ReadEntry(ctx, u, n.ID, n.ETag, off, -1)
		if err != nil {
			return nil, err
		}
		return countingCloser{rc, o.read}, nil
	})
	return o, nil
}

type countingCloser struct {
	io.ReadCloser
	c *readCount
}

func (c countingCloser) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.c.n += int64(n)
	return n, err
}

// Contents lists an archive (password: for RAR archives whose names are
// encrypted; others list without one).
func (s *Service) Contents(ctx context.Context, u files.User, p, password string) (ArchiveListing, error) {
	o, err := s.open(ctx, u, p)
	if err != nil {
		return ArchiveListing{}, err
	}
	defer o.src.Close()
	s.opened(ctx, u.ID, o.node)
	set, err := s.Settings(ctx)
	if err != nil {
		return ArchiveListing{}, err
	}
	out := ArchiveListing{Kind: string(o.kind), Items: []ArchiveItem{}}
	r, err := archive.Open(o.kind, o.src, archive.Options{Password: password, MaxEntries: set.MaxFiles})
	if errors.Is(err, archive.ErrPassword) {
		out.NeedsPassword, out.Encrypted = true, true
		return out, nil
	}
	if err != nil {
		return ArchiveListing{}, err
	}
	defer r.Close()
	until := time.Now().Add(listTime)
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if errors.Is(err, archive.ErrPassword) && len(out.Items) == 0 {
			out.NeedsPassword, out.Encrypted = true, true
			return out, nil
		}
		if err != nil {
			return ArchiveListing{}, err
		}
		if len(out.Items) == listMax || o.kind != archive.KindZip && time.Now().After(until) {
			out.Partial = true
			return out, nil
		}
		out.Items = append(out.Items, ArchiveItem{Path: e.Path, Name: e.Name, Dir: e.Dir, Size: e.Size, Encrypted: e.Encrypted, Skipped: e.Skipped(), MTime: e.MTime})
		out.Encrypted = out.Encrypted || e.Encrypted
		if e.Size > 0 {
			out.Bytes += e.Size
		}
		if err := ctx.Err(); err != nil {
			return ArchiveListing{}, err
		}
	}
}

// checkPassword tries the password on the archive's first encrypted
// file before a job is queued, so a wrong one is said at once: refused
// with ErrPassword when one is needed and none given, ErrWrongPassword
// when the archive's check refuses it. (A zip's check passes a wrong
// password once in 65,536 for AES, once in 256 for ZipCrypto: the job
// then fails with the same words.) Bounded like Contents.
func (s *Service) checkPassword(ctx context.Context, o *opened, password string, maxFiles int) error {
	if o.kind != archive.KindZip && o.kind != archive.KindRar {
		return nil // tar has no encryption: nothing to try
	}
	r, err := archive.Open(o.kind, o.src, archive.Options{Password: password, MaxEntries: maxFiles})
	if err != nil {
		return err
	}
	defer r.Close()
	until := time.Now().Add(listTime)
	for i := 0; i < listMax && time.Now().Before(until); i++ {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if !e.Encrypted || e.Dir || e.Skipped() {
			continue
		}
		body, err := r.Open()
		if err != nil {
			return err
		}
		// One byte: AES and ZipCrypto check at the start, RAR at its
		// first block.
		var b [1]byte
		if _, err := body.Read(b[:]); err != nil && !errors.Is(err, io.EOF) {
			if _, ok := fault.As(err); ok {
				return err
			}
			return archive.ErrDamaged
		}
		return nil
	}
	return nil
}
