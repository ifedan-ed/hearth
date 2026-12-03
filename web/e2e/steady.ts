// Measuring a chat's steadiness (talk-steady.spec.ts): every animation
// frame, where the chat's fixed parts (its header, its composer, the
// layer a phone's chat fills) and each message in view are, and how far
// the list scrolled. A message that moves more than the scroll and the
// list's own move explain has shifted: the "vibrating" Maintainer saw on his
// iPhone (2026-12-03) was exactly such moves, frame after frame.
import type { Page } from '@playwright/test'

// Frame is one frame's measurements (rounded to tenths of a pixel).
type Box = { t: number; h: number; b: number } | null
type Frame = { at: number; st: number; bb: number; head: Box; comp: Box; app: Box; vv: { t: number; h: number }; msgs: Record<string, { t: number; b: number }> }

// Report is a measured stretch: its frames' shifts and the fixed parts'
// moves, and where things ended.
export type Report = {
  frames: number
  // shifts: the frames in which some message moved unexplained, by how much.
  shifts: Array<{ at: number; d: number }>
  maxShift: number
  headMoves: number
  compMoves: number
  appMoves: number
  // writes: changes to the root element's inline style (the keyboard's
  // custom properties), to catch a resize loop.
  writes: number
  first?: Frame
  last?: Frame
}

// installSteady puts the sampler in the page; call before its first
// navigation (page.addInitScript).
export function installSteady(page: Page) {
  return page.addInitScript(() => {
    const w = window as unknown as { __steady?: { start(): void; stop(): unknown } }
    let run: { frames: unknown[]; writes: number; mo: MutationObserver } | null = null
    const box = (sel: string) => {
      const el = document.querySelector(sel)
      if (!el) return null
      const r = el.getBoundingClientRect()
      const k = (n: number) => Math.round(n * 10) / 10
      return { t: k(r.top), h: k(r.height), b: k(r.bottom) }
    }
    const frame = () => {
      const list = document.querySelector('.talk-messages')
      const lr = list?.getBoundingClientRect()
      const msgs: Record<string, { t: number; b: number }> = {}
      if (list && lr) {
        for (const el of list.querySelectorAll<HTMLElement>('.talk-msg[data-seq]')) {
          const r = el.getBoundingClientRect()
          if (r.bottom > lr.top && r.top < lr.bottom) msgs[el.dataset.seq!] = { t: r.top, b: r.bottom }
        }
      }
      const vv = window.visualViewport
      return {
        at: performance.now(), st: list ? list.scrollTop : 0, bb: lr ? lr.bottom : 0,
        head: box('.talk-room-head'), comp: box('.talk-composer'), app: box('.app-frame.talk'),
        vv: { t: vv ? vv.offsetTop : 0, h: vv ? vv.height : innerHeight }, msgs,
      }
    }
    const loop = () => {
      if (!run) return
      run.frames.push(frame())
      requestAnimationFrame(loop)
    }
    w.__steady = {
      start() {
        const mo = new MutationObserver(() => run && run.writes++)
        mo.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
        run = { frames: [frame()], writes: 0, mo }
        requestAnimationFrame(loop)
      },
      stop() {
        const r = run!
        run = null
        r.mo.disconnect()
        r.frames.push(frame())
        return r
      },
    }
  })
}

// measure records the frames while act runs and for settle ms after.
export async function measure(page: Page, act: () => Promise<unknown>, settle = 1000): Promise<Report> {
  await page.evaluate(() => (window as unknown as { __steady: { start(): void } }).__steady.start())
  await act()
  await page.waitForTimeout(settle)
  const raw = await page.evaluate(() => (window as unknown as { __steady: { stop(): unknown } }).__steady.stop()) as { frames: Frame[]; writes: number }
  return report(raw.frames, raw.writes)
}

// report reads the frames. The list scrolls from its foot (column-reverse).
// A message's move is explained when it is the list's foot moving, less
// the scroll (someone scrolled), or the list's foot moving alone (the
// message held still on screen while the page moved scrollTop to keep it
// there, as anchor.ts does). Anything else is a shift.
function report(frames: Frame[], writes: number): Report {
  const out: Report = { frames: frames.length, shifts: [], maxShift: 0, headMoves: 0, compMoves: 0, appMoves: 0, writes, first: frames[0], last: frames[frames.length - 1] }
  const moved = (a: Box, b: Box) => (!a !== !b) || (!!a && !!b && (Math.abs(a.t - b.t) > 0.5 || Math.abs(a.h - b.h) > 0.5))
  for (let i = 1; i < frames.length; i++) {
    const a = frames[i - 1]
    const b = frames[i]
    const foot = b.bb - a.bb
    const scrolled = foot - (b.st - a.st)
    let worst = 0
    for (const k in b.msgs) {
      if (!(k in a.msgs)) continue
      const moved = b.msgs[k].t - a.msgs[k].t
      const d = Math.abs(moved - scrolled) < Math.abs(moved - foot) ? moved - scrolled : moved - foot
      if (Math.abs(d) > Math.abs(worst)) worst = d
    }
    if (Math.abs(worst) > 0.75) out.shifts.push({ at: Math.round(b.at - frames[0].at), d: Math.round(worst * 10) / 10 })
    out.maxShift = Math.max(out.maxShift, Math.round(Math.abs(worst) * 10) / 10)
    if (moved(a.head, b.head)) out.headMoves++
    if (moved(a.comp, b.comp)) out.compMoves++
    if (moved(a.app, b.app)) out.appMoves++
  }
  return out
}

// keyboard lays a simulated on-screen keyboard of h px over the page as
// iOS Safari does: the visual viewport shrinks (h 0 shuts it); pan moves
// what is seen down over the page by that much, as Safari does to show a
// field. Both go through Hearth's own watch (lib/viewport.ts).
export async function keyboard(page: Page, h: number, pan = 0) {
  await page.evaluate(({ h, pan }) => {
    const vv = window.visualViewport!
    Object.defineProperty(vv, 'height', { configurable: true, get: () => innerHeight - h })
    Object.defineProperty(vv, 'offsetTop', { configurable: true, get: () => pan })
    vv.dispatchEvent(new Event('resize'))
    vv.dispatchEvent(new Event('scroll'))
  }, { h, pan })
}
