package archive

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	kgzip "github.com/klauspost/compress/gzip"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// The fixtures' contents (testdata/make.sh) and password.
const (
	hello    = "Hello from a made-up archive.\n"
	notes    = "Notes inside a folder.\nSecond line.\n"
	password = "Secret123"
)

// memSource is an archive in memory, as a Source.
type memSource struct{ *bytes.Reader }

func (m memSource) Size() int64 { return m.Reader.Size() }

func source(b []byte) Source { return memSource{bytes.NewReader(b)} }

func fixture(t *testing.T, name string) Source {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return source(b)
}

// readAll extracts every file of an archive into a map of path to
// content, with the entries seen.
func readAll(kind Kind, src Source, opt Options) (map[string]string, []Entry, error) {
	r, err := Open(kind, src, opt)
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	got := map[string]string{}
	var seen []Entry
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return got, seen, nil
		}
		if err != nil {
			return got, seen, err
		}
		seen = append(seen, e)
		if e.Dir || e.Skipped() {
			continue
		}
		body, err := r.Open()
		if err != nil {
			return got, seen, err
		}
		b, err := io.ReadAll(body)
		if err != nil {
			return got, seen, err
		}
		got[e.Path] = string(b)
	}
}

// TestToolFixtures opens archives made by 7-Zip, Info-ZIP, RAR and GNU
// tar (testdata/make.sh): plain, ZipCrypto, AES-128 stored, AES-256,
// RAR with encrypted data and with encrypted names.
func TestToolFixtures(t *testing.T) {
	cases := []struct {
		file      string
		encrypted bool
		names     bool // the names themselves need the password (RAR -hp)
	}{
		{"7zip-plain.zip", false, false},
		{"7zip-aes256.zip", true, false},
		{"7zip-aes128-store.zip", true, false},
		{"7zip-zipcrypto.zip", true, false},
		{"infozip-zipcrypto.zip", true, false},
		{"made.tar", false, false},
		{"made.tar.gz", false, false},
		{"made.tar.bz2", false, false},
		{"made.tar.xz", false, false},
		{"rar5-plain.rar", false, false},
		{"rar5-pass.rar", true, false},
		{"rar5-headers.rar", true, true},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			kind, ok := KindOf(c.file)
			if !ok {
				t.Fatalf("no kind for %s", c.file)
			}
			var src Source
			if c.file == "made.tar" {
				src = plainTar(t)
			} else {
				src = fixture(t, c.file)
			}
			opt := Options{}
			if c.encrypted {
				opt.Password = password
			}
			got, seen, err := readAll(kind, src, opt)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if got["hello.txt"] != hello || got["Folder/notes.txt"] != notes {
				t.Fatalf("contents: %q", got)
			}
			for _, e := range seen {
				if e.Encrypted != (c.encrypted && !e.Dir) {
					t.Errorf("%s: encrypted %v", e.Name, e.Encrypted)
				}
			}
			if !c.encrypted {
				return
			}
			// No password: told so, at the start for encrypted names, at
			// the first file's bytes otherwise.
			if _, _, err := readAll(kind, src, Options{}); !errors.Is(err, ErrPassword) {
				t.Errorf("no password: %v", err)
			}
			if _, _, err := readAll(kind, src, Options{Password: "wrong one"}); !errors.Is(err, ErrWrongPassword) {
				t.Errorf("wrong password: %v", err)
			}
		})
	}
}

