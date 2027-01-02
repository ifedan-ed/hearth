// Package s3 is the storage backend on any S3-compatible object store
// (MinIO, Backblaze B2, AWS, Scaleway), through minio-go.
//
// S3 has objects, not folders. A folder here is either a zero-byte marker
// object named "folder/" (written by MakeDir, so an empty folder survives)
// or implied by objects whose keys start with "folder/". A file is an
// object whose key does not end in "/". Hearth never lets a file and a
// folder share a name, so "a" and "a/..." never both exist through it.
//
// Renames are copies then deletes (S3 has no rename), so renaming a large
// folder costs one server-side copy per object; Caps says so, and callers
// can warn or queue such a move.
package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"hearth/internal/netguard"
	"hearth/internal/storage"
	"hearth/internal/telemetry"
)

// Config names the bucket and how to reach it.
type Config struct {
	// Endpoint is host[:port], without a scheme ("s3.eu-central-003.backblazeb2.com").
	Endpoint string
	// Region; empty lets the client ask the server.
	Region string
	Bucket string
	// Prefix puts this store under a key prefix, so several stores (or
	// test runs) can share a bucket. Empty = the bucket's root.
	Prefix    string
	AccessKey string
	SecretKey string
	// UseSSL: https to the endpoint. Off only for a local MinIO.
	UseSSL bool
	// PathStyle: bucket in the path (MinIO and most self-hosted stores)
	// rather than in the host name (AWS's default).
	PathStyle bool
	// Dialer, when set, makes every connection, with no proxy between (a
	// person's own mount or backup target: external.OwnDialer, the open
	// internet only). Nil for Hearth's own store.
	Dialer *net.Dialer
}

// partSize is the multipart chunk for writes of unknown size. minio-go
// buffers one part in memory per upload; 16 MiB keeps that small while a
// 10 000-part upload still reaches 160 GiB.
const partSize = 16 << 20

// maxSingleCopy is S3's limit for one CopyObject; larger objects are copied
// part by part (ComposeObject).
const maxSingleCopy = 5 << 30

// Backend is one bucket (and prefix) of an S3 store.
type Backend struct {
	c      *minio.Client
	bucket string
	prefix string // "" or ending in "/"
}

// New connects to the store. It makes no request, so a store that is down
// shows up at the first operation, not at start; Check asks the bucket.
func New(cfg Config) (*Backend, error) {
	lookup := minio.BucketLookupDNS
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	opts := &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       cfg.UseSSL,
		Region:       cfg.Region,
		BucketLookup: lookup,
	}
	tr, err := minio.DefaultTransport(cfg.UseSSL)
	if err != nil {
		return nil, fmt.Errorf("s3 storage: %w", err)
	}
	tr.DialContext = netguard.Dialer(30 * time.Second).DialContext
	if cfg.Dialer != nil {
		tr.Proxy = nil
		tr.DialContext = cfg.Dialer.DialContext
	}
	opts.Transport = telemetry.Transport("s3", tr)
	c, err := minio.New(cfg.Endpoint, opts)
	if err != nil {
		return nil, fmt.Errorf("s3 storage: %w", err)
	}
	prefix, err := storage.CleanPath(cfg.Prefix)
	if err != nil {
		return nil, fmt.Errorf("s3 storage prefix: %w", err)
	}
	if prefix != "" {
		prefix += "/"
	}
	return &Backend{c: c, bucket: cfg.Bucket, prefix: prefix}, nil
}

// Client is the underlying minio-go client, for setup outside the
// interface (creating a bucket in tests, health checks).
func (b *Backend) Client() *minio.Client { return b.c }

// Check confirms the bucket exists and the keys can reach it: for a
// readiness probe and for start-up.
func (b *Backend) Check(ctx context.Context) error {
	ok, err := b.c.BucketExists(ctx, b.bucket)
	if err != nil {
		return fmt.Errorf("s3 bucket %q: %w", b.bucket, err)
	}
	if !ok {
		return fmt.Errorf("s3 bucket %q does not exist", b.bucket)
	}
	return nil
}

// Capabilities: no rename; ranged GETs are native.
func (b *Backend) Capabilities() storage.Caps {
	return storage.Caps{NativeRename: false, RangeReads: true}
}

// key is the object key of a file; dirKey the key prefix (and marker) of a
// folder. The root's dirKey is the store's prefix.
func (b *Backend) key(p string) string { return b.prefix + p }

func (b *Backend) dirKey(p string) string {
	if p == "" {
		return b.prefix
	}
	return b.prefix + p + "/"
}

// notFound reports whether err is S3 saying the object is not there.
func notFound(err error) bool {
	var resp minio.ErrorResponse
	if errors.As(err, &resp) {
		return resp.StatusCode == http.StatusNotFound || resp.Code == "NoSuchKey"
	}
	return false
}

