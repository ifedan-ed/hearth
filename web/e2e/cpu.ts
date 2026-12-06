// Measures of what the page did, which a busy machine does not change:
// the renderer's main-thread CPU time from a Chromium trace, counts of
// layouts and style recalculations, and React commits. Load stretches the
// clock (the main thread waits for a core), not the work done, so these
// figures give the same verdict at load 5 and at load 100 (decisions.md,
// "how Notes' typing is measured").
//
// Chromium only: the trace and the metrics come from the DevTools
// protocol. The specs skip these gates in other browsers.
import type { Browser, CDPSession, Page } from '@playwright/test'
import { median } from './budget'

type TraceEvent = { name: string; ph: string; pid: number; tid: number; ts: number; dur?: number; tdur?: number; args?: { name?: string; data?: { type?: string } } }

// The trace categories: the renderer's top-level tasks, with their thread
// time (tdur, CPU microseconds) beside their wall time (dur).
const categories = ['toplevel', 'disabled-by-default-devtools.timeline', 'devtools.timeline']

// Work is what cpuDuring measured: the main thread's CPU time and its
// wall time inside tasks (ms), the number of tasks, and the CPU time of
// each keystroke when keys were typed (from one keydown to the next; the
// last key's window ends with the trace).
export type Work = { cpu: number; wall: number; tasks: number; perKey: number[]; by: Record<string, number> }

// The kinds of main-thread work a breakdown names (CPU ms, each counted
// where it happens: a layout forced by script is in both).
const kinds = ['FunctionCall', 'EventDispatch', 'UpdateLayoutTree', 'Layout', 'PrePaint', 'Paint', 'Layerize', 'Commit', 'MajorGC', 'MinorGC', 'ParseHTML']

// cpuDuring runs fn with a trace recording and answers the CPU time the
// page's renderer main thread spent in that window. Only top-level tasks
// are summed, each once.
export async function cpuDuring(browser: Browser, page: Page, fn: () => Promise<void>): Promise<Work> {
  await browser.startTracing(page, { categories })
  let buf: Buffer
  try {
    await fn()
  } finally {
    // In the finally, so a failing step never leaves the browser tracing.
    buf = await browser.stopTracing()
  }
  const events = (JSON.parse(buf.toString('utf8')) as { traceEvents: TraceEvent[] }).traceEvents
  const mains = new Set(events.filter((e) => e.ph === 'M' && e.name === 'thread_name' && e.args?.name === 'CrRendererMain').map((e) => `${e.pid}:${e.tid}`))
  const onMain = (e: TraceEvent) => mains.has(`${e.pid}:${e.tid}`)
  const tasks = events
    .filter((e) => e.ph === 'X' && (e.name === 'RunTask' || e.name === 'ThreadControllerImpl::RunTask') && onMain(e))
    .sort((a, b) => a.ts - b.ts)
  const keys = events.filter((e) => e.name === 'EventDispatch' && e.args?.data?.type === 'keydown' && onMain(e)).map((e) => e.ts).sort((a, b) => a - b)
  const perKey = keys.map(() => 0)
  let cpu = 0, wall = 0, n = 0
  const end = new Map<string, number>()
  for (const t of tasks) {
    const key = `${t.pid}:${t.tid}`
    if (t.ts < (end.get(key) ?? 0)) continue // nested inside one already counted
    end.set(key, t.ts + (t.dur ?? 0))
    cpu += t.tdur ?? 0
    wall += t.dur ?? 0
    n++
    // The keystroke whose window this task's end falls in (the task that
    // dispatches a keydown starts before it).
    const at = t.ts + (t.dur ?? 0)
    let k = -1
    for (let i = keys.length - 1; i >= 0; i--) if (keys[i] <= at) { k = i; break }
    if (k >= 0) perKey[k] += (t.tdur ?? 0) / 1000
  }
  const by: Record<string, number> = {}
  for (const e of events) {
    if (e.ph === 'X' && onMain(e) && kinds.includes(e.name)) by[e.name] = (by[e.name] ?? 0) + (e.tdur ?? 0) / 1000
  }
  return { cpu: cpu / 1000, wall: wall / 1000, tasks: n, perKey, by }
}

// metrics reads Chromium's running counts for the page (layouts, style
// recalculations, DOM nodes) through one DevTools session: the counts
// start when the session enables them, so a run reads twice from the
// same session.
export async function metrics(s: CDPSession): Promise<Record<string, number>> {
  await s.send('Performance.enable')
  const { metrics: m } = await s.send('Performance.getMetrics')
  return Object.fromEntries(m.map((x) => [x.name, x.value]))
}

// throttle sets Chromium's CPU slow-down (1 for none).
export async function throttle(page: Page, rate: number) {
  const s = await page.context().newCDPSession(page)
  await s.send('Emulation.setCPUThrottlingRate', { rate })
  return s // kept open: the rate lasts as long as the session
}

