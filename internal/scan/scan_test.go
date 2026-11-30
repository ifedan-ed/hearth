package scan

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/scan/scantest"
)

// eicar is the standard antivirus test file: harmless, and detected by
// every scanner on purpose.
const eicar = `X5O!P%@AP[4\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`

func scanner(t *testing.T) *Scanner {
	addr := os.Getenv("TEST_CLAMAV_ADDRESS")
	if addr == "" {
		t.Skip("TEST_CLAMAV_ADDRESS not set: run scripts/test-media.sh (needs a real clamd)")
	}
	return New(addr, time.Minute)
}

func TestRealClamd(t *testing.T) {
	s := scanner(t)
	ctx := context.Background()
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	v, err := s.Version(ctx)
	if err != nil || !strings.HasPrefix(v, "ClamAV") {
		t.Fatalf("version %q %v", v, err)
	}
	t.Log(v)
	r, err := s.Scan(ctx, strings.NewReader(eicar))
	if err != nil || r.Status != Infected || !strings.Contains(r.Signature, "Eicar") {
		t.Fatalf("eicar: %+v %v", r, err)
	}
	// A clean file over several chunks.
	clean := bytes.Repeat([]byte("hearth clean data "), 100_000)
	start := time.Now()
	r, err = s.Scan(ctx, bytes.NewReader(clean))
	if err != nil || r.Status != Clean {
		t.Fatalf("clean: %+v %v", r, err)
	}
	t.Logf("%.1f MB clean scanned in %v", float64(len(clean))/1e6, time.Since(start).Round(time.Millisecond))
	// The test file inside a zip, after a member larger than several
	// chunks: found only if clamd got the whole stream in order.
	r, err = s.Scan(ctx, bytes.NewReader(zipWithEicar(t, 600<<10)))
	if err != nil || r.Status != Infected {
		t.Fatalf("eicar in a zip after %d chunks: %+v %v", 600<<10/chunkSize, r, err)
	}
}

// zipWithEicar is a zip holding padding bytes, then the test file.
func zipWithEicar(t *testing.T, padding int) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, f := range []struct {
		name string
		data []byte
	}{{"padding.bin", bytes.Repeat([]byte{0x5a}, padding)}, {"eicar.com", []byte(eicar)}} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(f.data)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestParse(t *testing.T) {
	for ans, want := range map[string]Status{
		"stream: OK": Clean, "stream: Win.Test.EICAR_HDB-1 FOUND": Infected,
		"INSTREAM size limit exceeded. ERROR": TooLarge,
	} {
		r, err := parse(ans)
		if err != nil || r.Status != want {
			t.Errorf("%q: %+v %v", ans, r, err)
		}
	}
	if _, err := parse("garbage ERROR"); err == nil {
		t.Error("an error answer passed")
	}
}

// A fake clamd that stops after its limit, as the real one does.
func TestTooLargeAndUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				buf := make([]byte, 64<<10)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("INSTREAM size limit exceeded. ERROR\x00"))
				c.Close()
			}()
		}
	}()
	s := New(ln.Addr().String(), 5*time.Second)
	r, err := s.Scan(context.Background(), bytes.NewReader(make([]byte, 4<<20)))
	if err != nil || r.Status != TooLarge {
		t.Fatalf("%+v %v", r, err)
	}
	dead := New("127.0.0.1:1", time.Second)
	if _, err := dead.Scan(context.Background(), strings.NewReader("x")); err == nil {
		t.Fatal("no error from an unreachable clamd")
	}
}

// slowReader gives n chunks, one every gap, as a slow upload does.
type slowReader struct {
	n   int
	gap time.Duration
}

func (r *slowReader) Read(b []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	time.Sleep(r.gap)
	r.n--
	return copy(b, bytes.Repeat([]byte("x"), min(len(b), 1000))), nil
}

// The timeout is clamd's silence: an upload slower than it in total, whose
// chunks keep coming, is still scanned to a verdict.
func TestSlowUploadScanned(t *testing.T) {
	c, err := scantest.Listen("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := New(c.Addr(), 300*time.Millisecond)
	start := time.Now()
	r, err := s.Scan(context.Background(), &slowReader{n: 6, gap: 150 * time.Millisecond})
	if err != nil || r.Status != Clean {
		t.Fatalf("%+v %v", r, err)
	}
	if time.Since(start) < 800*time.Millisecond {
		t.Fatal("the upload was not slow")
	}
}

// nested is a zip inside a zip, depth times over, around body.
func nested(t *testing.T, depth int, body []byte) []byte {
	for i := 0; i < depth; i++ {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		w, err := zw.Create("inner.zip")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		body = b.Bytes()
	}
	return body
}

// clamd's limits, as deploy/clamav sets it (AlertExceedsMax yes,
// HeuristicScanPrecedence no): an archive nested deeper than clamd goes
// is said as "limits hit", never "clean" and never a virus; a virus in the
// same archive, within reach, is still named.
func TestRealClamdLimits(t *testing.T) {
	s := scanner(t)
	ctx := context.Background()
	deep := nested(t, 25, []byte("nothing here"))
	r, err := s.Scan(ctx, bytes.NewReader(deep))
	if err != nil || r.Status != LimitsHit || !strings.HasPrefix(r.Signature, limitsPrefix) {
		t.Fatalf("an archive past the recursion limit: %+v %v (is AlertExceedsMax on?)", r, err)
	}
	t.Log(r.Signature)
	// The virus near the top, the deep nesting beside it.
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create("deep.zip")
	_, _ = w.Write(deep)
	w, _ = zw.Create("eicar.com")
	_, _ = w.Write([]byte(eicar))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = s.Scan(ctx, bytes.NewReader(b.Bytes()))
	if err != nil || r.Status != Infected || !strings.Contains(r.Signature, "Eicar") {
		t.Fatalf("a virus beside a limit: %+v %v", r, err)
	}
	n, err := s.DBVersion(ctx)
	if err != nil || n < 20000 {
		t.Fatalf("database version %d %v", n, err)
	}
}

func TestParseDBVersion(t *testing.T) {
	for in, want := range map[string]int{
		"ClamAV 1.4.7/28191/Sun Nov 22 06:27:13 2026": 28191,
		"ClamAV stand-in/2/Tue Nov 24 06:27:44 2026":  2,
	} {
		if got, err := ParseDBVersion(in); err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "ClamAV 1.4.7", "ClamAV 1.4.7/x/y"} {
		if _, err := ParseDBVersion(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
