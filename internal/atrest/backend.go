package atrest

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"hearth/internal/sealstream"
	"hearth/internal/storage"
)

// Policy decides which writes are sealed and where listings must look for
// sealed files. The files core implements it from the encrypted folders
// it keeps in Postgres; paths are full paths in the primary store.
type Policy interface {
	// SealFor says whether a file written at p is sealed, and whose key
	// seals it ("home:5", "tf:3").
	SealFor(ctx context.Context, p string) (owner string, seal bool, err error)
	// MaySeal says whether files under folder dir can be sealed at all;
	// listings elsewhere skip reading headers.
	MaySeal(ctx context.Context, dir string) (bool, error)
}

// Keys is what the backend needs of a keyring (Keyring; tests use one in
// memory).
type Keys interface {
	// Current is owner's current key, made when there is none.
	Current(ctx context.Context, owner string) ([sealstream.KeyIDLen]byte, []byte, error)
	// ByID is the key a sealed file names.
	ByID(ctx context.Context, id [sealstream.KeyIDLen]byte) ([]byte, error)
}

// Backend wraps a store: writes the policy names are sealed, sealed files
// read as their plaintext, sizes are plaintext sizes. Renames and copies
// move the sealed bytes as they are (the files core re-encrypts when a
// file crosses into or out of an encrypted folder: files.Service).
type Backend struct {
	base   storage.Backend
	keys   Keys
	policy Policy
	// Exp is the chunk size exponent of new files (sealstream.DefaultExp).
	exp uint8

	mu    sync.Mutex
	sizes map[string]int64 // sniff results: path+size+time -> plain size, -1 not sealed
}

// sizeCacheMax bounds the sniff cache; it is dropped whole when full.
const sizeCacheMax = 200_000

// sniffWorkers bounds the header reads of one listing.
const sniffWorkers = 16

// Wrap puts encryption at rest around base.
func Wrap(base storage.Backend, keys Keys, policy Policy) *Backend {
	return &Backend{base: base, keys: keys, policy: policy, exp: sealstream.DefaultExp, sizes: map[string]int64{}}
}

// Base is the wrapped store, for raw access by the conversion (it reads
// headers to see which key a file has).
func (b *Backend) Base() storage.Backend { return b.base }

func cacheKey(i storage.Info) string {
	return i.Path + "\x00" + strconv.FormatInt(i.Size, 10) + "\x00" + strconv.FormatInt(i.ModTime.UnixNano(), 10) + "\x00" + i.ETag
}

// plainInfo turns a file's stored size into its plaintext size, reading
// its header once (then from the cache while the file is unchanged).
func (b *Backend) plainInfo(ctx context.Context, i storage.Info) (storage.Info, error) {
	if i.IsDir {
		return i, nil
	}
	k := cacheKey(i)
	b.mu.Lock()
	n, ok := b.sizes[k]
	b.mu.Unlock()
	if !ok {
		var err error
		if n, err = b.sniff(ctx, i); err != nil {
			return i, err
		}
		b.mu.Lock()
		if len(b.sizes) >= sizeCacheMax {
			b.sizes = map[string]int64{}
		}
		b.sizes[k] = n
		b.mu.Unlock()
	}
	if n >= 0 {
		i.Size = n
	}
	return i, nil
}

// sniff reads the start of a file: -1 when it is not sealed, its plaintext
// size when it is. A sealed file whose size no plaintext gives is an error.
func (b *Backend) sniff(ctx context.Context, i storage.Info) (int64, error) {
	if i.Size < 4 {
		return -1, nil
	}
	r, err := b.base.Read(ctx, i.Path, 0, sealstream.HeaderLen)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	head := make([]byte, sealstream.HeaderLen)
	k, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return 0, err
	}
	if !sealstream.IsSealed(head[:k]) {
		return -1, nil
	}
	exp, keyed, err := sealstream.ParseFixed(head[:k])
	if err != nil || !keyed {
		// Not ours to open: an end-to-end file (served as stored, so its
		// stored size is its size) or bytes that only look sealed.
		return -1, nil
	}
	n, err := sealstream.PlainSize(i.Size, exp, sealstream.KeyedHeaderLen)
	if err != nil {
		// A damaged sealed file: its size as stored; reading it fails.
		return -1, nil
	}
	return n, nil
}

func (b *Backend) Stat(ctx context.Context, p string) (storage.Info, error) {
	i, err := b.base.Stat(ctx, p)
	if err != nil {
		return i, err
	}
	return b.plainInfo(ctx, i)
}