// stat is Stat on a clean path: a file if the object exists, else a folder
// if its marker or anything under it does, else ErrNotFound. Files are
// asked about first because they are what is looked up most.
func (b *Backend) stat(ctx context.Context, p string) (storage.Info, error) {
	if p == "" {
		return storage.Info{IsDir: true}, nil
	}
	oi, err := b.c.StatObject(ctx, b.bucket, b.key(p), minio.StatObjectOptions{})
	if err == nil {
		return storage.Info{Path: p, Name: storage.Name(p), Size: oi.Size, ModTime: oi.LastModified, ETag: oi.ETag}, nil
	}
	if !notFound(err) {
		return storage.Info{}, fmt.Errorf("stat %q: %w", p, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for obj := range b.c.ListObjects(ctx, b.bucket, minio.ListObjectsOptions{Prefix: b.dirKey(p), MaxKeys: 1}) {
		if obj.Err != nil {
			return storage.Info{}, fmt.Errorf("stat %q: %w", p, obj.Err)
		}
		in := storage.Info{Path: p, Name: storage.Name(p), IsDir: true}
		if obj.Key == b.dirKey(p) {
			in.ModTime, in.ETag = obj.LastModified, obj.ETag
		}
		return in, nil
	}
	return storage.Info{}, storage.Wrap("stat", p, storage.ErrNotFound)
}

// Stat describes a file or folder.
func (b *Backend) Stat(ctx context.Context, raw string) (storage.Info, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return storage.Info{}, err
	}
	return b.stat(ctx, p)
}

// dirOf checks that folder p exists, for a parent.
func (b *Backend) dirOf(ctx context.Context, op, p string) error {
	in, err := b.stat(ctx, p)
	if err != nil {
		return err
	}
	if !in.IsDir {
		return storage.Wrap(op, p, storage.ErrNotDir)
	}
	return nil
}

// List asks S3 for one level (delimiter "/"): objects are files, common
// prefixes are folders. The folder's own marker is left out.
func (b *Backend) List(ctx context.Context, raw string) ([]storage.Info, error) {
	dir, err := storage.CleanPath(raw)
	if err != nil {
		return nil, err
	}
	if err := b.dirOf(ctx, "list", dir); err != nil {
		return nil, err
	}
	prefix := b.dirKey(dir)
	var out []storage.Info
	for obj := range b.c.ListObjects(ctx, b.bucket, minio.ListObjectsOptions{Prefix: prefix}) {
		if obj.Err != nil {
			return nil, fmt.Errorf("list %q: %w", dir, obj.Err)
		}
		if obj.Key == prefix {
			continue
		}
		rel := strings.TrimPrefix(obj.Key, prefix)
		if strings.HasPrefix(rel, storage.StagingDir) {
			continue // staged bytes are never listed (staging.go)
		}
		// A key is any bytes its writer chose: one that is not a
		// name here ("../", "a//b", a control character) is left out.
		if !storage.ValidName(strings.TrimSuffix(rel, "/")) {
			continue
		}
		if strings.HasSuffix(rel, "/") {
			n := strings.TrimSuffix(rel, "/")
			out = append(out, storage.Info{Path: path.Join(dir, n), Name: n, IsDir: true})
			continue
		}
		out = append(out, storage.Info{Path: path.Join(dir, rel), Name: rel, Size: obj.Size, ModTime: obj.LastModified, ETag: obj.ETag})
	}
	// S3 sorts by key, where "a/" sorts after "a-b"; sort by name as
	// every backend does.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Read is a ranged GET. The object is stat'ed first so a missing file or a
// folder is reported here, not at the first Read of the body.
func (b *Backend) Read(ctx context.Context, raw string, offset, length int64) (io.ReadCloser, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return nil, err
	}
	if offset < 0 || length < -1 {
		return nil, storage.Wrap("read", p, storage.ErrInvalidRange)
	}
	in, err := b.stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if in.IsDir {
		return nil, storage.Wrap("read", p, storage.ErrIsDir)
	}
	if offset >= in.Size || length == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	opts := minio.GetObjectOptions{}
	switch {
	case length > 0:
		end := min(offset+length, in.Size) - 1
		if err := opts.SetRange(offset, end); err != nil {
			return nil, storage.Wrap("read", p, storage.ErrInvalidRange)
		}
	case offset > 0:
		if err := opts.SetRange(offset, 0); err != nil {
			return nil, storage.Wrap("read", p, storage.ErrInvalidRange)
		}
	}
	obj, err := b.c.GetObject(ctx, b.bucket, b.key(p), opts)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", p, err)
	}
	return obj, nil
}

