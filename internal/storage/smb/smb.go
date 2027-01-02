// Package smb is the storage backend on an SMB (Windows, Samba, NAS) file
// share, over SMB 2/3 with NTLM sign-in.
//
// Names: SMB forbids : * ? " < > | in a file name, which Hearth allows;
// package names stores them the way macOS and Samba do.
//
// SMB renames refuse an existing target, so finishing a write moves the
// old file aside, renames the new one into place and removes the old
// (treefs.Replace): for that instant the file is missing (never half
// written). ETags are size and modification
// time (100 ns resolution on SMB).
package smb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hirochachacha/go-smb2"

	"hearth/internal/netguard"
	"hearth/internal/storage"
	"hearth/internal/storage/names"
	"hearth/internal/storage/treefs"
)

// Config is one SMB mount.
type Config struct {
	Host     string
	Port     int // 445 when 0
	Username string
	Password string
	Domain   string
	// Share is the share's name (\\host\Share).
	Share string
	// Root is the folder inside the share the mount shows ("" for all).
	Root    string
	Timeout time.Duration // dialling, 10 s when 0
	// Dialer, when set, makes the connection (a person's own mount:
	// external.OwnDialer, the open internet only).
	Dialer *net.Dialer
}

// Backend is an SMB mount.
type Backend struct {
	*treefs.Backend
	ops *ops
}

// New checks cfg; the connection is made on first use.
func New(cfg Config) (*Backend, error) {
	if cfg.Host == "" || cfg.Share == "" || cfg.Username == "" {
		return nil, errors.New("smb: host, share and username are required")
	}
	if cfg.Port == 0 {
		cfg.Port = 445
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	cfg.Root = strings.Trim(cfg.Root, "/")
	o := &ops{cfg: cfg}
	return &Backend{Backend: treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), ops: o}, nil
}

// Check connects and stats the root.
func (b *Backend) Check(ctx context.Context) error {
	_, err := b.Stat(ctx, "")
	return err
}

// Close ends the session.
func (b *Backend) Close() error { return b.ops.close() }

type ops struct {
	cfg     Config
	mu      sync.Mutex
	conn    net.Conn
	session *smb2.Session
	share   *smb2.Share
}