func (b *Backend) List(ctx context.Context, dir string) ([]storage.Info, error) {
	list, err := b.base.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	may, err := b.policy.MaySeal(ctx, dir)
	if err != nil || !may {
		return list, err
	}
	// Header reads in parallel: a folder of thousands on S3 would
	// otherwise wait on each in turn.
	sem := make(chan struct{}, sniffWorkers)
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	for idx := range list {
		if list[idx].IsDir {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer func() { <-sem; wg.Done() }()
			i, err := b.plainInfo(ctx, list[idx])
			if err != nil {
				once.Do(func() { first = err })
				return
			}
			list[idx] = i
		}(idx)
	}
	wg.Wait()
	return list, first
}

// keyFor opens a sealed file's key block with the owner key it names.
func (b *Backend) keyFor(ctx context.Context) sealstream.KeyFunc {
	return func(h *sealstream.Header) ([]byte, error) {
		if !h.Keyed {
			// An end-to-end file: the server never has its key.
			return nil, errEndToEnd
		}
		owner, err := b.keys.ByID(ctx, h.KeyID)
		if err != nil {
			return nil, err
		}
		return h.Unwrap(owner)
	}
}

// errEndToEnd: a sealed file without a key block is encrypted end to end
// and is served as it is stored.
var errEndToEnd = errors.New("atrest: end-to-end file")

// Read gives the plaintext. A whole read is one read of the store; a range
// of a sealed file reads its header, then only the chunks it touches.
// Files that are not sealed, and end-to-end files (which only their
// owners' devices open), come back as stored.
func (b *Backend) Read(ctx context.Context, p string, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 || length < -1 {
		return b.base.Read(ctx, p, offset, length)
	}
	if offset == 0 && length < 0 {
		return b.readWhole(ctx, p)
	}
	r, err := b.base.Read(ctx, p, 0, sealstream.KeyedHeaderLen)
	if err != nil {
		return nil, err
	}
	h, err := sealstream.ReadHeader(r)
	r.Close()
	if errors.Is(err, sealstream.ErrNotSealed) || errors.Is(err, sealstream.ErrFormat) || (err == nil && !h.Keyed) {
		return b.base.Read(ctx, p, offset, length)
	}
	if err != nil {
		return nil, err
	}
	info, err := b.base.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	key, err := b.keyFor(ctx)(h)
	if err != nil {
		return nil, storage.Wrap("read", p, err)
	}
	c, err := sealstream.NewCipher(h, key)
	if err != nil {
		return nil, err
	}
	rg, err := sealstream.RangeOf(h, info.Size, offset, length)
	if err != nil {
		return nil, storage.Wrap("read", p, err)
	}
	if rg.Want == 0 {
		return io.NopCloser(eofReader{}), nil
	}
	raw, err := b.base.Read(ctx, p, rg.Offset, rg.Length)
	if err != nil {
		return nil, err
	}
	return readCloser{Reader: failAs(p, sealstream.DecryptRange(raw, c, rg)), Closer: raw}, nil
}

// readWhole reads a file from its start, deciding from its first bytes.
//
// A file not sealed that the store gave as an open local file comes back
// as that file, rewound: a caller that needs the descriptor itself (ffmpeg
// in its jail, preview.VideoFile) gets it, and copies of it can use the
// kernel's file-to-file paths.
func (b *Backend) readWhole(ctx context.Context, p string) (io.ReadCloser, error) {
	raw, err := b.base.Read(ctx, p, 0, -1)
	if err != nil {
		return nil, err
	}
	if f, ok := raw.(*os.File); ok {
		// The magic alone tells a sealed file (sealstream.IsSealed).
		var head [4]byte
		n, _ := io.ReadFull(f, head[:])
		sealed := sealstream.IsSealed(head[:n])
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			f.Close()
			return nil, storage.Wrap("read", p, err)
		}
		if !sealed {
			return f, nil
		}
	}
	return b.opened(ctx, p, raw)
}

// opened gives the plaintext of stored bytes read from their start (raw,
// named p in errors), deciding from their first bytes.
func (b *Backend) opened(ctx context.Context, p string, raw io.ReadCloser) (io.ReadCloser, error) {
	br := bufio.NewReaderSize(raw, sealstream.KeyedHeaderLen)
	head, _ := br.Peek(sealstream.KeyedHeaderLen)
	if !sealstream.IsSealed(head) {
		return readCloser{Reader: br, Closer: raw}, nil
	}
	if _, keyed, err := sealstream.ParseFixed(head); err != nil || !keyed {
		return readCloser{Reader: br, Closer: raw}, nil
	}
	plain, _, err := sealstream.Decrypt(br, b.keyFor(ctx))
	if err != nil {
		raw.Close()
		return nil, storage.Wrap("read", p, err)
	}
	return readCloser{Reader: failAs(p, plain), Closer: raw}, nil
}

// Write seals what the policy says to seal, under the owner's current key
// and a new file key.
func (b *Backend) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	owner, seal, err := b.policy.SealFor(ctx, p)
	if err != nil {
		return storage.Info{}, err
	}
	if !seal {
		return b.base.Write(ctx, p, r, size)
	}
	return b.WriteSealed(ctx, p, r, size, owner)
}