// countReactCommits installs, before the app loads, a stand-in for React's
// developer-tools hook, which React calls on every commit. Each commit is
// recorded with the names of the components that rendered in it, so a
// spec can see what a keystroke made React redraw. Read with
// reactCommits(page).
export async function countReactCommits(page: Page) {
  await page.addInitScript(() => {
    type Fiber = { child: Fiber | null; sibling: Fiber | null; alternate: Fiber | null; flags: number; type: unknown; elementType: unknown; memoizedProps: unknown }
    const w = window as unknown as { __hearthCommits: string[][]; __hearthCommitTimes: number[]; __REACT_DEVTOOLS_GLOBAL_HOOK__: unknown }
    w.__hearthCommits = []
    w.__hearthCommitTimes = []
    const nameOf = (f: Fiber) => {
      const t = f.elementType ?? f.type
      if (typeof t === 'function') return (t as { displayName?: string; name?: string }).displayName || (t as { name?: string }).name || 'anonymous'
      if (t && typeof t === 'object') {
        const o = t as { displayName?: string; render?: { name?: string }; type?: { name?: string } }
        return o.displayName || o.render?.name || o.type?.name || 'anonymous'
      }
      return ''
    }
    // A component rendered in this commit when React marked it as having
    // done work (PerformedWork, flag 1) and it existed before (a
    // re-render, not a mount).
    const rendered = (root: Fiber) => {
      const out: string[] = []
      const walk = (f: Fiber | null) => {
        for (; f; f = f.sibling) {
          const name = nameOf(f)
          if (name && f.alternate && (f.flags & 1) === 1) out.push(name)
          walk(f.child)
        }
      }
      walk(root)
      return out
    }
    w.__REACT_DEVTOOLS_GLOBAL_HOOK__ = {
      supportsFiber: true,
      renderers: new Map(),
      inject() { return 1 },
      onScheduleFiberRoot() {},
      onCommitFiberRoot(_id: number, root: { current: Fiber }) { const r = rendered(root.current); w.__hearthCommits.push(r); if (r.length) w.__hearthCommitTimes.push(performance.now()) },
      onCommitFiberUnmount() {},
      onPostCommitFiberRoot() {},
      checkDCE() {},
    }
  })
}

// reactCommits is how many commits have been recorded so far, and the
// components each rendered.
export async function reactCommits(page: Page): Promise<string[][]> {
  return page.evaluate(() => (window as unknown as { __hearthCommits: string[][] }).__hearthCommits.slice())
}

// baseline is the CPU time per "key" of the measuring itself: a Shift
// press (no character, nothing for a field to do) with the same two
// frames and round trips after it, in the same page. A spec's figure per
// key is its own median minus this one, so what is held is the page's
// work alone (Notes' typing, the Copilot's composer).
export async function baseline(page: Page, browser: Browser, keys: number) {
  const w = await cpuDuring(browser, page, async () => {
    for (let i = 0; i < keys; i++) {
      await page.keyboard.press('Shift')
      await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
    }
  })
  return median(w.perKey.slice(0, -1))
}

// keysLessMeasuring is the main thread's CPU time of each typed key less
// the measuring's own, taken in pairs inside one trace: before each
// character a Shift press (no character, nothing for a field to do) with
// the same two frames and round trips, then the character; each pair's
// difference is one figure. baseline above takes the measuring's cost in
// a trace of its own, before; on a shared machine whose load moves
// between the two traces that cost (50 to 94 ms a key on the x86 test
// machine, 2026-12-05) swung by more than the figure held (16 ms), and the
// Copilot's composer failed at 16.04 ms with two React commits in 33 keys.
// Paired, the load a key meets is the load its Shift met a moment before.
export async function keysLessMeasuring(browser: Browser, page: Page, text: string): Promise<{ perKey: number[]; base: number }> {
  const settle = () => page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
  const w = await cpuDuring(browser, page, async () => {
    for (const ch of text) {
      await page.keyboard.press('Shift')
      await settle()
      await page.keyboard.type(ch)
      await settle()
    }
  })
  // Keydowns alternate: Shift, then the character (a capital's own Shift
  // is part of its key in both Chromium and this count: keyboard.type
  // sends one keydown per character).
  const perKey: number[] = []
  const shifts: number[] = []
  for (let i = 0; i + 1 < w.perKey.length; i += 2) {
    shifts.push(w.perKey[i])
    perKey.push(Math.max(0, w.perKey[i + 1] - w.perKey[i]))
  }
  // The last character's window ends with the trace, not with a key: left out.
  if (perKey.length === text.length) { perKey.pop(); shifts.pop() }
  return { perKey, base: median(shifts) }
}