// Write is one PutObject (multipart when large or of unknown size), which
// S3 makes visible only once complete.
func (b *Backend) Write(ctx context.Context, raw string, r io.Reader, size int64) (storage.Info, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return storage.Info{}, err
	}
	if p == "" {
		return storage.Info{}, storage.Wrap("write", p, storage.ErrInvalidPath)
	}
	if err := b.dirOf(ctx, "write", storage.Parent(p)); err != nil {
		return storage.Info{}, err
	}
	if in, err := b.stat(ctx, p); err == nil && in.IsDir {
		return storage.Info{}, storage.Wrap("write", p, storage.ErrIsDir)
	} else if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return storage.Info{}, err
	}
	up, err := b.c.PutObject(ctx, b.bucket, b.key(p), r, size, minio.PutObjectOptions{PartSize: partSize})
	if err != nil {
		return storage.Info{}, fmt.Errorf("write %q: %w", p, err)
	}
	mod := up.LastModified
	if mod.IsZero() {
		mod = time.Now()
	}
	return storage.Info{Path: p, Name: storage.Name(p), Size: up.Size, ModTime: mod, ETag: up.ETag}, nil
}

// MakeDir writes a marker for p and each missing parent, as mkdir -p
// would, so every level survives once its contents are gone.
func (b *Backend) MakeDir(ctx context.Context, raw string) error {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return err
	}
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	for i := range parts {
		cur := strings.Join(parts[:i+1], "/")
		in, err := b.stat(ctx, cur)
		switch {
		case err == nil && !in.IsDir:
			return storage.Wrap("mkdir", cur, storage.ErrNotDir)
		case err == nil:
			continue
		case !errors.Is(err, storage.ErrNotFound):
			return err
		}
		if _, err := b.c.PutObject(ctx, b.bucket, b.dirKey(cur), bytes.NewReader(nil), 0, minio.PutObjectOptions{}); err != nil {
			return fmt.Errorf("mkdir %q: %w", cur, err)
		}
	}
	return nil
}

// objectsUnder lists every key under a folder, marker included, recursively.
func (b *Backend) objectsUnder(ctx context.Context, p string) ([]minio.ObjectInfo, error) {
	var out []minio.ObjectInfo
	for obj := range b.c.ListObjects(ctx, b.bucket, minio.ListObjectsOptions{Prefix: b.dirKey(p), Recursive: true}) {
		if obj.Err != nil {
			return nil, fmt.Errorf("list %q: %w", p, obj.Err)
		}
		out = append(out, obj)
	}
	return out, nil
}

// LeavesOut implements storage.LeavesOut: a key under the folder with a
// part that is no name here ("a//b") is never listed.
func (b *Backend) LeavesOut(ctx context.Context, raw string) (bool, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return false, err
	}
	objs, err := b.objectsUnder(ctx, p)
	if err != nil {
		return false, err
	}
	for _, o := range objs {
		rel := strings.TrimSuffix(strings.TrimPrefix(o.Key, b.dirKey(p)), "/")
		if o.Key == b.dirKey(p) {
			continue
		}
		for _, n := range strings.Split(rel, "/") {
			if !storage.ValidName(n) {
				return true, nil
			}
		}
	}
	return false, nil
}

// removeKeys deletes keys in batches (DeleteObjects, up to 1000 a request).
func (b *Backend) removeKeys(ctx context.Context, keys []string) error {
	ch := make(chan minio.ObjectInfo)
	go func() {
		defer close(ch)
		for _, k := range keys {
			select {
			case ch <- minio.ObjectInfo{Key: k}:
			case <-ctx.Done():
				return
			}
		}
	}()
	for e := range b.c.RemoveObjects(ctx, b.bucket, ch, minio.RemoveObjectsOptions{}) {
		if e.Err != nil {
			return fmt.Errorf("remove %q: %w", e.ObjectName, e.Err)
		}
	}
	return ctx.Err()
}

// Remove deletes a file, or every object under a folder.
func (b *Backend) Remove(ctx context.Context, raw string) error {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return err
	}
	if p == "" {
		return storage.Wrap("remove", p, storage.ErrInvalidPath)
	}
	in, err := b.stat(ctx, p)
	if err != nil {
		return err
	}
	if !in.IsDir {
		if err := b.c.RemoveObject(ctx, b.bucket, b.key(p), minio.RemoveObjectOptions{}); err != nil {
			return fmt.Errorf("remove %q: %w", p, err)
		}
		return nil
	}
	objs, err := b.objectsUnder(ctx, p)
	if err != nil {
		return err
	}
	keys := make([]string, len(objs))
	for i, o := range objs {
		keys[i] = o.Key
	}
	return b.removeKeys(ctx, keys)
}

