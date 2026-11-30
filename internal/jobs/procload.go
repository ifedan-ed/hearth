package jobs

import (
	"context"
	"fmt"
	"sync"
	"time"

	"hearth/internal/procfs"
)

// ProcLoad is the machine's load read from Linux's /proc (internal/procfs): memory in use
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
		root = procfs.Proc
	}
	mem, err1 := procfs.ReadMemory(root)
	idle, total, err2 := procfs.ReadCPUTimes(root)
	cg := p.Cgroup
	if cg == "" {
		cg = procfs.Cgroup
	}
	g := procfs.ReadGroup(cg)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cgCPU = -1
	if g.Cores > 0 && p.lastCgUsec != 0 && g.CPUMicros >= p.lastCgUsec && now.After(p.lastAt) {
		wall := float64(now.Sub(p.lastAt).Microseconds())
		p.cgCPU = 100 * float64(g.CPUMicros-p.lastCgUsec) / (wall * g.Cores)
	}
	p.lastCgUsec, p.lastAt = g.CPUMicros, now
	if err1 != nil || err2 != nil {
		p.err = fmt.Errorf("jobs: load unreadable: %v %v", err1, err2)
		return
	}
	p.err = nil
	p.mem = 100 * float64(mem.Used()) / float64(mem.Total)
	// The cgroup's use of its own limit; 0 without one (no cgroup v2:
	// the server's own figure still holds the backlog).
	p.cgMem = 0
	if g.MemoryMax > 0 {
		p.cgMem = 100 * float64(g.MemoryUsed()) / float64(g.MemoryMax)
	}
	if p.lastTotal != 0 && total > p.lastTotal {
		p.cpu = 100 * (1 - float64(idle-p.lastIdle)/float64(total-p.lastTotal))
	}
	p.lastIdle, p.lastTotal = idle, total
}