// plainTar is made.tar.gz unpacked: GNU tar's own plain tar.
func plainTar(t *testing.T) Source {
	b, err := os.ReadFile("testdata/made.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	gz, err := kgzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return source(raw)
}

// TestOtherMakers opens zips that 7-Zip, Windows XP's and Windows 7's
// compressed folders and WinZip made (Go's own fixtures).
func TestOtherMakers(t *testing.T) {
	got, _, err := readAll(KindZip, fixture(t, "winxp.zip"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got["hello"] != "world \r\n" || got["dir/bar"] != "foo \r\n" || got["readonly"] != "important \r\n" {
		t.Fatalf("winxp: %q", got)
	}
	for _, f := range []string{"time-win7.zip", "time-7zip.zip", "time-winzip.zip", "utf8-7zip.zip"} {
		got, seen, err := readAll(KindZip, fixture(t, f), Options{})
		if err != nil || len(seen) != 1 {
			t.Fatalf("%s: %v %v", f, seen, err)
		}
		if seen[0].MTime.Year() != 2017 {
			t.Errorf("%s: time %v", f, seen[0].MTime)
		}
		_ = got
	}
	_, seen, _ := readAll(KindZip, fixture(t, "utf8-7zip.zip"), Options{})
	if seen[0].Path != "世界" {
		t.Errorf("utf8 name %q", seen[0].Path)
	}
}

// writeZip makes a zip with Hearth's Writer: a folder, a text file, a
// non-ASCII name and a picture (stored, as media are).
func writeZip(t *testing.T, opt WriteOptions) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := NewWriter(&buf, opt)
	when := time.Date(2026, 11, 29, 10, 30, 0, 0, time.UTC)
	if err := w.Dir("Folder", when); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"hello.txt": hello, "Folder/notes.txt": notes, "Folder/Ẹ̀kọ́ résumé.txt": strings.Repeat("ẹ́ ", 5000), "photo.jpg": "\xff\xd8 not really a picture"}
	for _, name := range []string{"hello.txt", "Folder/notes.txt", "Folder/Ẹ̀kọ́ résumé.txt", "photo.jpg"} {
		if _, err := w.File(name, when, strings.NewReader(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestRoundTripAES writes AES-256 zips (compressed and stored) and reads
// them back; the bytes never show the text, and a wrong password is
// refused before any byte of a file comes out.
func TestRoundTripAES(t *testing.T) {
	for _, store := range []bool{false, true} {
		b := writeZip(t, WriteOptions{Password: password, Store: store})
		if bytes.Contains(b, []byte("made-up archive")) {
			t.Fatal("plain text in an encrypted zip")
		}
		got, seen, err := readAll(KindZip, source(b), Options{Password: password})
		if err != nil {
			t.Fatal(err)
		}
		if got["hello.txt"] != hello || got["Folder/notes.txt"] != notes || len(got["Folder/Ẹ̀kọ́ résumé.txt"]) != len(strings.Repeat("ẹ́ ", 5000)) {
			t.Fatalf("store=%v: %q", store, got["hello.txt"])
		}
		zr, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		for _, f := range zr.File {
			if strings.HasSuffix(f.Name, "/") {
				continue
			}
			ae, ok := aesExtra(f.Extra)
			if !ok || ae.version != 2 || ae.strength != aes256 || f.CRC32 != 0 || f.Method != methodAES {
				t.Errorf("%s: %+v crc %x", f.Name, ae, f.CRC32)
			}
			if store && ae.method != zip.Store || !store && f.Name == "photo.jpg" && ae.method != zip.Store {
				t.Errorf("%s: method %d", f.Name, ae.method)
			}
			if f.Name == "Folder/Ẹ̀kọ́ résumé.txt" && f.Flags&0x800 == 0 {
				t.Error("UTF-8 flag missing")
			}
		}
		for _, e := range seen {
			if !e.Dir && !e.Encrypted {
				t.Errorf("%s not marked encrypted", e.Name)
			}
		}
		if _, _, err := readAll(KindZip, source(b), Options{Password: "Secret124"}); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("wrong password: %v", err)
		}
	}
	// A plain one round-trips too.
	got, _, err := readAll(KindZip, source(writeZip(t, WriteOptions{})), Options{})
	if err != nil || got["hello.txt"] != hello {
		t.Fatalf("plain: %v %q", err, got)
	}
}

// TestDamagedAES: a changed byte in an AES entry's data fails its MAC.
func TestDamagedAES(t *testing.T) {
	b := writeZip(t, WriteOptions{Password: password, Store: true})
	zr, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	for _, f := range zr.File {
		if f.Name == "hello.txt" {
			off, _ := f.DataOffset()
			b[off+16+2+3] ^= 1 // past the salt and check, into the data
		}
	}
	if _, _, err := readAll(KindZip, source(b), Options{Password: password}); !errors.Is(err, ErrDamaged) {
		t.Fatalf("damaged: %v", err)
	}
}

// TestDamagedAESCompressed: so does one in a compressed entry, where the
// decompressor stops before the MAC. The bytes are noise, which deflate
// stores as they are: only the MAC can tell.
func TestDamagedAESCompressed(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf, WriteOptions{Password: password})
	if _, err := w.File("noise.bin", time.Now(), io.LimitReader(&noise{}, 50<<10)); err != nil {
		t.Fatal(err)
	}
	w.Close()
	b := buf.Bytes()
	if _, _, err := readAll(KindZip, source(b), Options{Password: password}); err != nil {
		t.Fatalf("undamaged: %v", err)
	}
	zr, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	off, _ := zr.File[0].DataOffset()
	b[off+20<<10] ^= 1
	if _, _, err := readAll(KindZip, source(b), Options{Password: password}); !errors.Is(err, ErrDamaged) {
		t.Fatalf("damaged: %v", err)
	}
}

// TestDamagedCompressedTar: the last checksum of a gzip or xz stream lies
// past the tar's own end, and is compared all the same. What somebody put
// after a whole gzip stream is no damage.
func TestDamagedCompressedTar(t *testing.T) {
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	tw.WriteHeader(&tar.Header{Name: "noise.bin", Size: 50 << 10, Mode: 0o644, Typeflag: tar.TypeReg})
	io.Copy(tw, io.LimitReader(&noise{}, 50<<10))
	tw.Close()
	var gb, xb bytes.Buffer
	gz := kgzip.NewWriter(&gb)
	gz.Write(tb.Bytes())
	gz.Close()
	xw, err := xz.NewWriter(&xb)
	if err != nil {
		t.Fatal(err)
	}
	xw.Write(tb.Bytes())
	xw.Close()
	for kind, b := range map[Kind][]byte{KindTarGz: gb.Bytes(), KindTarXz: xb.Bytes()} {
		if _, _, err := readAll(kind, source(b), Options{}); err != nil {
			t.Errorf("%s undamaged: %v", kind, err)
		}
		bad := bytes.Clone(b)
		bad[len(bad)/2] ^= 1
		if _, _, err := readAll(kind, source(bad), Options{}); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s damaged: %v", kind, err)
		}
	}
	more := append(bytes.Clone(gb.Bytes()), "something after the archive"...)
	if _, _, err := readAll(KindTarGz, source(more), Options{}); err != nil {
		t.Errorf("with something after it: %v", err)
	}
}

// TestZip64EndRecord: a zip64 end record beside an ordinary one that
// names the real directory does not hide how much that one holds, and
// neither may name more records than are allowed.
func TestZip64EndRecord(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf, WriteOptions{})
	for i := 0; i < 20; i++ {
		w.File(string(rune('a'+i))+".txt", time.Now(), strings.NewReader("x"))
	}
	w.Close()
	b := buf.Bytes()
	front, end := b[:len(b)-22], b[len(b)-22:]
	with := func(records uint64) []byte {
		rec := make([]byte, 56)
		binary.LittleEndian.PutUint32(rec, 0x06064b50)
		binary.LittleEndian.PutUint64(rec[4:], 44)
		binary.LittleEndian.PutUint64(rec[32:], records)
		loc := make([]byte, 20)
		binary.LittleEndian.PutUint32(loc, 0x07064b50)
		binary.LittleEndian.PutUint64(loc[8:], uint64(len(front)))
		binary.LittleEndian.PutUint32(loc[16:], 1)
		return bytes.Join([][]byte{front, rec, loc, end}, nil)
	}
	if _, err := Open(KindZip, source(with(0)), Options{MaxEntries: 10}); !errors.Is(err, ErrTooManyEntries) {
		t.Errorf("twenty entries behind an empty zip64 record: %v", err)
	}
	if _, err := Open(KindZip, source(with(0)), Options{MaxEntries: 20}); err != nil {
		t.Errorf("twenty allowed: %v", err)
	}
	if _, err := Open(KindZip, source(with(1<<20)), Options{MaxEntries: 20}); !errors.Is(err, ErrTooManyEntries) {
		t.Errorf("a million named: %v", err)
	}
}

// TestOldZipNames: a name without the UTF-8 flag is read in DOS letters;
// a tar's that is not UTF-8 is not a name Files can use.
func TestOldZipNames(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "caf\x82.txt", NonUTF8: true})
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(w, hello)
	zw.Close()
	if got, _, err := readAll(KindZip, source(buf.Bytes()), Options{}); err != nil || got["café.txt"] != hello {
		t.Errorf("zip: %q %v", got, err)
	}
	if p, ok := Clean("caf\xe9.txt"); ok {
		t.Errorf("a name that is not UTF-8 became %q", p)
	}
}

