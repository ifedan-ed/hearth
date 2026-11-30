// What the speed-budget specs share (copilot-speed.spec.ts and
// notes-speed.spec.ts): medians and percentiles, and the calibration that
// lets a wall-clock budget hold on a busy machine without flaking.
//
// The calibration: a fixed piece of script work is timed in the page
// under test first. On a machine slower than the reference the budgets
// stretch by the same factor, at most 3 times: a loaded CI box passes, a
// real regression still fails. The reference is its median in Chromium
// on Hearth's server at load 55 (2026-11-24; 65.4 ms desktop, 73.1 ms
// phone emulation; the server is never idle), so at that load or lighter
// the budgets apply unstretched.
//
// Budgets that need no calibration (counts of things, and work measured
// as the browser's own CPU time, which load does not stretch) are in
// cpu.ts.
import type { Page } from '@playwright/test'

export const REFERENCE_MS = 65
export const MAX_STRETCH = 3

const sorted = (xs: number[]) => [...xs].sort((a, b) => a - b)
export const median = (xs: number[]) => sorted(xs)[Math.floor(xs.length / 2)]
export const p90 = (xs: number[]) => sorted(xs)[Math.floor(xs.length * 0.9)]
export const p95 = (xs: number[]) => sorted(xs)[Math.min(xs.length - 1, Math.floor(xs.length * 0.95))]
export const fmt = (xs: number[]) => `median ${Math.round(median(xs))} ms, p90 ${Math.round(p90(xs))} ms over ${xs.length}`

// calibrate times a fixed piece of work in the page (sorting and
// serialising objects, as a screen's code does) and gives the factor
// the budgets stretch by on this machine now.
export async function calibrate(page: Page) {
  const runs = await page.evaluate(() => {
    const out: number[] = []
    for (let r = 0; r < 7; r++) {
      const t0 = performance.now()
      const xs = Array.from({ length: 40000 }, (_, i) => ({ id: i, name: `item ${(i * 7919) % 40000}`, v: Math.sin(i) }))
      xs.sort((a, b) => a.name.localeCompare(b.name))
      JSON.parse(JSON.stringify(xs))
      out.push(performance.now() - t0)
    }
    return out
  })
  const m = median(runs)
  return { ms: m, factor: Math.min(MAX_STRETCH, Math.max(1, m / REFERENCE_MS)) }
}
