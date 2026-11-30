package ocrengine

import "fmt"

// Choosing the model (Maintainer, 2026-11-28: tiny "as a fast fallback when
// the server is busy"). Small reads unless the machine is loaded; then
// tiny, which takes half the memory and half the time for a few more
// character errors (4.7 % against 4.1 % on the evaluation). The page
// records which model read it, so pages read by tiny can be read again
// by small when there is room (the index's re-reading, ocr.go).

// Pressure is what the choice reads: this container's memory against
// its limit and its processor time against its quota, both percent
// (jobs.ProcLoad.Pressure; Maintainer, 2026-11-28: "when the jobs
// container's load or memory is high").
type Pressure interface {
	Pressure() (memory, cpu float64)
}

// Thresholds are when tiny reads: memory or processors at or above
// these (config OCR_TINY_MEMORY_PERCENT, OCR_TINY_CPU_PERCENT). Zero
// values never choose tiny.
type Thresholds struct {
	MemoryPercent, CPUPercent int
}

// Choose is the model to read with now, and why ("" for small as usual,
// "memory 72 %" when tiny).
func (e *Engine) Choose() (Model, string) {
	if e == nil || e.cfg.Load == nil {
		return Small, ""
	}
	mem, cpu := e.cfg.Load.Pressure()
	t := e.cfg.Tiny
	switch {
	case t.MemoryPercent > 0 && mem >= float64(t.MemoryPercent):
		return Tiny, fmt.Sprintf("memory %.0f %%", mem)
	case t.CPUPercent > 0 && cpu >= float64(t.CPUPercent):
		return Tiny, fmt.Sprintf("processors %.0f %%", cpu)
	}
	return Small, ""
}
