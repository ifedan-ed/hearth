// Package ftp is the storage backend on an FTP server, plain or with
// explicit TLS (FTPS, "AUTH TLS").
//
// FTP carries one transfer per connection, so a small pool of logged-in
// connections is kept; a read holds its connection until it is closed.
// Servers without MLST (vsftpd, many NAS boxes) cannot describe one path,
// so Stat lists the parent folder and picks the entry out. Modification
// times are as precise as the server's listing: seconds with MLSD, often
// only minutes (or days for old files) with LIST. ETags therefore change
// with the size and that time, and two same-size writes within a minute on
// such a server share one: Hearth's own ETags (Postgres) are the ones
// clients see.
package ftp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"

	"hearth/internal/netguard"
	"hearth/internal/storage"
	"hearth/internal/storage/treefs"
)

// Config is one FTP mount.
type Config struct {
	Host     string
	Port     int // 21 when 0
	Username string
	Password string
	// TLS: explicit FTPS (AUTH TLS on the plain port). InsecureTLS skips
	// certificate checks (a self-signed NAS), only when set on purpose.
	TLS         bool
	InsecureTLS bool
	// Root is the folder on the server the mount shows ("" for the login
	// folder).
	Root string
	// Timeout for dialling (15 s when 0). A server silent for four times
	// as long, when it has something to answer or to take, is let go.
	Timeout time.Duration
	// Conns is how many connections at most are kept open (4 when 0).
	Conns int
	// Dialer, when set, makes every connection, the control one and each
	// transfer's (a person's own mount: external.OwnDialer, the open
	// internet only).
	Dialer *net.Dialer
}

// Backend is an FTP mount.
type Backend struct {
	*treefs.Backend
	ops *ops
}

// New checks cfg; connections are made on use.
func New(cfg Config) (*Backend, error) {
	if cfg.Host == "" || cfg.Username == "" {
		return nil, errors.New("ftp: host and username are required")
	}
	if cfg.Port == 0 {
		cfg.Port = 21
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.Conns == 0 {
		cfg.Conns = 4
	}
	cfg.Root = strings.TrimRight(cfg.Root, "/")
	o := &ops{cfg: cfg}
	return &Backend{Backend: treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), ops: o}, nil
}

// Check logs in and stats the root.
func (b *Backend) Check(ctx context.Context) error {
	_, err := b.Stat(ctx, "")
	return err
}

// Close logs out every idle connection.
func (b *Backend) Close() error {
	b.ops.mu.Lock()
	defer b.ops.mu.Unlock()
	for _, c := range b.ops.idle {
		c.Quit()
	}
	b.ops.idle = nil
	return nil
}

type ops struct {
	cfg  Config
	mu   sync.Mutex
	idle []*ftp.ServerConn
	// mlst: the server answers MLST for one path (learned on first Stat).
	mlst atomic3
}

// atomic3 is unknown / yes / no, behind ops.mu.
type atomic3 int

const (
	unknown atomic3 = iota
	yes
	no
)

// patient is a connection whose every read and write may wait only so
// long. The client reads only when the server owes it something, so an
// idle connection is not cut.
type patient struct {
	net.Conn
	wait time.Duration
}

func (p patient) Read(b []byte) (int, error) {
	_ = p.SetReadDeadline(time.Now().Add(p.wait))
	return p.Conn.Read(b)
}

func (p patient) Write(b []byte) (int, error) {
	_ = p.SetWriteDeadline(time.Now().Add(p.wait))
	return p.Conn.Write(b)
}

