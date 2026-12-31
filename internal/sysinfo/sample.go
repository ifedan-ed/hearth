package sysinfo

import (
	"context"
	"encoding/json"
	"runtime"
	"runtime/metrics"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/procfs"
)

// Process is one Hearth process's latest sample: what it is, what it
// uses, and the machine as it saw it.
type Process struct {
	// Role is web, jobs or all (HEARTH_ROLE); Host the container's name
	// for it (its id), which tells two of one role apart.
	Role    string    `json:"role"`
	Host    string    `json:"host"`
	Release string    `json:"release"`
	Go      string    `json:"go"`
	Started time.Time `json:"started"`
	At      time.Time `json:"at"`
	// CPU is its processor time since the sample before, as a share of
	// its quota (Cores, from the cgroup's cpu.max), or of the machine's
	// processors without one; percent.
	CPU   float64 `json:"cpu"`
	Cores float64 `json:"cores"`
	// Memory is its cgroup's memory in use less the file cache, against
	// MemoryLimit (0: none); Swap its cgroup's swap. Outside a container
	// all three are 0.
	Memory      uint64 `json:"memory"`
	MemoryLimit uint64 `json:"memoryLimit"`
	Swap        uint64 `json:"swap"`
	// GoMemory is what the Go runtime holds from the system (less what
	// it has given back); GoHeap the live heap's objects.
	GoMemory   uint64 `json:"goMemory"`
	GoHeap     uint64 `json:"goHeap"`
	Goroutines int64  `json:"goroutines"`
	// NetIn and NetOut are its network's bytes a second since the sample
	// before (a container's own interfaces).
	NetIn  float64 `json:"netIn"`
	NetOut float64 `json:"netOut"`
	// Serves: it answers people's requests (web or all), so its request
	// figures mean something.
	Serves  bool    `json:"serves"`
	Machine Machine `json:"machine"`
}

// Machine is the server Hearth runs on, as a process read it: /proc in a
// container is the host's.
type Machine struct {
	// Load is the load average over 1, 5 and 15 minutes; Cores the
	// processors the machine has.
	Load  [3]float64 `json:"load"`
	Cores int        `json:"cores"`
	// CPU is the share of processor time not idle since the sample
	// before, percent.
	CPU         float64 `json:"cpu"`
	Memory      uint64  `json:"memory"`
	MemoryTotal uint64  `json:"memoryTotal"`
	Swap        uint64  `json:"swap"`
	SwapTotal   uint64  `json:"swapTotal"`
}

// Point is one minute of a process's last hour, for the page's lines.
type Point struct {
	// T is the minute's end, Unix seconds.
	T int64 `json:"t"`
	// CPU and the network are the minute's averages; Memory and Load
	// (the machine's one-minute load) as they were at its end.
	CPU    float64 `json:"cpu"`
	Memory uint64  `json:"memory"`
	Load   float64 `json:"load"`
	NetIn  float64 `json:"netIn"`
	NetOut float64 `json:"netOut"`
	// Requests and Errors (5xx answers) are the minute's counts.
	Requests uint64 `json:"requests"`
	Errors   uint64 `json:"errors"`
}

// reading is what a sample's rates are worked out from: the counters
// that only grow, at one instant.
type reading struct {
	at          time.Time
	cpuMicros   uint64
	idle, total uint64
	net         procfs.Network
	req, errs   uint64
}

// sampler is one process's sampling: the reading before (for the live
// rates) and the one at the last point (for the minute's).
type sampler struct {
	s            *Service
	last, minute reading
	started      bool
	runtime      []metrics.Sample
}

func newSampler(s *Service) *sampler {
	return &sampler{s: s, runtime: []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/sched/goroutines:goroutines"},
	}}
}

