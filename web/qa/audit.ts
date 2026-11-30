// The walkthrough's checks on whatever is on screen: the page never
// scrolls sideways, nothing visible pokes out of an open dialog or menu or
// past the window, text is not cut off without an ellipsis, and text has
// enough contrast with what is behind it. Each step also saves a
// screenshot (QA_SHOTS/<project>/<n>-<name>.png) to be looked at.
import { mkdirSync, appendFileSync } from 'node:fs'
import type { Page, TestInfo } from '@playwright/test'

const shots = process.env.QA_SHOTS ?? 'qa-shots'
let n = 0

export type Finding = { step: string; kind: string; detail: string }

/** Everything the browser can measure about the layout faults named above. */
async function measure(page: Page): Promise<Omit<Finding, 'step'>[]> {
  return page.evaluate(() => {
    const out: { kind: string; detail: string }[] = []
    const vw = document.documentElement.clientWidth
    const vh = window.innerHeight
    const name = (el: Element) => {
      const label = el.getAttribute('aria-label') || (el as HTMLElement).innerText?.trim().slice(0, 40) || ''
      const cls = typeof el.className === 'string' ? el.className.split(' ').slice(0, 2).join('.') : ''
      return `${el.tagName.toLowerCase()}${cls ? '.' + cls : ''}${label ? ` "${label.replace(/\s+/g, ' ')}"` : ''}`
    }
    const visible = (el: Element) => {
      const r = el.getBoundingClientRect()
      if (r.width < 1 || r.height < 1) return false
      const s = getComputedStyle(el)
      return s.visibility !== 'hidden' && s.display !== 'none' && Number(s.opacity) > 0.05
    }
    if (document.documentElement.scrollWidth > vw + 1) out.push({ kind: 'page-scrolls-sideways', detail: `${document.documentElement.scrollWidth} > ${vw}` })

    // Containers that must hold what they show: open dialogs and menus.
    const boxes = [...document.querySelectorAll('dialog[open], [role=menu], [role=dialog], [role=listbox]')].filter(visible)
    for (const box of boxes) {
      const b = box.getBoundingClientRect()
      if (b.left < -1 || b.right > vw + 1 || b.top < -1 || (box.tagName !== 'DIALOG' && b.bottom > vh + 1)) out.push({ kind: 'container-off-screen', detail: `${name(box)} ${Math.round(b.left)},${Math.round(b.top)} ${Math.round(b.width)}x${Math.round(b.height)}` })
      for (const el of box.querySelectorAll('input, select, textarea, button, label, a, p, span, h2, h3')) {
        if (!visible(el)) continue
        const r = el.getBoundingClientRect()
        // Only the sideways direction: dialogs scroll their body down.
        if (r.right > b.right + 1 || r.left < b.left - 1) out.push({ kind: 'outside-container', detail: `${name(el)} in ${name(box)}: ${Math.round(r.left)}..${Math.round(r.right)} vs ${Math.round(b.left)}..${Math.round(b.right)}` })
      }
    }
    // Controls past the window's edge (not in a sideways scroller).
    for (const el of document.querySelectorAll('input, select, textarea, button, a[href]')) {
      if (!visible(el)) continue
      const r = el.getBoundingClientRect()
      if (r.right <= vw + 1 && r.left >= -1) continue
      let p: Element | null = el.parentElement
      let scroller = false
      while (p) {
        const ox = getComputedStyle(p).overflowX
        if ((ox === 'auto' || ox === 'scroll') && p !== document.body && p !== document.documentElement) { scroller = true; break }
        p = p.parentElement
      }
      // Off-screen on purpose (a closed drawer slid away) when inert or hidden by a transform.
      if (el.closest('[inert], [aria-hidden=true]')) continue
      if (!scroller) out.push({ kind: 'control-past-window', detail: `${name(el)} ${Math.round(r.left)}..${Math.round(r.right)} of ${vw}` })
    }
    // Text cut off without an ellipsis: a leaf with clipped overflow.
    for (const el of document.querySelectorAll('body *')) {
      if (el.children.length > 0 || !visible(el)) continue
      const h = el as HTMLElement
      if (!h.innerText?.trim()) continue
      const s = getComputedStyle(h)
      if (s.overflowX === 'visible' && s.overflow === 'visible') continue
      // An ellipsis is fine on a long name, a fault on a short label (a tab cut to "Comme…").
      if (s.textOverflow === 'ellipsis') {
        if (h.innerText.trim().length <= 14 && h.scrollWidth > h.clientWidth + 1) out.push({ kind: 'short-label-cut', detail: `${name(h)} ${h.scrollWidth}>${h.clientWidth}` })
        continue
      }
      if (h.scrollWidth > h.clientWidth + 2 && h.tagName !== 'INPUT' && h.tagName !== 'TEXTAREA' && h.tagName !== 'CODE' && h.tagName !== 'PRE') out.push({ kind: 'text-clipped', detail: `${name(h)} ${h.scrollWidth}>${h.clientWidth}` })
    }
    // Contrast: text against the first solid background behind it.
    const parse = (c: string) => {
      const m = c.match(/rgba?\(([^)]+)\)/)
      if (!m) return null
      const [r, g, b, a = '1'] = m[1].split(/[ ,/]+/).filter(Boolean)
      return [Number(r), Number(g), Number(b), Number(a)]
    }
    const lum = (c: number[]) => {
      const f = (v: number) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }
      return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2])
    }
    const bgOf = (el: Element | null): number[] | null => {
      while (el) {
        const s = getComputedStyle(el)
        if (s.backgroundImage !== 'none' && s.backgroundImage !== '') return null
        if (s.backdropFilter && s.backdropFilter !== 'none') {
          const c = parse(s.backgroundColor)
          if (c && c[3] > 0.6) return c
          return null
        }
        const c = parse(s.backgroundColor)
        if (c && c[3] > 0.9) return c
        el = el.parentElement
      }
      return [255, 255, 255, 1]
    }
    const seen = new Set<string>()
    for (const el of document.querySelectorAll('body *')) {
      const h = el as HTMLElement
      if (!visible(h) || h.closest('[aria-hidden=true]')) continue
      const own = [...h.childNodes].some((c) => c.nodeType === 3 && c.textContent!.trim().length > 1)
      if (!own) continue
      const s = getComputedStyle(h)
      const fg = parse(s.color)
      const bg = bgOf(h)
      if (!fg || !bg) continue
      const [l1, l2] = [lum(fg), lum(bg)].sort((a, b) => b - a)
      const ratio = (l1 + 0.05) / (l2 + 0.05)
      const big = parseFloat(s.fontSize) >= 24 || (parseFloat(s.fontSize) >= 18.6 && Number(s.fontWeight) >= 700)
      const need = (h as HTMLButtonElement).disabled || h.closest('[disabled], [aria-disabled=true]') ? 0 : big ? 3 : 4.5
      if (ratio < need) {
        const key = `${name(h)}|${s.color}|${bg}`
        if (seen.has(key)) continue
        seen.add(key)
        out.push({ kind: 'low-contrast', detail: `${name(h)} ${ratio.toFixed(2)} (${s.color} on rgb(${bg.slice(0, 3).join(',')}))` })
      }
    }
    return out
  })
}

/** A screenshot of this step and the checks above, written to findings.jsonl. */
export async function step(page: Page, info: TestInfo, name: string, opts: { full?: boolean } = {}) {
  await page.waitForLoadState('networkidle', { timeout: 3_000 }).catch(() => {})
  await page.waitForTimeout(250)
  const dir = `${shots}/${info.project.name}`
  mkdirSync(dir, { recursive: true })
  const file = `${dir}/${String(++n).padStart(3, '0')}-${name}.png`
  await page.screenshot({ path: file, fullPage: opts.full ?? false })
  const found = await measure(page)
  for (const f of found) appendFileSync(`${shots}/findings-${info.project.name}.jsonl`, JSON.stringify({ step: `${n}-${name}`, ...f }) + '\n')
  appendFileSync(`${shots}/steps-${info.project.name}.txt`, `${n}-${name}\t${found.length}\n`)
  return found
}