// zipCryptoZip writes ZipCrypto entries with the test's encrypt (Hearth
// never writes them), with and without data descriptors.
func zipCryptoZip(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		crc := crc32.ChecksumIEEE([]byte(body))
		fh := &zip.FileHeader{Name: name, Method: zip.Store, Flags: 1, CRC32: crc,
			CompressedSize64: uint64(len(body) + 12), UncompressedSize64: uint64(len(body))}
		w, err := zw.CreateRaw(fh)
		if err != nil {
			t.Fatal(err)
		}
		k := newZipKeys(password)
		head := make([]byte, 12)
		head[11] = byte(crc >> 24)
		data := append(head, body...)
		encrypt(k, data)
		w.Write(data)
	}
	zw.Close()
	return buf.Bytes()
}

// encrypt is ZipCrypto's encryption, decrypt's inverse.
func encrypt(k *zipKeys, p []byte) {
	for i, c := range p {
		t := k[2] | 2
		p[i] = c ^ byte((t*(t^1))>>8)
		k.update(c)
	}
}

func TestRoundTripZipCrypto(t *testing.T) {
	b := zipCryptoZip(t, map[string]string{"hello.txt": hello, "notes.txt": notes})
	got, _, err := readAll(KindZip, source(b), Options{Password: password})
	if err != nil || got["hello.txt"] != hello || got["notes.txt"] != notes {
		t.Fatalf("%v %q", err, got)
	}
	// Wrong passwords: refused by the check byte, or (1 in 256) by the CRC.
	for _, pw := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "Secret12", "secret123"} {
		if _, _, err := readAll(KindZip, source(b), Options{Password: pw}); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("%s: %v", pw, err)
		}
	}
}