// tick takes one sample and keeps it in Valkey: the sample itself, the
// process in the list, and a point when a minute has passed since the
// last.
func (sm *sampler) tick(ctx context.Context) error {
	p, pt := sm.sample()
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	c, id := sm.s.d.KV, sm.s.id()
	now := p.At.Unix()
	cmds := valkey.Commands{
		c.B().Set().Key(sampleKey + id).Value(string(raw)).Ex(sampleTTL).Build(),
		c.B().Zadd().Key(procsKey).ScoreMember().ScoreMember(float64(now), id).Build(),
		// Processes gone for an hour leave the list (a deploy's old
		// containers).
		c.B().Zremrangebyscore().Key(procsKey).Min("-inf").Max(strconv.FormatInt(now-3600, 10)).Build(),
	}
	if pt != nil {
		rawPt, err := json.Marshal(pt)
		if err != nil {
			return err
		}
		h := historyKey + id
		cmds = append(cmds,
			c.B().Rpush().Key(h).Element(string(rawPt)).Build(),
			c.B().Ltrim().Key(h).Start(-historyLen).Stop(-1).Build(),
			c.B().Expire().Key(h).Seconds(int64(2*time.Hour/time.Second)).Build())
	}
	for _, r := range c.DoMulti(ctx, cmds...) {
		if err := r.Error(); err != nil {
			return err
		}
	}
	return nil
}

// sample reads this process and the machine. The first call has no rates
// (nothing to compare with) and makes no point.
func (sm *sampler) sample() (Process, *Point) {
	d := sm.s.d
	now := reading{at: d.Now()}
	g := procfs.ReadGroup(d.Cgroup)
	now.cpuMicros = g.CPUMicros
	now.idle, now.total, _ = procfs.ReadCPUTimes(d.Proc)
	now.net, _ = procfs.ReadNetwork(d.Proc)
	serves := d.Role != "jobs"
	if serves && d.Requests != nil {
		now.req, now.errs = d.Requests()
	}
	metrics.Read(sm.runtime)
	cores := g.Cores
	if cores == 0 {
		cores = float64(runtime.NumCPU())
	}
	p := Process{Role: d.Role, Host: sm.s.host, Release: d.Release, Go: runtime.Version(), Started: sm.s.started, At: now.at,
		Cores: g.Cores, Memory: g.MemoryUsed(), MemoryLimit: g.MemoryMax, Swap: g.Swap, Serves: serves,
		GoMemory:   sm.runtime[0].Value.Uint64() - sm.runtime[1].Value.Uint64(),
		GoHeap:     sm.runtime[2].Value.Uint64(),
		Goroutines: int64(sm.runtime[3].Value.Uint64())}
	if g.MemoryCurrent == 0 {
		p.Memory = procfs.ReadResident(d.Proc)
	}
	m := &p.Machine
	m.Cores = runtime.NumCPU()
	m.Load, _ = procfs.ReadLoad(d.Proc)
	if mem, err := procfs.ReadMemory(d.Proc); err == nil {
		m.Memory, m.MemoryTotal = mem.Used(), mem.Total
		m.SwapTotal, m.Swap = mem.SwapTotal, mem.SwapTotal-min(mem.SwapFree, mem.SwapTotal)
	}
	if !sm.started {
		sm.started, sm.last, sm.minute = true, now, now
		return p, nil
	}
	r := rates(sm.last, now, cores)
	p.CPU, p.NetIn, p.NetOut, m.CPU = r.cpu, r.in, r.out, r.machine
	sm.last = now
	if now.at.Sub(sm.minute.at) < pointEvery {
		return p, nil
	}
	mr := rates(sm.minute, now, cores)
	pt := &Point{T: now.at.Unix(), CPU: mr.cpu, Memory: p.Memory, Load: m.Load[0], NetIn: mr.in, NetOut: mr.out,
		Requests: grew(sm.minute.req, now.req), Errors: grew(sm.minute.errs, now.errs)}
	sm.minute = now
	return p, pt
}

// rated are the rates between two readings.
type rated struct{ cpu, machine, in, out float64 }

func rates(a, b reading, cores float64) rated {
	var r rated
	secs := b.at.Sub(a.at).Seconds()
	if secs <= 0 {
		return r
	}
	r.cpu = 100 * float64(grew(a.cpuMicros, b.cpuMicros)) / (secs * 1e6 * cores)
	if b.total > a.total {
		r.machine = 100 * (1 - float64(grew(a.idle, b.idle))/float64(b.total-a.total))
	}
	r.in = float64(grew(a.net.Received, b.net.Received)) / secs
	r.out = float64(grew(a.net.Sent, b.net.Sent)) / secs
	return r
}

// grew is how much a counter grew; 0 when it went back (a counter that
// started again: an interface brought up anew).
func grew(a, b uint64) uint64 {
	if b < a {
		return 0
	}
	return b - a
}
