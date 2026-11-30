package jobs

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProcLoad is the machine's load read from Linux's /proc: memory in use
// (MemTotal less MemAvailable, the figure free and loadwait use) and the
// share of processor time not idle over the last few seconds. A container
// sees the host's /proc/meminfo and /proc/stat, which is the point: the
// limit is the server's, shared with everything else on it, not the
// container's.
type ProcLoad struct {
	// MemoryPercent and CPUPercent are the limits: at or above either,
	// the backlog waits (JOBS_PAUSE_MEMORY_PERCENT, JOBS_PAUSE_CPU_PERCENT).
	MemoryPercent, CPUPercent int
	// Root is where /proc is ("" is "/proc"); tests point it elsewhere.
	Root string
	// Cgroup is this process's cgroup v2 folder ("" is "/sys/fs/cgroup",
	// what a container sees as its own). When it has a memory limit
	// (memory.max), the backlog also waits at MemoryPercent of that
	// limit: a jobs container capped below the server's memory
	// (HEARTH_ROLE=jobs) is otherwise killed by its own cap long before
	// the server looks busy. Its use is memory.current less the file
	// cache the kernel can drop (inactive_file), as docker stats counts.
	Cgroup string

	mu                  sync.Mutex
	mem, cpu            float64 // last readings, percent
	cgMem               float64 // the cgroup's use of its limit, percent (0: no limit)
	cgCPU               float64 // the cgroup's use of its processors' quota, percent (-1: no quota)
	lastIdle, lastTotal uint64
	lastCgUsec          uint64    // the cgroup's processor time at the last sample
	lastAt              time.Time // when the last sample was taken
	err                 error
}

// Busy reports whether either limit is reached, and which.
func (p *ProcLoad) Busy() (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		// Unreadable: say so rather than pause for ever or run blind.
		return false, ""
	}
	switch {
	case p.mem >= float64(p.MemoryPercent):
		return true, fmt.Sprintf("memory %.0f %%", p.mem)
	case p.cgMem >= float64(p.MemoryPercent):
		return true, fmt.Sprintf("container memory %.0f %% of its limit", p.cgMem)
	case p.cpu >= float64(p.CPUPercent):
		return true, fmt.Sprintf("processors %.0f %%", p.cpu)
	}
	return false, ""
}

// Readings are the last memory and processor figures, percent.
func (p *ProcLoad) Readings() (memory, cpu float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mem, p.cpu
}

// Pressure is how loaded this container is (internal/ocrengine chooses
// its model by it; Maintainer, 2026-11-28: tiny "when the jobs container's
// load or memory is high"): its memory as a share of its own limit and
// its processor time as a share of its processor quota, percent. Without
// a limit or a quota (a process outside a container), the server's own
// figure stands in for that one.
func (p *ProcLoad) Pressure() (memory, cpu float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	memory, cpu = p.cgMem, p.cgCPU
	if memory == 0 {
		memory = p.mem
	}
	if cpu < 0 {
		cpu = p.cpu
	}
	return memory, cpu
}

// Watch samples every period until ctx ends. The processor figure is the
// average since the previous sample, so it reflects the machine, not one
// instant.
func (p *ProcLoad) Watch(ctx context.Context, period time.Duration) {
	p.Sample()
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.Sample()
		}
	}
}

// Sample reads /proc once.
func (p *ProcLoad) Sample() {
	root := p.Root
	if root == "" {
		root = "/proc"
	}
	mem, err1 := memoryPercent(root + "/meminfo")
	idle, total, err2 := cpuTimes(root + "/stat")
	cg := p.Cgroup
	if cg == "" {
		cg = "/sys/fs/cgroup"
	}
	cgMem := cgroupMemoryPercent(cg)
	cgUsec, cores := cgroupCPU(cg)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cgCPU = -1
	if cores > 0 && p.lastCgUsec != 0 && cgUsec >= p.lastCgUsec && now.After(p.lastAt) {
		wall := float64(now.Sub(p.lastAt).Microseconds())
		p.cgCPU = 100 * float64(cgUsec-p.lastCgUsec) / (wall * cores)
	}
	p.lastCgUsec, p.lastAt = cgUsec, now
	if err1 != nil || err2 != nil {
		p.err = fmt.Errorf("jobs: load unreadable: %v %v", err1, err2)
		return
	}
	p.err = nil
	p.mem, p.cgMem = mem, cgMem
	if p.lastTotal != 0 && total > p.lastTotal {
		p.cpu = 100 * (1 - float64(idle-p.lastIdle)/float64(total-p.lastTotal))
	}
	p.lastIdle, p.lastTotal = idle, total
}

func memoryPercent(path string) (float64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var total, avail float64
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseFloat(f[1], 64)
		switch f[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			avail = v
		}
	}
	if total == 0 {
		return 0, fmt.Errorf("%s: no MemTotal", path)
	}
	return 100 * (total - avail) / total, nil
}

// cgroupMemoryPercent is the cgroup's memory in use as a share of its
// limit; 0 when it has none or it cannot be read (no cgroup v2: the
// server's own figure still holds the backlog).
func cgroupMemoryPercent(dir string) float64 {
	raw, err := os.ReadFile(dir + "/memory.max")
	if err != nil {
		return 0
	}
	limit, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil || limit <= 0 { // "max": no limit
		return 0
	}
	raw, err = os.ReadFile(dir + "/memory.current")
	if err != nil {
		return 0
	}
	used, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil {
		return 0
	}
	if stat, err := os.ReadFile(dir + "/memory.stat"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(stat))
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "inactive_file "); ok {
				n, _ := strconv.ParseFloat(v, 64)
				used = max(0, used-n)
			}
		}
	}
	return 100 * used / limit
}

// cgroupCPU is the cgroup's processor time so far (cpu.stat's
// usage_usec) and its quota in processors (cpu.max; 0 when it has none or
// it cannot be read).
func cgroupCPU(dir string) (usec uint64, cores float64) {
	if stat, err := os.ReadFile(dir + "/cpu.stat"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(stat))
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "usage_usec "); ok {
				usec, _ = strconv.ParseUint(v, 10, 64)
			}
		}
	}
	raw, err := os.ReadFile(dir + "/cpu.max")
	if err != nil {
		return usec, 0
	}
	f := strings.Fields(string(raw))
	if len(f) != 2 || f[0] == "max" {
		return usec, 0
	}
	quota, err1 := strconv.ParseFloat(f[0], 64)
	period, err2 := strconv.ParseFloat(f[1], 64)
	if err1 != nil || err2 != nil || period <= 0 {
		return usec, 0
	}
	return usec, quota / period
}

// cpuTimes reads the first line of /proc/stat: idle (idle + iowait) and
// the total of every field.
func cpuTimes(path string) (idle, total uint64, err error) {
	f, err := os.Open(path)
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
		return 0, 0, fmt.Errorf("%s: unexpected first line", path)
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