// copyObject copies one object server side; past S3's 5 GiB single-copy
// limit it is composed from parts.
func (b *Backend) copyObject(ctx context.Context, from, to string, size int64) error {
	src := minio.CopySrcOptions{Bucket: b.bucket, Object: from}
	dst := minio.CopyDestOptions{Bucket: b.bucket, Object: to}
	var err error
	if size > maxSingleCopy {
		_, err = b.c.ComposeObject(ctx, dst, src)
	} else {
		_, err = b.c.CopyObject(ctx, dst, src)
	}
	if err != nil {
		return fmt.Errorf("copy %q: %w: %w", from, errCopyUncertain, err)
	}
	return nil
}

// ErrResumeConflict refuses to complete a move cut short when its target
// already holds an object that is not a copy of the source object it
// would replace (another size or tag): something put there since, which
// the resumed copy would overwrite. The caller keeps the operation for a
// person to look at.
var ErrResumeConflict = errors.New("s3: the target holds other bytes than the move would put there")

// copyResumed copies one object; resuming a move, an object already at the
// target that is the same bytes (size and tag) is left as it is, and one
// that is not refuses the whole move (ErrResumeConflict).
func (b *Backend) copyResumed(ctx context.Context, from, to string, size int64, etag string, resume bool) error {
	if resume {
		oi, err := b.c.StatObject(ctx, b.bucket, to, minio.StatObjectOptions{})
		switch {
		case err == nil && oi.Size == size && (etag == "" || strings.Trim(oi.ETag, `"`) == strings.Trim(etag, `"`)):
			return nil
		case err == nil:
			return fmt.Errorf("copy %q: %w", from, ErrResumeConflict)
		case !notFound(err):
			return fmt.Errorf("copy %q: %w", from, err)
		}
	}
	return b.copyObject(ctx, from, to, size)
}

// errCopyUncertain marks a failed server-side copy. S3 may have made the
// copy and lost only its answer, so the target may already show the new
// object: callers whose copy is the visible step of an operation report
// such a failure as storage.ErrPartial (staging.go), and the operation is
// finished later rather than undone.
var errCopyUncertain = errors.New("the copy may have been made")

// copyTree copies a file, or every object of a folder, to the new name and
// returns the source keys copied (for Rename to delete afterwards), also
// when it fails part way. resume accepts a target that exists: what an
// earlier, unfinished copy of the same source left is overwritten (Move).
func (b *Backend) copyTree(ctx context.Context, op, rawFrom, rawTo string, resume bool) ([]string, error) {
	from, err := storage.CleanPath(rawFrom)
	if err != nil {
		return nil, err
	}
	to, err := storage.CleanPath(rawTo)
	if err != nil {
		return nil, err
	}
	if from == "" || to == "" || storage.Within(to, from) {
		return nil, storage.Wrap(op, to, storage.ErrInvalidPath)
	}
	src, err := b.stat(ctx, from)
	if err != nil {
		return nil, err
	}
	if _, err := b.stat(ctx, to); err == nil && !resume {
		return nil, storage.Wrap(op, to, storage.ErrExists)
	} else if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	if err := b.dirOf(ctx, op, storage.Parent(to)); err != nil {
		return nil, err
	}
	if !src.IsDir {
		if err := b.copyResumed(ctx, b.key(from), b.key(to), src.Size, src.ETag, resume); err != nil {
			return nil, err
		}
		return []string{b.key(from)}, nil
	}
	objs, err := b.objectsUnder(ctx, from)
	if err != nil {
		return nil, err
	}
	oldPrefix, newPrefix := b.dirKey(from), b.dirKey(to)
	keys := make([]string, 0, len(objs)+1)
	hasMarker := false
	for _, o := range objs {
		if o.Key == oldPrefix {
			hasMarker = true
		}
		if err := b.copyResumed(ctx, o.Key, newPrefix+strings.TrimPrefix(o.Key, oldPrefix), o.Size, o.ETag, resume); err != nil {
			return keys, err
		}
		keys = append(keys, o.Key)
	}
	// An implied folder (no marker) gets one at its new place, so the
	// copy is a folder even if its contents are later removed.
	if !hasMarker {
		if _, err := b.c.PutObject(ctx, b.bucket, newPrefix, bytes.NewReader(nil), 0, minio.PutObjectOptions{}); err != nil {
			return keys, fmt.Errorf("%s %q: %w", op, to, err)
		}
	}
	return keys, nil
}

// Rename copies then deletes the source. If the delete fails half way the
// data exists in both places, never in neither.
func (b *Backend) Rename(ctx context.Context, from, to string) error {
	keys, err := b.copyTree(ctx, "rename", from, to, false)
	if err != nil {
		return err
	}
	return b.removeKeys(ctx, keys)
}

// Copy copies server side; the bytes never pass through Hearth.
func (b *Backend) Copy(ctx context.Context, from, to string) error {
	_, err := b.copyTree(ctx, "copy", from, to, false)
	return err
}

var _ storage.Backend = (*Backend)(nil)
