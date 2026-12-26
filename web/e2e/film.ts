// Every frame of a screen opening (apps-measure.spec.ts): from the press on,
// what a person sees in each frame, kept as the distinct states it went
// through. A good opening is one state, the content; a bad one shows here
// as a spinner, an empty page, the page before under the new address, or
// content that changes or moves once more after it came.
import type { Page } from '@playwright/test'

/** One state the page was in: from when (ms after the press), the length of
 *  the text on screen, whether a spinner stood in view, whether the text
 *  asked for was there, and the page's scroll. */
export type State = { t: number; len: number; spin: boolean; ready: boolean; y: number; text: string }
export type Film = {
  states: State[]
  // ready: when the content was there; -1 never.
  ready: number
  // jump: layout shift of what was already on screen, by frame time.
  shifts: { t: number; v: number; what: string }[]
  frames: number; slowest: number
}

export const installFilm = (page: Page) => page.addInitScript(() => {
  type S = { t: number; len: number; spin: boolean; ready: boolean; y: number; text: string }
  const w = window as unknown as { __film: { start(sel: string, re: string): void; press(): void; ready(): boolean; stop(): unknown } }
  let run: null | { sel: string; re: RegExp; t0: number; states: S[]; frames: number; last: number; slowest: number; shifts: { t: number; v: number; what: string }[] } = null
  // The press starts the clock: the event's own time, not the handler's.
  // (The last one, of several: a menu opened, then its item.)
  const pressed = (e: Event) => {
    if (e instanceof KeyboardEvent && e.key !== 'Enter') return
    if (run && !run.states.some((s) => s.ready)) Object.assign(run, { t0: e.timeStamp, states: [], shifts: [], frames: 0, last: 0, slowest: 0 })
  }
  addEventListener('click', pressed, true)
  addEventListener('keydown', pressed, true)
  addEventListener('popstate', () => { if (run && !run.t0) run.t0 = performance.now() }, true)
  try {
    new PerformanceObserver((l) => {
      for (const e of l.getEntries() as unknown as { startTime: number; value: number; sources?: { node?: Node }[] }[]) {
        if (!run?.t0 || e.startTime < run.t0) continue
        const n = e.sources?.[0]?.node
        const el = n instanceof Element ? n : n?.parentElement
        run.shifts.push({ t: Math.round(e.startTime - run.t0), v: Math.round(e.value * 1000) / 1000, what: el ? `${el.tagName.toLowerCase()}.${el.className}`.slice(0, 60) : '' })
      }
    }).observe({ type: 'layout-shift', buffered: false })
  } catch { /* not in this engine */ }
  const seen = (el: Element) => {
    const r = el.getBoundingClientRect()
    return r.width > 0 && r.height > 0 && r.bottom > 0 && r.top < innerHeight && r.right > 0 && r.left < innerWidth && getComputedStyle(el).visibility !== 'hidden'
  }
  const look = (t: number): S => {
    const body = document.querySelector('.shell-body') as HTMLElement | null
    const main = (document.querySelector('.app-content') as HTMLElement | null) ?? body
    const all = body?.innerText ?? ''
    const text = main?.innerText ?? ''
    const spin = [...document.querySelectorAll('.shell-body .loading, .shell-body .skeleton, .shell-body [class*=skel]')].some(seen)
    const scope = run!.sel ? [...document.querySelectorAll(run!.sel)].filter(seen) : null
    const ready = scope ? scope.some((e) => run!.re.test((e as HTMLElement).innerText ?? '')) : run!.re.test(all)
    return { t, len: all.length, spin, ready, y: Math.round(scrollY), text: text.replace(/\s+/g, ' ').slice(0, 160) }
  }
  const loop = () => {
    if (!run) return
    const now = performance.now()
    if (run.t0) {
      run.frames++
      if (run.last) run.slowest = Math.max(run.slowest, now - run.last)
      run.last = now
      const s = look(Math.round(now - run.t0)), p = run.states.at(-1)
      if (!p || p.len !== s.len || p.spin !== s.spin || p.ready !== s.ready || p.text !== s.text || Math.abs(p.y - s.y) > 2) run.states.push(s)
    }
    requestAnimationFrame(loop)
  }
  w.__film = {
    start(sel, re) { run = { sel, re: new RegExp(re), t0: 0, states: [], frames: 0, last: 0, slowest: 0, shifts: [] }; requestAnimationFrame(loop) },
    press() { if (run) run.t0 = performance.now() },
    ready() { return !!run?.states.some((s) => s.ready) },
    stop() {
      const r = run!
      run = null
      return { states: r.states, frames: r.frames, slowest: Math.round(r.slowest), shifts: r.shifts, ready: r.states.find((s) => s.ready)?.t ?? -1 }
    },
  }
})

/** film records act from its press until the content (text re, within sel
 *  when given) is there, and settle ms after. */
export async function film(page: Page, sel: string, re: RegExp, act: () => Promise<unknown>, settle = 700): Promise<Film> {
  await page.evaluate(([s, r]) => (window as never as { __film: { start(a: string, b: string): void } }).__film.start(s, r), [sel, re.source])
  await act()
  await page.waitForFunction(() => (window as never as { __film: { ready(): boolean } }).__film.ready(), undefined, { timeout: 8000, polling: 50 }).catch(() => {})
  await page.waitForTimeout(settle)
  return page.evaluate(() => (window as never as { __film: { stop(): never } }).__film.stop()) as Promise<Film>
}

/** told is a film in one line: "0 same · 16 spinner · 210 ready · 260 ready+". */
export function told(f: Film): string {
  const word = (s: State) => (s.ready ? 'ready' : s.spin ? 'spinner' : s.len < 8 ? 'BLANK' : 'other') + (s.ready && s.spin ? '+spinner' : '')
  const out: string[] = []
  f.states.forEach((s) => {
    out.push(`${s.t} ${word(s)}[${s.len}${s.y ? ' y' + s.y : ''}]`)
  })
  const moved = f.shifts.filter((s) => s.v >= 0.005)
  return out.slice(0, 14).join(' > ') + (moved.length ? ' | shifts ' + moved.slice(0, 5).map((s) => `${s.t}:${s.v} ${s.what}`).join(', ') : '')
}