// TestSevenZipOpensOurs has 7-Zip itself test and extract an AES-256 zip
// Hearth wrote. It needs 7z (ARCHIVE_TEST_7Z names it; skipped without).
func TestSevenZipOpensOurs(t *testing.T) {
	bin := os.Getenv("ARCHIVE_TEST_7Z")
	if bin == "" {
		if p, err := exec.LookPath("7z"); err == nil {
			bin = p
		} else {
			t.Skip("no 7z: set ARCHIVE_TEST_7Z")
		}
	}
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "ours.zip")
	if err := os.WriteFile(zipPath, writeZip(t, WriteOptions{Password: password}), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "x", "-p"+password, "-o"+filepath.Join(dir, "out"), zipPath).CombinedOutput()
	if err != nil {
		t.Fatalf("7z: %v\n%s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "out", "Folder", "notes.txt"))
	if string(b) != notes {
		t.Fatalf("7z extracted %q", b)
	}
	if out, err := exec.Command(bin, "t", "-pnot it", zipPath).CombinedOutput(); err == nil {
		t.Fatalf("7z took a wrong password:\n%s", out)
	}
}

// TestClean: every way a name can climb out is refused, never mended.
func TestClean(t *testing.T) {
	good := map[string]string{"a.txt": "a.txt", "dir/": "dir", "a/b/c.txt": "a/b/c.txt", `win\path\f.txt`: "win/path/f.txt",
		"ẹ́kọ́/résumé.pdf": "ẹ́kọ́/résumé.pdf", "10:30 notes.txt": "10:30 notes.txt", "a/..b/c": "a/..b/c", "./a": "a", "./a/b/": "a/b"}
	for in, want := range good {
		if got, ok := Clean(in); !ok || got != want {
			t.Errorf("Clean(%q) = %q, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "/", "../evil", "a/../../evil", "/etc/passwd", `\\server\share`, `..\evil`, "C:/Windows/x", "c:evil",
		"a//b", "./", ".", "./../a", ".//a", "././a", "a/./b", "a/..", "a\x00b", "line\nbreak", " ", "a/ /b"} {
		if got, ok := Clean(bad); ok {
			t.Errorf("Clean(%q) = %q, allowed", bad, got)
		}
	}
}

// TestZipSlipEntries: entries that climb out, are absolute or are links
// are listed as such and never given a path.
func TestZipSlipEntries(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range []string{"../../evil.txt", "/abs.txt", "ok/fine.txt", `..\win.txt`} {
		w, _ := zw.Create(n)
		w.Write([]byte("x"))
	}
	link := &zip.FileHeader{Name: "ok/link"}
	link.SetMode(os.ModeSymlink | 0o777)
	w, _ := zw.CreateHeader(link)
	w.Write([]byte("../../../etc"))
	zw.Close()
	got, seen, err := readAll(KindZip, source(buf.Bytes()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["ok/fine.txt"] != "x" {
		t.Fatalf("extracted %q", got)
	}
	for _, e := range seen {
		switch e.Name {
		case "ok/fine.txt":
		case "ok/link":
			if !e.Link || !e.Skipped() {
				t.Errorf("link not skipped: %+v", e)
			}
		default:
			if !e.Unsafe || e.Path != "" {
				t.Errorf("%s not unsafe: %+v", e.Name, e)
			}
		}
	}
	// The same in a tar, with a hard link and a symbolic one.
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	tw.WriteHeader(&tar.Header{Name: "../up.txt", Size: 1, Mode: 0o644, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.WriteHeader(&tar.Header{Name: "sym", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
	tw.WriteHeader(&tar.Header{Name: "hard", Linkname: "../../x", Typeflag: tar.TypeLink})
	tw.Close()
	got, seen, err = readAll(KindTar, source(tb.Bytes()), Options{})
	if err != nil || len(got) != 0 || len(seen) != 3 || !seen[0].Unsafe || !seen[1].Link || !seen[2].Link {
		t.Fatalf("tar: %v %q %+v", err, got, seen)
	}
}

// drain extracts through a Guard, as Files does, and answers its error.
func drain(kind Kind, src Source, lim Limits) error {
	r, err := Open(kind, src, Options{MaxEntries: lim.MaxFiles})
	if err != nil {
		return err
	}
	g := NewGuard(lim, src.Size())
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := g.Entry(); err != nil {
			return err
		}
		if e.Dir || e.Skipped() {
			continue
		}
		if err := g.Room(e.Size); err != nil {
			return err
		}
		body, err := r.Open()
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, g.Reader(body, e)); err != nil {
			return err
		}
	}
}

// zeros is n zero bytes, streamed.
type zeros int64

func (z *zeros) Read(p []byte) (int, error) {
	if *z <= 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), int64(*z))
	clear(p[:n])
	*z -= zeros(n)
	return int(n), nil
}

// TestBombs: what a bomb does is stopped by each of the limits.
func TestBombs(t *testing.T) {
	lim := Limits{MaxBytes: 1 << 30, MaxFiles: 1000, MaxRatio: 200}
	// One entry of 300 MB of zeros (about 300 KB deflated, 1,000 to 1),
	// declared at its true size and at a false small one.
	var buf bytes.Buffer
	w := NewWriter(&buf, WriteOptions{})
	z := zeros(300 << 20)
	w.File("zeros.bin", time.Now(), &z)
	w.Close()
	if err := drain(KindZip, source(buf.Bytes()), lim); !errors.Is(err, ErrBomb) {
		t.Fatalf("ratio: %v", err)
	}
	// The same under a high ratio, but over the byte limit (declared).
	if err := drain(KindZip, source(buf.Bytes()), Limits{MaxBytes: 100 << 20, MaxRatio: 100000}); !errors.Is(err, ErrTooMuch) {
		t.Fatalf("bytes: %v", err)
	}
	// A tar.gz bomb: no per-entry sizes in the compressed stream, so the
	// archive's own ratio stops it.
	var tb bytes.Buffer
	gz := kgzip.NewWriter(&tb)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "zeros.bin", Size: 300 << 20, Mode: 0o644, Typeflag: tar.TypeReg})
	z = zeros(300 << 20)
	io.Copy(tw, &z)
	tw.Close()
	gz.Close()
	if err := drain(KindTarGz, source(tb.Bytes()), lim); !errors.Is(err, ErrBomb) {
		t.Fatalf("tar.gz ratio: %v", err)
	}
	// Too many entries: refused from the zip's directory, before it is read.
	buf.Reset()
	w = NewWriter(&buf, WriteOptions{})
	for i := 0; i < 1500; i++ {
		w.File("f"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+".txt", time.Now(), strings.NewReader(""))
	}
	w.Close()
	if err := drain(KindZip, source(buf.Bytes()), lim); !errors.Is(err, ErrTooManyEntries) {
		t.Fatalf("entries: %v", err)
	}
	// And in a stream format, by the Guard's count.
	tb.Reset()
	tw = tar.NewWriter(&tb)
	for i := 0; i < 1500; i++ {
		tw.WriteHeader(&tar.Header{Name: "d/" + strings.Repeat("y", 1+i%50) + string(rune('a'+i%26)), Typeflag: tar.TypeReg, Mode: 0o644})
	}
	tw.Close()
	if err := drain(KindTar, source(tb.Bytes()), lim); !errors.Is(err, ErrTooMuch) {
		t.Fatalf("tar files: %v", err)
	}
}

// TestXZ reads xz with each kind of check, several streams with padding
// between them, and refuses a dictionary over the cap before allocating.
func TestXZ(t *testing.T) {
	tarOf := func(name, body string) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o644, Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
		tw.Close()
		return b.Bytes()
	}
	xzOf := func(cfg xz.WriterConfig, data []byte) []byte {
		var b bytes.Buffer
		w, err := cfg.NewWriter(&b)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(data)
		w.Close()
		return b.Bytes()
	}
	body := strings.Repeat(notes, 20000) // several blocks with a small block size
	for _, check := range []byte{xz.None, xz.CRC32, xz.CRC64, xz.SHA256} {
		x := xzOf(xz.WriterConfig{CheckSum: check, BlockSize: 64 << 10}, tarOf("notes.txt", body))
		got, _, err := readAll(KindTarXz, source(x), Options{})
		if err != nil || got["notes.txt"] != body {
			t.Fatalf("check %d: %v", check, err)
		}
		// A changed byte in the data is caught (by the check, or the
		// decoder itself).
		bad := bytes.Clone(x)
		bad[len(bad)/2] ^= 0x40
		if _, _, err := readAll(KindTarXz, source(bad), Options{}); err == nil && check != xz.None {
			t.Errorf("check %d: damage not seen", check)
		}
	}
	// Two streams with stream padding between: one tar across both.
	whole := tarOf("notes.txt", body)
	two := append(xzOf(xz.WriterConfig{}, whole[:1000]), 0, 0, 0, 0)
	two = append(two, xzOf(xz.WriterConfig{}, whole[1000:])...)
	if got, _, err := readAll(KindTarXz, source(two), Options{}); err != nil || got["notes.txt"] != body {
		t.Fatalf("two streams: %v", err)
	}
	// A 512 MB dictionary: refused at the block's header.
	big := xzOf(xz.WriterConfig{DictCap: 512 << 20}, tarOf("a", "a"))
	if _, _, err := readAll(KindTarXz, source(big), Options{}); !errors.Is(err, ErrDictionary) {
		t.Fatalf("dictionary: %v", err)
	}
	if _, _, err := readAll(KindTarXz, source(big), Options{MaxDictionary: 1 << 30}); err != nil {
		t.Fatalf("dictionary allowed: %v", err)
	}
}

// TestCheckEndsNext: a file stepped over is unpacked inside one Next, and
// Check ends it there; so it does in an xz whose blocks hold nothing.
// Before, Next went on to the end of the file.
func TestCheckEndsNext(t *testing.T) {
	var tb bytes.Buffer
	gz := kgzip.NewWriter(&tb)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "zeros.bin", Size: 100 << 20, Mode: 0o644, Typeflag: tar.TypeReg})
	z := zeros(100 << 20)
	io.Copy(tw, &z)
	tw.WriteHeader(&tar.Header{Name: "after.txt", Mode: 0o644, Typeflag: tar.TypeReg})
	tw.Close()
	gz.Close()
	stop, asked := errors.New("stop"), 0
	r, err := Open(KindTarGz, source(tb.Bytes()), Options{Check: func() error {
		if asked++; asked > 20 {
			return stop
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if e, err := r.Next(); err != nil || e.Path != "zeros.bin" {
		t.Fatalf("the first entry: %+v %v", e, err)
	}
	if e, err := r.Next(); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("went on to %+v after Check said stop", e)
	}
	if asked > 22 {
		t.Fatalf("asked %d times", asked)
	}

	x := emptyBlocks(0, 1000)
	asked = 0
	if _, _, err := readAll(KindTarXz, source(x), Options{Check: func() error {
		if asked++; asked > 20 {
			return stop
		}
		return nil
	}}); err == nil || asked > 22 {
		t.Fatalf("empty blocks: %v, asked %d times", err, asked)
	}
}

// emptyBlocks is an xz stream of n blocks that hold nothing, each naming
// the dictionary size of code, without its index.
func emptyBlocks(code byte, n int) []byte {
	sum := func(b []byte) []byte { return binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(b)) }
	out := append(bytes.Clone(xzMagic), 0, 0)
	out = append(out, sum(out[6:8])...)
	head := []byte{2, 0, 0x21, 1, code, 0, 0, 0}
	block := append(append(head, sum(head)...), 0, 0, 0, 0) // the end mark, padded
	return append(out, bytes.Repeat(block, n)...)
}

// TestXZDictionariesTogether: blocks that unpack to nothing may not go on
// asking for dictionaries.
func TestXZDictionariesTogether(t *testing.T) {
	x, err := newXZReader(bufio.NewReader(bytes.NewReader(emptyBlocks(0, 100))), Options{})
	if err != nil {
		t.Fatal(err)
	}
	x.dicts = dictsFree - 10*lzma.MinDictCap // ten more blocks
	if _, err := x.Read(make([]byte, 10)); !errors.Is(err, ErrDictionary) {
		t.Fatalf("a hundred dictionaries for nothing: %v", err)
	}
}

// TestLargeStreamed writes and reads back a large AES zip through a file
// and StreamAt while watching the heap: nothing is held whole.
func TestLargeStreamed(t *testing.T) {
	size := int64(256 << 20)
	if testing.Short() || raceOn {
		size = 64 << 20
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "big.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	peak := watchHeap(t)
	w := NewWriter(f, WriteOptions{Password: password})
	h := sha256.New()
	if _, err := w.File("big.bin", time.Now(), io.TeeReader(io.LimitReader(&noise{}, size), h)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	want := h.Sum(nil)
	st, _ := os.Stat(p)
	opens := 0
	src := NewStreamAt(st.Size(), func(off int64) (io.ReadCloser, error) {
		opens++
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		_, err = f.Seek(off, io.SeekStart)
		return f, err
	})
	defer src.Close()
	r, err := Open(KindZip, src, Options{Password: password, MaxEntries: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	body, err := r.Open()
	if err != nil {
		t.Fatal(err)
	}
	h.Reset()
	if n, err := io.Copy(h, body); err != nil || n != size {
		t.Fatalf("read %d: %v", n, err)
	}
	if !bytes.Equal(h.Sum(nil), want) {
		t.Fatal("content differs")
	}
	if got := peak(); got > 48<<20 {
		t.Fatalf("heap peaked at %d MB for a %d MB file", got>>20, size>>20)
	}
	if opens > 8 {
		t.Errorf("%d opens of the file", opens)
	}
}

// noise is bytes that do not compress (a cheap generator, not random).
type noise struct{ x uint64 }

func (n *noise) Read(p []byte) (int, error) {
	for i := range p {
		n.x = n.x*6364136223846793005 + 1442695040888963407
		p[i] = byte(n.x >> 56)
	}
	return len(p), nil
}

// watchHeap samples the heap in use until the test ends; the function it
// answers gives the highest seen.
func watchHeap(t *testing.T) func() uint64 {
	runtime.GC()
	var top uint64
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			top = max(top, m.HeapInuse)
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	var once bool
	stop := func() uint64 {
		if !once {
			once = true
			close(done)
			<-stopped
		}
		return top
	}
	t.Cleanup(func() { stop() })
	return stop
}

func TestKindOf(t *testing.T) {
	for name, want := range map[string]Kind{"a.zip": KindZip, "A.TAR.GZ": KindTarGz, "x.tgz": KindTarGz, "x.tar.bz2": KindTarBz2,
		"x.tar.xz": KindTarXz, "x.tar": KindTar, "x.rar": KindRar} {
		if k, ok := KindOf(name); !ok || k != want {
			t.Errorf("%s: %s", name, k)
		}
	}
	for _, name := range []string{"x.gz", "x.7z", ".zip", "zip", "x.xz"} {
		if _, ok := KindOf(name); ok {
			t.Errorf("%s has a kind", name)
		}
	}
	if Base("Photos.tar.gz") != "Photos" || Base("a.zip") != "a" {
		t.Error("Base")
	}
}

// TestTarOfThisFolder: a folder packed as "." (tar -C folder -czf x.tgz .)
// has "./" before every name, and comes out whole.
func TestTarOfThisFolder(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, n := range []string{"./", "./a.txt", "./sub/", "./sub/b.txt"} {
		h := &tar.Header{Name: n, Mode: 0o644, Typeflag: tar.TypeReg, Size: 1}
		if strings.HasSuffix(n, "/") {
			h.Typeflag, h.Size = tar.TypeDir, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	got, seen, err := readAll(KindTar, source(buf.Bytes()), Options{})
	if err != nil || len(seen) != 3 || got["a.txt"] != "x" || got["sub/b.txt"] != "x" {
		t.Fatalf("extracted %v of %+v: %v", got, seen, err)
	}
}
