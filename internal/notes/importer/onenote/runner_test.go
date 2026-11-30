package onenote

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"testing"
	"time"
)

// The reader is confined and capped: these tests feed it damaged,
// hostile and oversized input and check that each run ends in a clean
// error (or a clean result) within its limits, never a crash or a hang.
// The fixtures are the importer's (../testdata/onenote, see NOTICE there).

func needBuilt(t *testing.T) {
	t.Helper()
	if !Built() {
		t.Skip("the OneNote reader is not built (scripts/build-onenote.sh)")
	}
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../testdata/onenote/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// run reads input on an engine and closes any result.
func run(t *testing.T, e *engine, mode string, input []byte) error {
	t.Helper()
	res, err := e.read(context.Background(), mode, "Section", bytes.NewReader(input), int64(len(input)))
	if err == nil {
		res.Close()
	}
	return err
}

func TestReadsASection(t *testing.T) {
	needBuilt(t)
	b := fixture(t, "OneWithFileData.one")
	res, err := Read(context.Background(), ModeSection, "OneWithFileData", bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	nb := res.Notebook
	if len(nb.Sections) != 1 || len(nb.Sections[0].Pages) != 1 || nb.Blobs != 1 {
		t.Fatalf("%+v", nb)
	}
	blob, err := res.Blob(0)
	if err != nil || len(blob) == 0 {
		t.Fatalf("blob: %d bytes, %v", len(blob), err)
	}
	if _, err := res.Blob(1); err == nil {
		t.Error("a blob past the end was read")
	}
}

func TestRefusalsAreWorded(t *testing.T) {
	needBuilt(t)
	cases := []struct {
		mode, file string
		input      []byte
		code       string
	}{
		{ModeSection, "Encryption.one", nil, "encrypted"},
		{ModeSection, "", []byte("not a OneNote file at all, just some text"), "damaged"},
		{ModeSection, "", nil, "damaged"},
		{ModePackage, "", []byte("MSCF but not a cabinet"), "package"},
		{ModePackage, "OneWithFileData.one", nil, "package"},
		{ModeFolder, "", []byte{9, 0, 0, 0, 'x'}, "package"},
		{ModeFolder, "", []byte{}, "empty"},
	}
	for _, c := range cases {
		in := c.input
		if c.file != "" {
			in = fixture(t, c.file)
		}
		err := run(t, shared, c.mode, in)
		var e *Error
		if !errors.As(err, &e) || e.Code != c.code || e.Message == "" {
			t.Errorf("%s %s: %v (%#v), want %s", c.mode, c.file, err, e, c.code)
		}
	}
}

// Every cut of a section and a package ends cleanly.
func TestTruncatedInput(t *testing.T) {
	needBuilt(t)
	for _, f := range []struct{ mode, name string }{{ModeSection, "OneWithFileData.one"}, {ModeSection, "AlternativePackaging.one"}, {ModePackage, "joplin-test.onepkg"}} {
		b := fixture(t, f.name)
		for _, n := range []int{0, 1, 16, 100, 512, 1024, len(b) / 3, len(b) / 2, len(b) - 100, len(b) - 1} {
			err := run(t, shared, f.mode, b[:n])
			var e *Error
			if err != nil && !errors.As(err, &e) {
				t.Errorf("%s cut at %d: %v", f.name, n, err)
			}
		}
	}
}

// Random damage (bytes changed, runs zeroed, lengths flipped) ends in an
// error or a result, never a crash; the seed is fixed so a failure can be
// replayed.
func TestFuzzedInput(t *testing.T) {
	needBuilt(t)
	rng := rand.New(rand.NewPCG(1, 2))
	start := time.Now()
	runs := 0
	for _, f := range []struct{ mode, name string }{{ModeSection, "OneWithFileData.one"}, {ModeSection, "tagged-lines.one"}, {ModeSection, "AlternativePackaging.one"}, {ModePackage, "joplin-test.onepkg"}} {
		orig := fixture(t, f.name)
		for i := 0; i < 60; i++ {
			b := bytes.Clone(orig)
			switch i % 3 {
			case 0:
				for k := 0; k < 1+rng.IntN(20); k++ {
					b[rng.IntN(len(b))] = byte(rng.IntN(256))
				}
			case 1:
				at := rng.IntN(len(b))
				for k := at; k < min(len(b), at+rng.IntN(256)); k++ {
					b[k] = 0
				}
			case 2:
				// Lengths and offsets read as huge numbers.
				at := rng.IntN(len(b) - 4)
				copy(b[at:], []byte{0xff, 0xff, 0xff, 0x7f})
			}
			err := run(t, shared, f.mode, b)
			var e *Error
			if err != nil && !errors.As(err, &e) && !errors.Is(err, ErrTimeout) {
				t.Errorf("%s run %d: %v", f.name, i, err)
			}
			runs++
		}
	}
	t.Logf("%d damaged files in %s", runs, time.Since(start))
}

// The caps hold: too little memory, too little time and too little room
// for the output each end the run with a clean error.
func TestLimitsHold(t *testing.T) {
	needBuilt(t)
	pkg := fixture(t, "notebook.onepkg")

	small := newEngine(limits{memory: 2 << 20, timeout: time.Minute, output: MaxOutput})
	var e *Error
	if err := run(t, small, ModePackage, pkg); !errors.As(err, &e) || e.Code != "damaged" {
		t.Errorf("2 MiB of memory: %v", err)
	}

	slow := newEngine(limits{memory: 1 << 30, timeout: time.Millisecond, output: MaxOutput})
	if err := run(t, slow, ModePackage, pkg); !errors.Is(err, ErrTimeout) {
		t.Errorf("1 ms: %v", err)
	}

	tight := newEngine(limits{memory: 1 << 30, timeout: time.Minute, output: 4096})
	if err := run(t, tight, ModePackage, pkg); !errors.Is(err, ErrOutputTooLarge) {
		t.Errorf("4 KiB of output: %v", err)
	}

	// Input past MaxInput is refused before the program runs; input
	// that is not the size announced, by the program.
	if _, err := shared.read(context.Background(), ModeSection, "x", bytes.NewReader(nil), MaxInput+1); !errors.As(err, &e) || e.Code != "too_large" {
		t.Errorf("past MaxInput: %v", err)
	}
	one := fixture(t, "OneWithFileData.one")
	if _, err := shared.read(context.Background(), ModeSection, "x", bytes.NewReader(one), int64(len(one))+10); !errors.As(err, &e) || e.Code != "damaged" {
		t.Errorf("shorter than announced: %v", err)
	}
}

// A cabinet that declares more than the program will unpack is refused
// before anything is decompressed (a decompression bomb).
func TestPackageBombRefused(t *testing.T) {
	needBuilt(t)
	b := fixture(t, "notebook.onepkg")
	// CFHEADER is 36 bytes; then one CFFOLDER (8 bytes); then the CFFILE
	// entries, each starting with its uncompressed size (u32).
	b = bytes.Clone(b)
	off := int(uint32(b[16]) | uint32(b[17])<<8 | uint32(b[18])<<16 | uint32(b[19])<<24) // coffFiles
	copy(b[off:], []byte{0xff, 0xff, 0xff, 0x7f})
	var e *Error
	if err := run(t, shared, ModePackage, b); !errors.As(err, &e) || (e.Code != "too_large" && e.Code != "package") {
		t.Errorf("bomb: %v", err)
	}
}

// Go's own fuzzing (go test -fuzz FuzzSection) starts from the fixtures;
// a plain test run tries the seeds.
func FuzzSection(f *testing.F) {
	if !Built() {
		f.Skip("the OneNote reader is not built (scripts/build-onenote.sh)")
	}
	for _, n := range []string{"OneWithFileData.one", "AlternativePackaging.one"} {
		b, err := os.ReadFile("../testdata/onenote/" + n)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		res, err := shared.read(context.Background(), ModeSection, "Section", bytes.NewReader(b), int64(len(b)))
		if err == nil {
			res.Close()
			return
		}
		var e *Error
		if !errors.As(err, &e) && !errors.Is(err, ErrTimeout) {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