// WriteSealed seals r under owner's current key, whatever the policy says
// (the conversion uses it, having made the decision itself).
func (b *Backend) WriteSealed(ctx context.Context, p string, r io.Reader, size int64, owner string) (storage.Info, error) {
	sl, err := b.seal(ctx, owner, r, size)
	if err != nil {
		return storage.Info{}, err
	}
	info, err := b.base.Write(ctx, p, sl.enc, sl.sealedSize)
	if err != nil {
		return info, err
	}
	return b.wroteSealed(p, info, sl.headerLen)
}

// sealing is a plaintext being sealed under a new file key: the sealed
// stream, its size when the plain size was known (-1 otherwise) and its
// header's length, from which the plain size of what was stored follows.
type sealing struct {
	enc        io.Reader
	sealedSize int64
	headerLen  int64
}

// seal starts sealing r (size plain bytes, -1 when not known) under
// owner's current key and a new file key.
func (b *Backend) seal(ctx context.Context, owner string, r io.Reader, size int64) (sealing, error) {
	id, ownerKey, err := b.keys.Current(ctx, owner)
	if err != nil {
		return sealing{}, err
	}
	fileKey := make([]byte, sealstream.KeyLen)
	var salt [16]byte
	var nonce [12]byte
	rand.Read(fileKey)
	rand.Read(salt[:])
	rand.Read(nonce[:])
	h, err := sealstream.NewKeyedHeader(b.exp, salt, id, ownerKey, fileKey, nonce)
	if err != nil {
		return sealing{}, err
	}
	enc, err := sealstream.Encrypt(r, h, fileKey)
	if err != nil {
		return sealing{}, err
	}
	sl := sealing{enc: enc, sealedSize: -1, headerLen: h.Len()}
	if size >= 0 {
		sl.sealedSize = sealstream.SealedSize(size, b.exp, h.Len())
	}
	return sl, nil
}

// wroteSealed turns the store's description of a sealed file just stored
// at p into the plain one, remembering the plain size.
func (b *Backend) wroteSealed(p string, info storage.Info, headerLen int64) (storage.Info, error) {
	n, err := sealstream.PlainSize(info.Size, b.exp, headerLen)
	if err != nil {
		return info, fmt.Errorf("atrest: wrote %q: %w", p, err)
	}
	b.mu.Lock()
	b.sizes[cacheKey(info)] = n
	b.mu.Unlock()
	info.Size = n
	return info, nil
}

// SealedBy reads a file's header: whether it is sealed at rest, and with
// which key. End-to-end and plain files are "not sealed" here.
func (b *Backend) SealedBy(ctx context.Context, p string) ([sealstream.KeyIDLen]byte, bool, error) {
	var id [sealstream.KeyIDLen]byte
	r, err := b.base.Read(ctx, p, 0, sealstream.KeyedHeaderLen)
	if err != nil {
		return id, false, err
	}
	defer r.Close()
	h, err := sealstream.ReadHeader(r)
	if errors.Is(err, sealstream.ErrNotSealed) || (err == nil && !h.Keyed) {
		return id, false, nil
	}
	if err != nil {
		// Too short to be sealed, or damaged: treat as plain bytes.
		if errors.Is(err, sealstream.ErrFormat) {
			return id, false, nil
		}
		return id, false, err
	}
	return h.KeyID, true, nil
}

func (b *Backend) MakeDir(ctx context.Context, p string) error { return b.base.MakeDir(ctx, p) }
func (b *Backend) Remove(ctx context.Context, p string) error  { return b.base.Remove(ctx, p) }
func (b *Backend) Rename(ctx context.Context, from, to string) error {
	return b.base.Rename(ctx, from, to)
}
func (b *Backend) Copy(ctx context.Context, from, to string) error {
	return b.base.Copy(ctx, from, to)
}
func (b *Backend) Capabilities() storage.Caps { return b.base.Capabilities() }

// SetModTime passes through when the store can set times.
func (b *Backend) SetModTime(ctx context.Context, p string, t time.Time) error {
	if ms, ok := b.base.(storage.ModTimeSetter); ok {
		return ms.SetModTime(ctx, p, t)
	}
	return nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }

// failAs names the file on a failure to open part of it, keeping the
// sealstream error checkable.
func failAs(p string, r io.Reader) io.Reader { return namedErr{r: r, p: p} }

type namedErr struct {
	r io.Reader
	p string
}

func (n namedErr) Read(b []byte) (int, error) {
	k, err := n.r.Read(b)
	if err != nil && err != io.EOF {
		err = storage.Wrap("read", n.p, err)
	}
	return k, err
}
