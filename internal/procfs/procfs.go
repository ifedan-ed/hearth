// Package procfs reads the few Linux figures Hearth watches itself by:
// the machine's memory, processor times and load from /proc, this
// container's own memory and processor time from its cgroup (v2), and
// the bytes its network interfaces moved. Every reader is a plain file
// read and a parse, with no shell command and no allocation worth
// noting, so the jobs' load watch (internal/jobs ProcLoad) and
// Administration, System (internal/sysinfo) can read them every few
// seconds.
//
// A container sees the host's /proc/meminfo, /proc/stat and
// /proc/loadavg (the machine Hearth shares with everything else) and its
// own /proc/net/dev and /sys/fs/cgroup (Hearth's share of it). Each
// reader takes its folder so tests point it at made-up files.
package procfs

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Proc is where /proc is mounted.
const Proc = "/proc"

// Cgroup is the folder a process in a container sees as its own cgroup.
const Cgroup = "/sys/fs/cgroup"

// Memory is the machine's memory and swap, in bytes (/proc/meminfo).
type Memory struct {
	Total, Available    uint64
	SwapTotal, SwapFree uint64
}

// Used is the memory in use as free and loadwait count it: the total less
// what is available (the page cache the kernel can drop is available).
func (m Memory) Used() uint64 { return m.Total - min(m.Available, m.Total) }

// ReadMemory reads root/meminfo.
func ReadMemory(root string) (Memory, error) {
	data, err := os.ReadFile(root + "/meminfo")
	if err != nil {
		return Memory{}, err
	}
	var m Memory
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		v *= 1024 // the file says kB, and means KiB
		switch f[0] {
		case "MemTotal:":
			m.Total = v
		case "MemAvailable:":
			m.Available = v
		case "SwapTotal:":
			m.SwapTotal = v
		case "SwapFree:":
			m.SwapFree = v
		}
	}
	if m.Total == 0 {
		return m, fmt.Errorf("%s/meminfo: no MemTotal", root)
	}
	return m, nil
}

// ReadCPUTimes reads the first line of root/stat: the machine's idle
// time (idle and iowait) and the total of every field, in ticks since
// boot. Two readings make a share of processor time.
func ReadCPUTimes(root string) (idle, total uint64, err error) {
	f, err := os.Open(root + "/stat")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		return 0, 0, err
	}
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, fmt.Errorf("%s/stat: unexpected first line", root)
	}
	for i, s := range fields[1:] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, 0, err
		}
		total += v
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	return idle, total, nil
}

// ReadLoad reads root/loadavg: the machine's load over 1, 5 and 15
// minutes.
func ReadLoad(root string) ([3]float64, error) {
	var l [3]float64
	raw, err := os.ReadFile(root + "/loadavg")
	if err != nil {
		return l, err
	}
	f := strings.Fields(string(raw))
	if len(f) < 3 {
		return l, fmt.Errorf("%s/loadavg: unexpected line", root)
	}
	for i := range l {
		if l[i], err = strconv.ParseFloat(f[i], 64); err != nil {
			return l, err
		}
	}
	return l, nil
}

// Network is the bytes received and sent through every interface but
// the loopback, since each came up (root/net/dev: in a container, the
// container's own).
type Network struct{ Received, Sent uint64 }

// ReadNetwork reads root/net/dev.
func ReadNetwork(root string) (Network, error) {
	data, err := os.ReadFile(root + "/net/dev")
	if err != nil {
		return Network{}, err
	}
	var n Network
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(name) == "lo" {
			continue // the two header lines have no colon
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 == nil && err2 == nil {
			n.Received += rx
			n.Sent += tx
		}
	}
	return n, nil
}

// Group is a cgroup's own figures. A figure the cgroup does not have
// (no limit, no cgroup v2, a file missing) is 0.
type Group struct {
	// MemoryCurrent is memory.current; MemoryMax memory.max (0: no
	// limit); FileCache memory.stat's inactive_file, the cache the
	// kernel drops first; Swap memory.swap.current.
	MemoryCurrent, MemoryMax, FileCache, Swap uint64
	// CPUMicros is cpu.stat's usage_usec, processor time so far.
	CPUMicros uint64
	// Cores is cpu.max's quota in processors (0: no quota).
	Cores float64
}

// MemoryUsed is the memory in use less the file cache the kernel can
// drop, as docker stats counts it.
func (g Group) MemoryUsed() uint64 {
	return g.MemoryCurrent - min(g.FileCache, g.MemoryCurrent)
}

// ReadResident is the memory the process itself holds (VmRSS), for a
// server run outside a container, whose cgroup has no figure.
func ReadResident(proc string) uint64 { return field(proc+"/self/status", "VmRSS:") * 1024 }

// ReadGroup reads the cgroup v2 folder dir. It never fails: outside a
// container, or on cgroup v1, the figures are simply 0.
func ReadGroup(dir string) Group {
	var g Group
	g.MemoryMax = number(dir + "/memory.max") // "max" parses as 0: no limit
	g.MemoryCurrent = number(dir + "/memory.current")
	g.Swap = number(dir + "/memory.swap.current")
	g.FileCache = field(dir+"/memory.stat", "inactive_file ")
	g.CPUMicros = field(dir+"/cpu.stat", "usage_usec ")
	if raw, err := os.ReadFile(dir + "/cpu.max"); err == nil {
		if f := strings.Fields(string(raw)); len(f) == 2 && f[0] != "max" {
			quota, err1 := strconv.ParseFloat(f[0], 64)
			period, err2 := strconv.ParseFloat(f[1], 64)
			if err1 == nil && err2 == nil && period > 0 {
				g.Cores = quota / period
			}
		}
	}
	return g
}

// number is a file holding one number, or 0.
func number(path string) uint64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	return v
}

// field is the number after prefix on one of a file's lines, or 0.
func field(path, prefix string) uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), prefix); ok {
			n, _ := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(v, " kB")), 10, 64)
			return n
		}
	}
	return 0
}
