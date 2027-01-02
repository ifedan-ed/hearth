// Package sftp is the storage backend on an SSH server's SFTP: a folder on
// any machine that has SSH, mounted into Hearth.
//
// The server's host key is pinned: Config.HostKey holds its SHA-256
// fingerprint (as `ssh-keygen -lf` shows it), and a server presenting any
// other key is refused. Accepting any key needs InsecureHostKey set
// explicitly; there is no "trust on first use" that would hide a changed
// key. One SSH connection is kept and re-dialled after it drops.
//
// ETags come from size and modification time, which SFTP gives in whole
// seconds: two writes of the same size within one second share an ETag.
package sftp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"hearth/internal/netguard"
	"hearth/internal/storage"
	"hearth/internal/storage/treefs"
)

// Config is one SFTP mount.
type Config struct {
	Host     string
	Port     int // 22 when 0
	Username string
	// Password or PrivateKey (PEM, unencrypted or with Passphrase); one is
	// needed.
	Password   string
	PrivateKey string
	Passphrase string
	// HostKey is the server's Ed25519 key's SHA-256 fingerprint
	// ("SHA256:...", from ssh-keyscan -t ed25519 host | ssh-keygen -lf -);
	// a server without an Ed25519 key is checked against its next best.
	HostKey string
	// InsecureHostKey accepts any host key. Only when set on purpose.
	InsecureHostKey bool
	// Root is the folder on the server that the mount shows; relative to
	// the login folder unless it starts with "/".
	Root string
	// Timeout for dialling (10 s when 0); signing in may take three times
	// as long, and a server silent for some minutes more is let go (alive).
	Timeout time.Duration
	// Dialer, when set, makes the connection (a person's own mount or
	// backup target: external.OwnDialer, the open internet only).
	Dialer *net.Dialer
}

// Backend is an SFTP mount.
type Backend struct {
	*treefs.Backend
	ops *ops
}

// New checks cfg and returns the backend; it connects on first use.
func New(cfg Config) (*Backend, error) {
	if cfg.Host == "" || cfg.Username == "" {
		return nil, errors.New("sftp: host and username are required")
	}
	if cfg.Password == "" && cfg.PrivateKey == "" {
		return nil, errors.New("sftp: a password or a private key is required")
	}
	if cfg.HostKey == "" && !cfg.InsecureHostKey {
		return nil, errors.New("sftp: the server's host key fingerprint is required (or insecure host key on purpose)")
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	o := &ops{cfg: cfg}
	return &Backend{Backend: treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), ops: o}, nil
}

// Check connects and stats the root, so a mount form can say at once
// whether the settings work.
func (b *Backend) Check(ctx context.Context) error {
	_, err := b.Stat(ctx, "")
	return err
}

// Close drops the connection.
func (b *Backend) Close() error { return b.ops.close() }

type ops struct {
	cfg Config
	mu  sync.Mutex
	ssh *ssh.Client
	c   *sftp.Client
}

func (o *ops) clientConfig() (*ssh.ClientConfig, error) {
	var auth []ssh.AuthMethod
	if o.cfg.PrivateKey != "" {
		var signer ssh.Signer
		var err error
		if o.cfg.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(o.cfg.PrivateKey), []byte(o.cfg.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(o.cfg.PrivateKey))
		}
		if err != nil {
			return nil, fmt.Errorf("sftp: private key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if o.cfg.Password != "" {
		auth = append(auth, ssh.Password(o.cfg.Password))
	}
	hostKey := ssh.InsecureIgnoreHostKey()
	if !o.cfg.InsecureHostKey {
		want := o.cfg.HostKey
		hostKey = func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if got := ssh.FingerprintSHA256(key); got != want {
				return fmt.Errorf("sftp: host key %s does not match the pinned %s", got, want)
			}
			return nil
		}
	}
	// Ed25519 first: the key people fingerprint (ssh-keyscan -t ed25519 host
	// | ssh-keygen -lf -), so the pinned one is the one the server shows.
	algos := []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	return &ssh.ClientConfig{User: o.cfg.Username, Auth: auth, HostKeyCallback: hostKey, HostKeyAlgorithms: algos,
		Timeout: o.cfg.Timeout}, nil
}

