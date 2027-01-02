package confined

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"hearth/internal/confined/jailtest"
)

// script makes a small shell program to stand in for an engine.
func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "engine")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func runner(t *testing.T, cfg Config) *Runner {
	t.Helper()
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	cfg.WorkDir = t.TempDir()
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func dir(t *testing.T, r *Runner) *Dir {
	t.Helper()
	d, err := r.NewDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestNewRefusesWhatIsNotAProgram(t *testing.T) {
	if _, err := New(Config{Path: t.TempDir(), Timeout: time.Second}); err == nil {
		t.Fatal("a folder was accepted")
	}
	if _, err := New(Config{Path: filepath.Join(t.TempDir(), "none"), Timeout: time.Second}); err == nil {
		t.Fatal("a missing file was accepted")
	}
	if _, err := New(Config{Path: script(t, "true")}); err == nil {
		t.Fatal("no timeout was accepted")
	}
}

func TestNamesStayInside(t *testing.T) {
	d := dir(t, runner(t, Config{Path: script(t, "true")}))
	for _, bad := range []string{"../x", "a/b", "", ".", ".."} {
		if err := d.PutBytes(bad, []byte("x")); err == nil {
			t.Errorf("Put(%q) accepted", bad)
		}
	}
	if err := d.Put("big", strings.NewReader("12345"), 4); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	if err := d.Put("ok", strings.NewReader("1234"), 4); err != nil {
		t.Errorf("at the limit: %v", err)
	}
}

func TestRunSeesOnlyItsFolderAndNoSecrets(t *testing.T) {
	t.Setenv("HEARTH_SECRET_FOR_TEST", "s3cret")
	// The program echoes its input, lists its environment and writes a
	// file in its folder.
	r := runner(t, Config{Path: script(t, `cat; env; echo made > out.txt`), Env: []string{"ENGINE_SETTING=1"}})
	d := dir(t, r)
	res, err := r.Run(context.Background(), d, nil, []byte("job\n"), 1<<20)
	if err != nil || res.Exit != nil {
		t.Fatalf("run: %v %+v", err, res)
	}
	out := string(res.Stdout)
	if !strings.HasPrefix(out, "job\n") || strings.Contains(out, "s3cret") || !strings.Contains(out, "ENGINE_SETTING=1") || !strings.Contains(out, "HOME="+d.Root()) || !strings.Contains(out, "TMPDIR="+d.Root()+"\n") {
		t.Fatalf("stdout = %q", out)
	}
	if got, err := d.ReadFile("out.txt"); err != nil || string(got) != "made\n" {
		t.Fatalf("out.txt = %q %v", got, err)
	}
	if names, _ := d.List("out"); len(names) != 1 {
		t.Fatalf("list = %v", names)
	}
}

// What a program leaves is read only when it is a plain file of its own.
func TestReadsOnlyPlainFiles(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("not the job's"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := dir(t, runner(t, Config{Path: script(t, "true")}))
	if err := os.Symlink(outside, filepath.Join(d.Root(), "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(d.Root(), "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d.Root(), "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link", "pipe", "folder"} {
		if f, err := d.Open(name); err == nil {
			_ = f.Close()
			t.Errorf("Open(%q) accepted", name)
		}
		if _, err := d.ReadFile(name); err == nil {
			t.Errorf("ReadFile(%q) accepted", name)
		}
	}
	if _, err := d.Open("none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

func TestTimeoutAndStdoutLimit(t *testing.T) {
	r := runner(t, Config{Path: script(t, `sleep 5`), Timeout: 200 * time.Millisecond})
	start := time.Now()
	if _, err := r.Run(context.Background(), dir(t, r), nil, nil, 10); !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("the process was not stopped")
	}
	r = runner(t, Config{Path: script(t, `head -c 100000 /dev/zero`)})
	res, err := r.Run(context.Background(), dir(t, r), nil, nil, 10)
	if err != nil || len(res.Stdout) != 10 {
		t.Fatalf("limit: %v %d", err, len(res.Stdout))
	}
}

func TestMemoryLimitStopsTheProgram(t *testing.T) {
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk")
	}
	// awk building a 200 MB string: allowed without a limit, refused
	// under 64 MB of memory. The shell starts awk at once, so the limit
	// must hold before the shell's first instruction (prlimit after Start
	// sometimes landed after awk had started, unlimited).
	body := `awk 'BEGIN { s = sprintf("%200000000s", ""); print length(s) }'`
	free := runner(t, Config{Path: script(t, body)})
	res, err := free.Run(context.Background(), dir(t, free), nil, nil, 1<<10)
	if err != nil || !strings.Contains(string(res.Stdout), "200000000") {
		t.Fatalf("without a limit: %v %+v", err, res)
	}
	capped := runner(t, Config{Path: script(t, body), MemoryMB: 64, Limiter: jailtest.Program(t)})
	res, err = capped.Run(context.Background(), dir(t, capped), nil, nil, 1<<10)
	if err != nil || res.Exit == nil || strings.Contains(string(res.Stdout), "200000000") {
		t.Fatalf("under 64 MB the program still ran: %v %+v", err, res)
	}
}

// The memory limit is in force before the program's first instruction:
// a program whose own data is 256 MB is not even loaded under 64 MB, by
// the runner with no jail (the limits-only line) and with one. A limit
// applied after the program started (prlimit after Start) let it run.
// Without a limit it runs, so the refusal is the limit's.
func TestMemoryLimitHoldsFromTheFirstInstruction(t *testing.T) {
	prog := buildStatic(t, "./testdata/bigdata")
	jail := jailtest.Program(t)
	free := runner(t, Config{Path: prog})
	res, err := free.Run(context.Background(), dir(t, free), nil, nil, 1<<10)
	if err != nil || !strings.Contains(string(res.Stdout), "ran") {
		t.Fatalf("without a limit: %v %+v", err, res)
	}
	for name, cfg := range map[string]Config{
		"limits only": {Path: prog, MemoryMB: 64, Limiter: jail},
		"jailed":      {Path: prog, MemoryMB: 64, Jail: &Jail{Program: jail}},
	} {
		r := runner(t, cfg)
		res, err := r.Run(context.Background(), dir(t, r), nil, nil, 1<<10)
		if err != nil || res.Exit == nil || strings.Contains(string(res.Stdout), "ran") {
			t.Errorf("%s: the program started under 64 MB: %v %+v", name, err, res)
		}
	}
}

// A limit without the program that sets it is refused at New, naming the
// program, never run without the limit.
func TestLimitsNeedTheLimiter(t *testing.T) {
	for _, cfg := range []Config{{MemoryMB: 64}, {FileMB: 8}, {MemoryMB: 64, Limiter: filepath.Join(t.TempDir(), "hearth-jail")}} {
		cfg.Path, cfg.Timeout = script(t, "true"), time.Second
		if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), "hearth-jail") {
			t.Errorf("%+v: %v", cfg, err)
		}
	}
}

// The limits-only line confines nothing, so it may not name folders: a
// caller mixing the two lines would think a program confined that is not.
func TestLimitsLineRefusesFolders(t *testing.T) {
	for _, argv := range [][]string{
		{"limits", "root=/tmp", "exec=/bin/true", "--"},
		{"limits", "read=/etc", "exec=/bin/true", "--"},
		{"limits", "data=64", "--"},
		{"data=64", "exec=/bin/true", "--"},
	} {
		if _, err := parseJailLine(argv); err == nil {
			t.Errorf("%q accepted", argv)
		}
	}
	l, err := parseJailLine(limitsArgs(limits{memMB: 64, fileMB: 8}, "/bin/true", []string{"a"})[1:])
	if err != nil || !l.limitsOnly || l.memMB != 64 || l.fileMB != 8 || l.prog != "/bin/true" || len(l.args) != 1 {
		t.Fatalf("limitsArgs' own line: %+v %v", l, err)
	}
}

func TestBusyWhenEveryWorkerIsTaken(t *testing.T) {
	r := runner(t, Config{Path: script(t, `sleep 1`), Workers: 1})
	go func() { _, _ = r.Run(context.Background(), dir(t, r), nil, nil, 10) }()
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := r.Run(ctx, dir(t, r), nil, nil, 10); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
}

// An Idle runner's program runs at the idle priority from its first
// instruction (5 is SCHED_IDLE), with the limits-only line and with a
// jail. Without Idle the same program is at the normal policy, so the
// difference is the setting's.
func TestIdleRunsAtTheIdlePriority(t *testing.T) {
	prog := buildStatic(t, "./testdata/sched")
	jail := jailtest.Program(t)
	// The normal case keeps the test's own niceness (loadwait runs the
	// suite niced).
	prio, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	normal := fmt.Sprintf("policy=0 nice=%d", 20-prio)
	for _, c := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"normal", Config{Path: prog, Limiter: jail, MemoryMB: 256}, normal},
		{"idle", Config{Path: prog, Limiter: jail, Idle: true}, "policy=5 nice=19"},
		{"idle jailed", Config{Path: prog, Idle: true, Jail: &Jail{Program: jail}}, "policy=5 nice=19"},
	} {
		r := runner(t, c.cfg)
		res, err := r.Run(context.Background(), dir(t, r), nil, nil, 1<<10)
		if err != nil || strings.TrimSpace(string(res.Stdout)) != c.want {
			t.Errorf("%s: got %q (%v, %+v), want %q", c.name, res.Stdout, err, res, c.want)
		}
	}
}

// A crash writes no core file: it would hold the document being worked on.
func TestNoCoreFile(t *testing.T) {
	r := runner(t, Config{Path: script(t, "ulimit -c; ulimit -Hc"), MemoryMB: 256, Limiter: jailtest.Program(t)})
	res, err := r.Run(context.Background(), dir(t, r), nil, nil, 1<<10)
	if err != nil || strings.Join(strings.Fields(string(res.Stdout)), " ") != "0 0" {
		t.Fatalf("%v %+v", err, res)
	}
}
