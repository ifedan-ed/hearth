package procfs

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The machine's files as a container sees them, read as the kernel
// writes them.
func TestMachine(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "meminfo", "MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    300 kB\nSwapTotal:       400 kB\nSwapFree:        100 kB\n")
	write(t, dir, "stat", "cpu  100 0 100 800 50 0 0 0 0 0\ncpu0 1 1 1 1\n")
	write(t, dir, "loadavg", "33.69 37.85 27.94 35/20961 1344052\n")
	write(t, dir, "net/dev", `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 999 1 0 0 0 0 0 0 999 1 0 0 0 0 0 0
  eth0: 1000 10 0 0 0 0 0 0 200 2 0 0 0 0 0 0
  eth1:   24 1 0 0 0 0 0 0 6 1 0 0 0 0 0 0
`)
	m, err := ReadMemory(dir)
	if err != nil || m != (Memory{Total: 1000 << 10, Available: 300 << 10, SwapTotal: 400 << 10, SwapFree: 100 << 10}) || m.Used() != 700<<10 {
		t.Fatalf("memory %+v %v", m, err)
	}
	idle, total, err := ReadCPUTimes(dir)
	if err != nil || idle != 850 || total != 1050 {
		t.Fatalf("cpu %d of %d, %v", idle, total, err)
	}
	l, err := ReadLoad(dir)
	if err != nil || l != [3]float64{33.69, 37.85, 27.94} {
		t.Fatalf("load %v %v", l, err)
	}
	n, err := ReadNetwork(dir)
	if err != nil || n != (Network{Received: 1024, Sent: 206}) {
		t.Fatalf("network %+v %v (the loopback must be left out)", n, err)
	}
	if _, err := ReadMemory(t.TempDir()); err == nil {
		t.Fatal("no meminfo read as figures")
	}
	write(t, dir, "meminfo", "MemFree: 1 kB\n")
	if _, err := ReadMemory(dir); err == nil {
		t.Fatal("a meminfo with no total read as figures")
	}
}

// A container's cgroup: its use less the cache, its limits; without a
// limit or outside a container, zeros.
func TestGroup(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "memory.max", "4294967296\n")
	write(t, dir, "memory.current", "1000\n")
	write(t, dir, "memory.stat", "anon 600\ninactive_file 300\nactive_file 100\n")
	write(t, dir, "memory.swap.current", "70\n")
	write(t, dir, "cpu.stat", "usage_usec 42638103\nuser_usec 24007736\n")
	write(t, dir, "cpu.max", "200000 100000\n")
	g := ReadGroup(dir)
	want := Group{MemoryCurrent: 1000, MemoryMax: 4 << 30, FileCache: 300, Swap: 70, CPUMicros: 42638103, Cores: 2}
	if g != want || g.MemoryUsed() != 700 {
		t.Fatalf("group %+v", g)
	}
	write(t, dir, "memory.max", "max\n")
	write(t, dir, "cpu.max", "max 100000\n")
	if g := ReadGroup(dir); g.MemoryMax != 0 || g.Cores != 0 {
		t.Fatalf("no limits read as %+v", g)
	}
	if g := ReadGroup(filepath.Join(dir, "none")); g != (Group{}) {
		t.Fatalf("no cgroup read as %+v", g)
	}
	// A cache larger than the use (counted at different instants) is
	// never a negative use.
	if (Group{MemoryCurrent: 5, FileCache: 9}).MemoryUsed() != 0 {
		t.Fatal("negative use")
	}
}

// Outside a container the process's own figure stands in for the cgroup's.
func TestResident(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "self"), "status", "Name:\thearth\nVmRSS:\t  146000 kB\nThreads:\t9\n")
	if n := ReadResident(dir); n != 146000<<10 {
		t.Fatalf("resident %d", n)
	}
}

func TestDisk(t *testing.T) {
	total, free, err := ReadDisk(t.TempDir())
	if err != nil || total == 0 || free > total {
		t.Fatalf("disk %d free of %d, %v", free, total, err)
	}
}
