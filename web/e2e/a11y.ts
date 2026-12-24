// The accessibility check for a screen (docs/notes-v2.md B7), in the
// browser tests only (axe-core is a development dependency and never
// shipped):
//
//   - audit: axe-core's rules for WCAG 2.2 A and AA and its best
//     practices, run on the page as it is drawn; findings of impact
//     "serious" or "critical" fail, except those listed as known, each
//     with its reason (a known finding that no longer occurs fails too,
//     so the list cannot go stale);
//   - tabWalk: the Tab key walked through the screen, recording every
//     control that takes focus; every visible control must be among them
//     (or be reachable by arrow keys inside a group that is one stop), and
//     Tab must never stick (a keyboard trap).
//
// axe is run through page.evaluate, which the page's content security
// policy does not apply to (a script tag would be refused).
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import type { Page, TestInfo } from '@playwright/test'
import { atRest } from './helpers'

const axeSource = readFileSync(createRequire(import.meta.url).resolve('axe-core/axe.min.js'), 'utf8')

// A finding: the rule, its impact, and the elements it was found on.
export type Finding = { rule: string; impact: string; help: string; targets: string[] }

// Known is a finding accepted for now: its rule, optionally the elements
// (a pattern over their selectors), and why.
export type Known = { rule: string; target?: RegExp; reason: string }

// audit runs axe on the page (or within scope, a selector) and answers
// the serious and critical findings, split into known and new.
export async function audit(page: Page, info: TestInfo, screen: string, known: Known[], scope?: string): Promise<{ fresh: Finding[]; stale: Known[] }> {
  if (!(await page.evaluate(() => 'axe' in window))) await page.evaluate(axeSource)
  // Colours are read as they rest, not on their way from the other theme.
  await atRest(page)
  const raw = await page.evaluate(async (scope) => {
    const axe = (window as unknown as { axe: { run: (ctx: unknown, opts: unknown) => Promise<{ violations: { id: string; impact: string; help: string; nodes: { target: string[] }[] }[] }> } }).axe
    const r = await axe.run(scope ? { include: [[scope]] } : document, {
      runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] },
      resultTypes: ['violations'],
    })
    return r.violations.map((v) => ({ rule: v.id, impact: v.impact, help: v.help, targets: v.nodes.map((n) => n.target.join(' ')) }))
  }, scope)
  const serious = raw.filter((f) => f.impact === 'serious' || f.impact === 'critical')
  const used = new Set<Known>()
  const fresh: Finding[] = []
  for (const f of serious) {
    const left = f.targets.filter((t) => {
      const k = known.find((k) => k.rule === f.rule && (!k.target || k.target.test(t)))
      if (k) used.add(k)
      return !k
    })
    if (left.length) fresh.push({ ...f, targets: left })
  }
  const minor = raw.filter((f) => !serious.includes(f))
  console.log(`[${info.project.name}] a11y ${screen}: ${serious.length} serious or critical rules (${fresh.length} new), ${minor.length} moderate or minor (${minor.map((f) => f.rule).join(', ') || 'none'})`)
  for (const f of fresh) console.log(`  NEW ${f.rule} (${f.impact}): ${f.help}: ${f.targets.slice(0, 5).join(' | ')}`)
  return { fresh, stale: known.filter((k) => !used.has(k)) }
}

// A control as the Tab walk saw it.
export type Stop = { id: string; role: string; name: string }

// tabWalk presses Tab until focus comes back round to a control it has
// already reached, and answers every control focused in order,
// the visible controls (within scope) that were never reached, and
// whether Tab stuck on one control (a trap).
export async function tabWalk(page: Page, scope = 'body', max = 400): Promise<{ stops: Stop[]; missed: Stop[]; trapped: Stop | null }> {
  // Number every visible control, so the walk can say which it reached.
  const controls = await page.evaluate((scope) => {
    const root = document.querySelector(scope) ?? document.body
    const sel = 'a[href], button, input:not([type=hidden]), select, textarea, [tabindex], [contenteditable="true"], summary'
    const out: { id: string; role: string; name: string; group: boolean }[] = []
    let n = 0
    for (const el of root.querySelectorAll<HTMLElement>(sel)) {
      const st = getComputedStyle(el)
      const r = el.getBoundingClientRect()
      if ((el as HTMLButtonElement).disabled || el.closest('[inert], [aria-hidden="true"]') || st.visibility === 'hidden' || st.display === 'none' || r.width === 0 || r.height === 0) continue
      // Only what can take focus at all: tabindex -1 is reached by script
      // or arrow keys inside a group (a roving tab stop).
      // Inside editable text (a page's links, its to-do boxes) the caret
      // moves by arrow keys and Tab does not stop: such controls are
      // reached in the text, and their keys are tested by the spec.
      const group = el.getAttribute('tabindex') === '-1' || (el.closest('[contenteditable="true"]') !== null && el.getAttribute('contenteditable') !== 'true')
      el.dataset.a11yId = String(++n)
      out.push({ id: String(n), role: el.getAttribute('role') ?? el.tagName.toLowerCase(), name: (el.getAttribute('aria-label') ?? el.textContent ?? '').trim().slice(0, 40), group })
    }
    return out
  }, scope)
  await page.evaluate(() => { (document.activeElement as HTMLElement | null)?.blur(); window.focus() })
  const stops: Stop[] = []
  let trapped: Stop | null = null
  let same = 0
  let wrapped = false
  for (let i = 0; i < max; i++) {
    await page.keyboard.press('Tab')
    const at = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null
      if (!el || el === document.body) return null
      return { id: el.dataset.a11yId ?? '', role: el.getAttribute('role') ?? el.tagName.toLowerCase(), name: (el.getAttribute('aria-label') ?? el.textContent ?? '').trim().slice(0, 40) }
    })
    if (!at) {
      // Focus left the page (to the browser's own controls): Tab goes on
      // round to the top. The walk may have started part-way down (the
      // browser starts from where focus last was), so it goes round once.
      if (wrapped && stops.length) break
      if (stops.length) wrapped = true
      continue
    }
    const prev = stops[stops.length - 1]
    if (prev && prev.id === at.id && at.id !== '') {
      if (++same >= 3) { trapped = at; break }
      continue
    }
    same = 0
    if (at.id && stops.some((s) => s.id === at.id)) break // round again
    stops.push(at)
  }
  const reached = new Set(stops.map((s) => s.id))
  const missed = controls.filter((c) => !c.group && !reached.has(c.id)).map(({ id, role, name }) => ({ id, role, name }))
  return { stops, missed, trapped }
}