// client returns the open SFTP client, dialling if needed.
func (o *ops) client(ctx context.Context) (*sftp.Client, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.c != nil {
		return o.c, nil
	}
	cc, err := o.clientConfig()
	if err != nil {
		return nil, err
	}
	d := netguard.Dialer(o.cfg.Timeout)
	if o.cfg.Dialer != nil {
		d = o.cfg.Dialer
	}
	addr := net.JoinHostPort(o.cfg.Host, strconv.Itoa(o.cfg.Port))
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("sftp: %w", err)
	}
	// Everyone who uses this storage waits for this connection: signing in
	// ends after a time, and with the request that asked.
	_ = conn.SetDeadline(time.Now().Add(3 * o.cfg.Timeout))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cc)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("sftp: %w", err)
	}
	o.ssh = ssh.NewClient(sc, chans, reqs)
	// Concurrent reads and writes: large transfers stream instead of
	// waiting for each 32 KB packet's answer.
	o.c, err = sftp.NewClient(o.ssh, sftp.UseConcurrentReads(true), sftp.UseConcurrentWrites(true))
	if err != nil {
		o.ssh.Close()
		o.c, o.ssh = nil, nil
		return nil, fmt.Errorf("sftp: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	go alive(o.ssh, o.cfg.Timeout)
	return o.c, nil
}

// alive asks the server now and then whether it is there, and closes the
// connection when no answer comes: what waits on it ends, and the next
// request dials again. The connection is shared, so a request that ends
// does not close it. The wait is long, for the question stands in line
// behind an upload on a slow line.
func alive(c *ssh.Client, unit time.Duration) {
	for {
		time.Sleep(3 * unit)
		t := time.AfterFunc(12*unit, func() { c.Close() })
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		t.Stop()
		if err != nil {
			return
		}
	}
}

func (o *ops) close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.c != nil {
		o.c.Close()
		o.ssh.Close()
		o.c, o.ssh = nil, nil
	}
	return nil
}

// do runs fn with a client, re-dialling once when the connection was lost
// (the server restarted, an idle connection was cut).
func (o *ops) do(ctx context.Context, fn func(c *sftp.Client) error) error {
	err := o.once(ctx, fn)
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) {
		o.close()
		err = o.once(ctx, fn)
	}
	return err
}

// once runs fn without a retry: for a write, whose body cannot be read twice.
func (o *ops) once(ctx context.Context, fn func(c *sftp.Client) error) error {
	c, err := o.client(ctx)
	if err != nil {
		return err
	}
	err = fn(c)
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) {
		o.close()
	}
	return mapErr(err)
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

func (o *ops) remote(p string) string {
	if p == "" {
		if o.cfg.Root == "" {
			return "."
		}
		return o.cfg.Root
	}
	if o.cfg.Root == "" {
		return p
	}
	return path.Join(o.cfg.Root, p)
}

func info(fi os.FileInfo) storage.Info {
	return storage.Info{Name: fi.Name(), Size: fi.Size(), ModTime: fi.ModTime(), IsDir: fi.IsDir()}
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	var in storage.Info
	err := o.do(ctx, func(c *sftp.Client) error {
		fi, err := c.Stat(o.remote(p))
		if err == nil {
			in = info(fi)
		}
		return err
	})
	return in, err
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	var out []storage.Info
	err := o.do(ctx, func(c *sftp.Client) error {
		list, err := c.ReadDir(o.remote(dir))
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
	var f *sftp.File
	err := o.do(ctx, func(c *sftp.Client) error {
		var err error
		f, err = c.Open(o.remote(p))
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
	return o.once(ctx, func(c *sftp.Client) error {
		f, err := c.OpenFile(o.remote(p), os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			return err
		}
		_, err = f.ReadFrom(r)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	return o.do(ctx, func(c *sftp.Client) error { return c.Mkdir(o.remote(p)) })
}

func (o *ops) RemoveFile(ctx context.Context, p string) error {
	return o.do(ctx, func(c *sftp.Client) error { return c.Remove(o.remote(p)) })
}

// RemoveLink: Stat follows links, so a link to a folder looks like one.
func (o *ops) RemoveLink(ctx context.Context, p string) (bool, error) {
	link := false
	err := o.do(ctx, func(c *sftp.Client) error {
		fi, err := c.Lstat(o.remote(p))
		link = err == nil && fi.Mode()&fs.ModeSymlink != 0
		return err
	})
	if err != nil || !link {
		return false, err
	}
	return true, o.RemoveFile(ctx, p)
}

func (o *ops) RemoveDir(ctx context.Context, p string) error {
	return o.do(ctx, func(c *sftp.Client) error { return c.RemoveDirectory(o.remote(p)) })
}

// Rename uses OpenSSH's posix-rename to replace a file in one step; plain
// SFTP rename refuses an existing target, which is what a move wants.
func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	return o.do(ctx, func(c *sftp.Client) error {
		if replace {
			return c.PosixRename(o.remote(from), o.remote(to))
		}
		return c.Rename(o.remote(from), o.remote(to))
	})
}
