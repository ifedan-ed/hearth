package external

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"hearth/internal/netguard"
	"hearth/internal/storage"
	"hearth/internal/storage/oauthtoken"
)

func TestKindsDescribeEveryBuilder(t *testing.T) {
	want := "dropbox ftp gdrive local " + KindFileServer + " onedrive s3 sftp smb webdav"
	if got := strings.Join(Names(), " "); got != want {
		t.Fatalf("kinds %q", got)
	}
	for _, k := range Kinds() {
		last := k.Params[len(k.Params)-1]
		if last.Name != "read_only" {
			t.Errorf("%s lacks the read-only switch", k.Name)
		}
		for _, p := range k.Params {
			if p.Label == "" || p.Type == "" {
				t.Errorf("%s.%s has no label or type", k.Name, p.Name)
			}
		}
	}
}

func TestValidateNamesEveryMistake(t *testing.T) {
	err := Config{Kind: "sftp", Params: map[string]string{"port": "99999", "password": "oops", "colour": "red"}}.Validate(Options{})
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{"Host is required", "Username is required", "port number", "must be stored as a secret",
		`unknown field "colour"`, "host key fingerprint"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in: %v", want, err)
		}
	}
	if err := (Config{Kind: "nfs"}).Validate(Options{}); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestLocalRootsAndReadOnly(t *testing.T) {
	ctx := context.Background()
	allowed := t.TempDir()
	inside := filepath.Join(allowed, "photos")
	os.MkdirAll(inside, 0o755)
	os.WriteFile(filepath.Join(inside, "a.txt"), []byte("hello"), 0o644)
	for _, bad := range []string{"/etc", "relative/path", allowed + "/../etc", allowed + "x"} {
		_, err := Open(ctx, Config{Kind: "local", Params: map[string]string{"path": bad}}, Options{LocalRoots: []string{allowed}})
		if err == nil {
			t.Errorf("%s allowed", bad)
		}
	}
	if _, err := Open(ctx, Config{Kind: "local", Params: map[string]string{"path": inside}}, Options{}); err == nil {
		t.Fatal("a server folder was allowed with no allowed roots")
	}
	b, err := Open(ctx, Config{Kind: "local", Params: map[string]string{"path": inside, "read_only": "true"}},
		Options{LocalRoots: []string{allowed}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := b.Read(ctx, "a.txt", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "hello" {
		t.Fatal(string(got))
	}
	if err := b.Remove(ctx, "a.txt"); !errors.Is(err, storage.ErrReadOnly) {
		t.Fatalf("read-only mount removed a file: %v", err)
	}
}

func TestBuildEveryKindWithoutConnecting(t *testing.T) {
	ctx := context.Background()
	oauth := map[string]string{"client_secret": "s", "refresh_token": "r"}
	for kind, c := range map[string]Config{
		"s3":           {Params: map[string]string{"endpoint": "s3.example.com", "bucket": "b", "access_key": "a"}, Secret: map[string]string{"secret_key": "k"}},
		"smb":          {Params: map[string]string{"host": "nas", "share": "s", "username": "u"}, Secret: map[string]string{"password": "p"}},
		"sftp":         {Params: map[string]string{"host": "h", "username": "u", "host_key": "SHA256:x"}, Secret: map[string]string{"password": "p"}},
		"ftp":          {Params: map[string]string{"host": "h", "username": "u", "tls": "true"}, Secret: map[string]string{"password": "p"}},
		"webdav":       {Params: map[string]string{"url": "https://dav.example.com/x"}},
		KindFileServer: {Params: map[string]string{"url": "https://cloud.example.com", "username": "u"}, Secret: map[string]string{"app_password": "p"}},
		"gdrive":       {Params: map[string]string{"client_id": "c"}, Secret: oauth},
		"onedrive":     {Params: map[string]string{"client_id": "c", "drive_id": "d"}, Secret: oauth},
		"dropbox":      {Params: map[string]string{"client_id": "c", "root": "Apps/Hearth"}, Secret: oauth},
	} {
		c.Kind = kind
		if _, err := Open(ctx, c, Options{}); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	// An OAuth mount never connected is valid to store but cannot open.
	_, err := Open(ctx, Config{Kind: "dropbox", Params: map[string]string{"client_id": "c"}, Secret: map[string]string{"client_secret": "s"}}, Options{})
	if !errors.Is(err, oauthtoken.ErrNoRefreshToken) {
		t.Fatalf("not connected: %v", err)
	}
	for _, k := range []string{"gdrive", "onedrive", "dropbox"} {
		if a, tk, _, ok := OAuthEndpoints(k); !ok || !strings.HasPrefix(a, "https://") || !strings.HasPrefix(tk, "https://") {
			t.Errorf("%s endpoints", k)
		}
	}
}

// TestOpenRealServers goes through the registry to each real server the
// test environment has (scripts/test-external.sh), writing and reading
// one file: the settings names reach the backends correctly.
func TestOpenRealServers(t *testing.T) {
	ctx := context.Background()
	hostPort := func(env string) (string, string) {
		h, p, _ := strings.Cut(os.Getenv(env), ":")
		return h, p
	}
	cases := map[string]Config{}
	if os.Getenv("TEST_SFTP_ADDR") != "" {
		h, p := hostPort("TEST_SFTP_ADDR")
		cases["sftp"] = Config{Kind: "sftp", Params: map[string]string{"host": h, "port": p, "username": os.Getenv("TEST_SFTP_USER"),
			"root": os.Getenv("TEST_SFTP_ROOT"), "host_key": os.Getenv("TEST_SFTP_HOSTKEY")}, Secret: map[string]string{"password": os.Getenv("TEST_SFTP_PASSWORD")}}
		if os.Getenv("TEST_SFTP_HOSTKEY") == "" {
			// CI's SFTP service makes a new host key every run; pinning is
			// proven by the sftp package's own test.
			cases["sftp"].Params["insecure_host_key"] = "true"
		}
	}
	if os.Getenv("TEST_SMB_ADDR") != "" {
		h, p := hostPort("TEST_SMB_ADDR")
		cases["smb"] = Config{Kind: "smb", Params: map[string]string{"host": h, "port": p, "username": os.Getenv("TEST_SMB_USER"),
			"share": os.Getenv("TEST_SMB_SHARE")}, Secret: map[string]string{"password": os.Getenv("TEST_SMB_PASSWORD")}}
	}
	if os.Getenv("TEST_FTP_ADDR") != "" {
		h, p := hostPort("TEST_FTP_ADDR")
		cases["ftp"] = Config{Kind: "ftp", Params: map[string]string{"host": h, "port": p, "username": os.Getenv("TEST_FTP_USER")},
			Secret: map[string]string{"password": os.Getenv("TEST_FTP_PASSWORD")}}
	}
	if os.Getenv("TEST_WEBDAV_URL") != "" {
		cases["webdav"] = Config{Kind: "webdav", Params: map[string]string{"url": os.Getenv("TEST_WEBDAV_URL"), "username": os.Getenv("TEST_WEBDAV_USER")},
			Secret: map[string]string{"password": os.Getenv("TEST_WEBDAV_PASSWORD")}}
	}
	if os.Getenv("TEST_REFERENCE_URL") != "" {
		cases[KindFileServer] = Config{Kind: KindFileServer, Params: map[string]string{"url": os.Getenv("TEST_REFERENCE_URL"), "username": os.Getenv("TEST_REFERENCE_USER")},
			Secret: map[string]string{"app_password": os.Getenv("TEST_REFERENCE_PASSWORD")}}
	}
	if os.Getenv("TEST_S3_ENDPOINT") != "" {
		cases["s3"] = Config{Kind: "s3", Params: map[string]string{"endpoint": os.Getenv("TEST_S3_ENDPOINT"), "bucket": os.Getenv("TEST_S3_BUCKET"),
			"access_key": os.Getenv("TEST_S3_ACCESS_KEY"), "use_ssl": "false", "prefix": "registry-test"}, Secret: map[string]string{"secret_key": os.Getenv("TEST_S3_SECRET_KEY")}}
	}
	if len(cases) == 0 {
		t.Skip("no TEST_* servers: run scripts/test-external.sh")
	}
	for kind, c := range cases {
		t.Run(kind, func(t *testing.T) {
			b, err := Open(ctx, c, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if kind == "s3" {
				// A fresh S3 server has no bucket yet.
				mc := b.(interface{ Client() *minio.Client }).Client()
				bucket := c.Params["bucket"]
				if ok, err := mc.BucketExists(ctx, bucket); err == nil && !ok {
					if err := mc.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			name := "registry-" + kind + ".txt"
			if _, err := b.Write(ctx, name, strings.NewReader("via the registry"), -1); err != nil {
				t.Fatal(err)
			}
			r, err := b.Read(ctx, name, 4, -1)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(r)
			r.Close()
			if string(got) != "the registry" {
				t.Fatalf("read %q", got)
			}
			if err := b.Remove(ctx, name); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestOwnDialerKeepsEveryKindOffTheLocalNetwork: with OwnDialer, no kind
// that names a server connects to an address on this machine (the stand-in
// for Hearth's own network): nothing arrives at the listener, and the
// check's words say why. Without a dialer (an admin's mount) the same
// settings do connect.
func TestOwnDialerKeepsEveryKindOffTheLocalNetwork(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			c.Close()
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	kinds := map[string]Config{
		"s3": {Kind: "s3", Params: map[string]string{"endpoint": ln.Addr().String(), "bucket": "bucket", "access_key": "a", "use_ssl": "false"},
			Secret: map[string]string{"secret_key": "s"}},
		"smb": {Kind: "smb", Params: map[string]string{"host": host, "port": port, "share": "s", "username": "u"},
			Secret: map[string]string{"password": "p"}},
		"sftp": {Kind: "sftp", Params: map[string]string{"host": host, "port": port, "username": "u", "insecure_host_key": "true"},
			Secret: map[string]string{"password": "p"}},
		"ftp": {Kind: "ftp", Params: map[string]string{"host": host, "port": port, "username": "u"},
			Secret: map[string]string{"password": "p"}},
		"webdav":       {Kind: "webdav", Params: map[string]string{"url": "http://" + ln.Addr().String() + "/"}},
		KindFileServer: {Kind: KindFileServer, Params: map[string]string{"url": "http://" + ln.Addr().String(), "username": "u"}, Secret: map[string]string{"app_password": "p"}},
	}
	// Every kind that names a server is here: a new one joins the list.
	for _, k := range Kinds() {
		if _, ok := kinds[k.Name]; !ok && k.Name != "local" && !k.OAuth {
			t.Errorf("kind %q is not tried against the own dialer", k.Name)
		}
	}
	list := func(cfg Config, opts Options) error {
		// Short: S3's client tries again for a while after a refusal.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		b, err := Open(ctx, cfg, opts)
		if err != nil {
			t.Fatal(err)
		}
		if c, ok := b.(io.Closer); ok {
			defer c.Close()
		}
		_, err = b.List(ctx, "")
		return err
	}
	for name, cfg := range kinds {
		err := list(cfg, Options{Dialer: OwnDialer(false)})
		if err == nil {
			t.Errorf("%s: listed a server on this machine", name)
		}
		// S3's client may end on its own time limit instead; the others
		// carry the refusal, which the check words for the person.
		if name != "s3" && (!errors.Is(err, netguard.ErrPrivate) || CheckFailure(err) != NotOnInternet) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := accepted.Load(); n != 0 {
		t.Fatalf("%d connections reached this machine through the own dialer", n)
	}
	// An admin's mount (no dialer) reaches the same address.
	for name, cfg := range kinds {
		err := list(cfg, Options{})
		if accepted.Swap(0) == 0 {
			t.Errorf("%s: an admin's mount did not connect: %v", name, err)
		}
	}
}