func (o *ops) mount(ctx context.Context) (*smb2.Share, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.share != nil {
		return o.share, nil
	}
	d := netguard.Dialer(o.cfg.Timeout)
	if o.cfg.Dialer != nil {
		d = o.cfg.Dialer
	}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(o.cfg.Host, strconv.Itoa(o.cfg.Port)))
	if err != nil {
		return nil, fmt.Errorf("smb: %w", err)
	}
	// Everyone who uses this storage waits for this connection: signing in
	// ends after a time, and with the request that asked.
	_ = conn.SetDeadline(time.Now().Add(3 * o.cfg.Timeout))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	dialer := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: o.cfg.Username, Password: o.cfg.Password, Domain: o.cfg.Domain}}
	s, err := dialer.DialContext(ctx, conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("smb: %w", err)
	}
	sh, err := s.Mount(`\\` + o.cfg.Host + `\` + o.cfg.Share)
	if err != nil {
		s.Logoff()
		conn.Close()
		return nil, fmt.Errorf("smb: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	o.conn, o.session, o.share = conn, s, sh
	return sh, nil
}

func (o *ops) close() error { return o.drop(nil) }

// drop ends the session, if it is still the one sh (when given) is of:
// another request may have connected again since.
func (o *ops) drop(sh *smb2.Share) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.share != nil && (sh == nil || sh == o.share) {
		// A server that is gone is not waited for.
		_ = o.conn.SetDeadline(time.Now().Add(o.cfg.Timeout))
		o.share.Umount()
		o.session.Logoff()
		o.conn.Close()
		o.share, o.session, o.conn = nil, nil, nil
	}
	return nil
}

// do runs fn on the share, reconnecting once after a broken connection;
// once (for writes, whose body cannot be read twice) never retries.
func (o *ops) do(ctx context.Context, fn func(sh *smb2.Share) error) error {
	err := o.once(ctx, fn)
	if isBroken(err) {
		err = o.once(ctx, fn)
	}
	return err
}

func (o *ops) once(ctx context.Context, fn func(sh *smb2.Share) error) error {
	sh, err := o.mount(ctx)
	if err != nil {
		return err
	}
	err = guarded(func() error { return fn(sh.WithContext(ctx)) })
	if isBroken(err) || errors.Is(err, errServerReply) {
		o.drop(sh)
	}
	return mapErr(err)
}

// errServerReply: the SMB library panicked on a reply it could not read.
var errServerReply = errors.New("smb: the server sent a reply that could not be read")

// guarded turns a panic in the SMB library into an error. The library
// (go-smb2, GO-2026-5051, unfixed upstream) can index out of bounds while
// reading a directory listing from a broken or hostile server; in Go that
// is a panic, not a memory read, so recovering is enough to keep one bad
// mount from stopping Hearth. The connection is dropped afterwards.
func guarded(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", errServerReply, p)
		}
	}()
	return fn()
}

// isBroken says whether the connection is lost. The library's own error
// for that says nothing of what is inside it, and stays on the connection
// for good.
func isBroken(err error) bool {
	var ne net.Error
	var te *smb2.TransportError
	return err != nil && (errors.As(err, &te) || errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed))
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %v", storage.ErrNotFound, err)
	}
	return err
}

// remote is p inside the share, with names encoded and backslashes.
func (o *ops) remote(p string) string {
	parts := []string{}
	if o.cfg.Root != "" {
		parts = append(parts, strings.Split(o.cfg.Root, "/")...)
	}
	if p != "" {
		for _, s := range strings.Split(p, "/") {
			parts = append(parts, names.Encode(s))
		}
	}
	return strings.Join(parts, `\`)
}

func info(fi os.FileInfo) storage.Info {
	return storage.Info{Name: names.Decode(fi.Name()), Size: fi.Size(), ModTime: fi.ModTime(), IsDir: fi.IsDir()}
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	var in storage.Info
	err := o.do(ctx, func(sh *smb2.Share) error {
		fi, err := sh.Stat(o.remote(p))
		if err == nil {
			in = info(fi)
		}
		return err
	})
	return in, err
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	var out []storage.Info
	err := o.do(ctx, func(sh *smb2.Share) error {
		list, err := sh.ReadDir(o.remote(dir))
		if err != nil {
			return err
		}
		out = make([]storage.Info, 0, len(list))
		for _, fi := range list {
			out = append(out, info(fi))
		}
		return nil
	})
	return out, err
}

func (o *ops) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	var f *smb2.File
	err := o.do(ctx, func(sh *smb2.Share) error {
		var err error
		f, err = sh.Open(o.remote(p))
		if err != nil {
			return err
		}
		if _, err = f.Seek(offset, io.SeekStart); err != nil {
			f.Close()
		}
		return err
	})
	return f, err
}

func (o *ops) Create(ctx context.Context, p string, r io.Reader, _ int64) error {
	return o.once(ctx, func(sh *smb2.Share) error {
		f, err := sh.OpenFile(o.remote(p), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, r)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	return o.do(ctx, func(sh *smb2.Share) error { return sh.Mkdir(o.remote(p), 0o755) })
}

func (o *ops) RemoveFile(ctx context.Context, p string) error {
	return o.do(ctx, func(sh *smb2.Share) error { return sh.Remove(o.remote(p)) })
}

// RemoveLink: a folder that is a link on a Windows server (a symbolic link
// or a junction) has the attributes of both, in listings too. A link that
// Samba follows by itself is not told apart here: to its clients it is the
// folder.
func (o *ops) RemoveLink(ctx context.Context, p string) (bool, error) {
	link := false
	err := o.do(ctx, func(sh *smb2.Share) error {
		fi, err := sh.Lstat(o.remote(p))
		link = err == nil && fi.Mode()&fs.ModeSymlink != 0
		return err
	})
	if err != nil || !link {
		return false, err
	}
	return true, o.RemoveFile(ctx, p)
}

func (o *ops) RemoveDir(ctx context.Context, p string) error {
	return o.do(ctx, func(sh *smb2.Share) error { return sh.Remove(o.remote(p)) })
}

func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	if replace {
		return treefs.Replace(ctx, from, to, o.rename, o.RemoveFile)
	}
	return o.rename(ctx, from, to)
}

func (o *ops) rename(ctx context.Context, from, to string) error {
	return o.do(ctx, func(sh *smb2.Share) error { return sh.Rename(o.remote(from), o.remote(to)) })
}