func (o *ops) dial(ctx context.Context) (*ftp.ServerConn, error) {
	d := *netguard.Dialer(o.cfg.Timeout)
	if o.cfg.Dialer != nil {
		d = *o.cfg.Dialer
		d.Timeout = o.cfg.Timeout
	}
	tlsConfig := &tls.Config{ServerName: o.cfg.Host, InsecureSkipVerify: o.cfg.InsecureTLS}
	// The first connection made is the control one, and signing in on it
	// ends with the request; the later ones are the transfers'.
	control, stop := true, func() bool { return true }
	defer func() { stop() }()
	opts := []ftp.DialOption{ftp.DialWithDialFunc(func(network, addr string) (net.Conn, error) {
		if !control {
			conn, err := d.Dial(network, addr)
			if err != nil {
				return nil, err
			}
			if o.cfg.TLS {
				// Its handshake comes with the first read or write, as the
				// library does it itself.
				return tls.Client(patient{conn, 4 * o.cfg.Timeout}, tlsConfig), nil
			}
			return patient{conn, 4 * o.cfg.Timeout}, nil
		}
		control = false
		conn, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		stop = context.AfterFunc(ctx, func() { conn.Close() })
		return patient{conn, 4 * o.cfg.Timeout}, nil
	})}
	if o.cfg.TLS {
		opts = append(opts, ftp.DialWithExplicitTLS(tlsConfig))
	}
	c, err := ftp.Dial(net.JoinHostPort(o.cfg.Host, strconv.Itoa(o.cfg.Port)), opts...)
	if err != nil {
		return nil, fmt.Errorf("ftp: %w", err)
	}
	if err := c.Login(o.cfg.Username, o.cfg.Password); err != nil {
		c.Quit()
		return nil, fmt.Errorf("ftp: login: %w", err)
	}
	return c, nil
}

func (o *ops) get(ctx context.Context) (*ftp.ServerConn, error) {
	o.mu.Lock()
	if n := len(o.idle); n > 0 {
		c := o.idle[n-1]
		o.idle = o.idle[:n-1]
		o.mu.Unlock()
		return c, nil
	}
	o.mu.Unlock()
	return o.dial(ctx)
}

// put returns c to the pool unless the last error says the connection is
// gone (then it is dropped).
func (o *ops) put(c *ftp.ServerConn, err error) {
	var tp *textproto.Error
	if err != nil && !errors.As(err, &tp) {
		c.Quit()
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.idle) >= o.cfg.Conns {
		c.Quit()
		return
	}
	o.idle = append(o.idle, c)
}

// do runs fn on a pooled connection, once more on a fresh one when a
// pooled connection turns out to have been closed by the server (idle
// timeouts are common on FTP).
func (o *ops) do(ctx context.Context, fn func(c *ftp.ServerConn) error) error {
	err := o.once(ctx, fn)
	var tp *textproto.Error
	if err != nil && !errors.As(err, &tp) && !errors.Is(err, storage.ErrNotFound) {
		err = o.once(ctx, fn)
	}
	return err
}

func (o *ops) once(ctx context.Context, fn func(c *ftp.ServerConn) error) error {
	c, err := o.get(ctx)
	if err != nil {
		return err
	}
	err = fn(c)
	o.put(c, err)
	return mapErr(err)
}

func mapErr(err error) error {
	var tp *textproto.Error
	if errors.As(err, &tp) && tp.Code == ftp.StatusFileUnavailable {
		return fmt.Errorf("%w: %v", storage.ErrNotFound, err)
	}
	return err
}

func (o *ops) remote(p string) string {
	switch {
	case o.cfg.Root == "" && p == "":
		return "."
	case o.cfg.Root == "":
		return p
	case p == "":
		return o.cfg.Root
	}
	return o.cfg.Root + "/" + p
}

func info(e *ftp.Entry) storage.Info {
	return storage.Info{Name: path.Base(e.Name), Size: int64(e.Size), ModTime: e.Time, IsDir: e.Type == ftp.EntryTypeFolder}
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	if p == "" {
		var in storage.Info
		err := o.do(ctx, func(c *ftp.ServerConn) error {
			// Changing into it proves the root exists and is a folder.
			cur, err := c.CurrentDir()
			if err != nil {
				return err
			}
			if err := c.ChangeDir(o.remote("")); err != nil {
				return err
			}
			in = storage.Info{IsDir: true}
			return c.ChangeDir(cur)
		})
		return in, err
	}
	o.mu.Lock()
	mode := o.mlst
	o.mu.Unlock()
	if mode != no {
		var in storage.Info
		err := o.do(ctx, func(c *ftp.ServerConn) error {
			e, err := c.GetEntry(o.remote(p))
			if err == nil {
				in = info(e)
			}
			return err
		})
		var tp *textproto.Error
		notSupported := errors.As(err, &tp) && (tp.Code == ftp.StatusNotImplemented || tp.Code == ftp.StatusBadCommand ||
			tp.Code == ftp.StatusNotImplementedParameter) || err != nil && strings.Contains(err.Error(), "not supported")
		if !notSupported {
			if mode == unknown && err == nil {
				o.setMLST(yes)
			}
			return in, err
		}
		o.setMLST(no)
	}
	// No MLST: find the entry in its parent's listing.
	list, err := o.List(ctx, storage.Parent(p))
	if err != nil {
		return storage.Info{}, err
	}
	name := storage.Name(p)
	for _, e := range list {
		if e.Name == name {
			return e, nil
		}
	}
	return storage.Info{}, storage.ErrNotFound
}

func (o *ops) setMLST(v atomic3) {
	o.mu.Lock()
	o.mlst = v
	o.mu.Unlock()
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	var out []storage.Info
	err := o.do(ctx, func(c *ftp.ServerConn) error {
		list, err := c.List(o.remote(dir))
		if err != nil {
			return err
		}
		out = make([]storage.Info, 0, len(list))
		for _, e := range list {
			if e.Type == ftp.EntryTypeLink {
				continue
			}
			out = append(out, info(e))
		}
		return nil
	})
	return out, err
}

// reader holds its connection until closed, then returns it to the pool.
type reader struct {
	*ftp.Response
	o *ops
	c *ftp.ServerConn
}

func (r *reader) Close() error {
	err := r.Response.Close()
	r.o.put(r.c, err)
	return err
}

func (o *ops) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	c, err := o.get(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.RetrFrom(o.remote(p), uint64(offset))
	if err != nil {
		o.put(c, err)
		return nil, mapErr(err)
	}
	return &reader{Response: resp, o: o, c: c}, nil
}

func (o *ops) Create(ctx context.Context, p string, r io.Reader, _ int64) error {
	return o.once(ctx, func(c *ftp.ServerConn) error { return c.Stor(o.remote(p), r) })
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	return o.do(ctx, func(c *ftp.ServerConn) error { return c.MakeDir(o.remote(p)) })
}

func (o *ops) RemoveFile(ctx context.Context, p string) error {
	return o.do(ctx, func(c *ftp.ServerConn) error { return c.Delete(o.remote(p)) })
}

// RemoveLink: some servers list a link to a folder as the folder. DELE
// takes a link away and refuses a real folder, so it is tried first.
func (o *ops) RemoveLink(ctx context.Context, p string) (bool, error) {
	err := o.RemoveFile(ctx, p)
	var tp *textproto.Error
	if errors.Is(err, storage.ErrNotFound) || errors.As(err, &tp) {
		return false, nil // refused: a folder
	}
	return err == nil, err
}

func (o *ops) RemoveDir(ctx context.Context, p string) error {
	return o.do(ctx, func(c *ftp.ServerConn) error { return c.RemoveDir(o.remote(p)) })
}

// Rename: a Unix server renames over an existing file (rename(2)); one
// that refuses gets the old file moved aside first (treefs.Replace).
func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	err := o.rename(ctx, from, to)
	if err != nil && replace {
		return treefs.Replace(ctx, from, to, o.rename, o.RemoveFile)
	}
	return err
}

func (o *ops) rename(ctx context.Context, from, to string) error {
	return o.do(ctx, func(c *ftp.ServerConn) error { return c.Rename(o.remote(from), o.remote(to)) })
}
