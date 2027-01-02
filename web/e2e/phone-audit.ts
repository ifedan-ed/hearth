// The phone rules (docs/design.md, "Phone"), measured on whatever is on
// screen: the mobile audit (mobile.spec.ts) runs these on every screen,
// dialog and menu on iPhone 15, iPhone SE and a 320 px iPhone in WebKit.
//
// What the browser can measure, it measures here: the viewport meta never
// limits zoom; the page never scrolls sideways; every visible form control
// (input, select, textarea, contenteditable editor, in same-origin frames
// too) has a computed font size of at least 16 px, the size under which
// iOS Safari zooms the page on focus; everything tappable is at least
// 44x44 CSS px; no control sits invisible waiting for a hover; no
// stylesheet rule sizes with plain vh (which ignores Safari's toolbar);
// and focusing a field neither changes visualViewport.scale nor moves the
// page sideways. What it cannot (the real focus zoom, Safari's toolbar and
// keyboard) is said in design.md.
import { mkdirSync, appendFileSync } from 'node:fs'
import type { Page, TestInfo } from '@playwright/test'

export type Finding = { step: string; kind: string; detail: string }

/** Where the audit writes its screenshots and findings (one folder per project). */
export const auditDir = process.env.MOBILE_SHOTS ?? 'screenshots/mobile'

/**
 * The allow-list for the 44 px rule, each entry with its reason. A match on
 * the element or an ancestor excuses it. Keep it short: a new entry needs a
 * reason a reviewer would accept.
 */
const smallTargetAllowed: { selector: string; why: string }[] = [
  // WCAG 2.5.8's own exception: a link inside a sentence is sized by the
  // text around it (and spacing it out would break the sentence).
  { selector: 'p a, li > span a, .md a, .markdown a, .mail-body a, .note-sheet a, .pg-body a, .ProseMirror a', why: 'inline link in running text' },
  // The PDF's own text layer and annotation links: positioned over the
  // page's text at the page's scale, pinch-zoomed like the page.
  { selector: '.textLayer, .annotationLayer', why: 'PDF text and link layer over the page' },
  // Events in the day and week grids are as tall as they last (an hour is
  // 42 px); every event is also a full-width row in the agenda.
  { selector: '.ev-block', why: 'time-grid event, height is its duration' },
  // The month's events and the week's all-day ones are a line each: at
  // 44 px they lay over one another and over the next week. The day's
  // number opens the day, where each is as large as it lasts.
  { selector: '.mv-ev, .ev-bar', why: 'a line in a month or all-day row' },
  // Seven days across the drawer or a 320 px phone are 37 px wide each, 44 px tall.
  { selector: '.mini-grid, .tg-allcell', why: 'a day as wide as a seventh of its week' },
  // A month day's "+2 more" is a second way to the day; its number,
  // touched 44 px wide, is the first (calendar.css).
  { selector: '.mv-more', why: 'a month day\'s second way to its day' },
  // The PDF workspace's boxes over a page's lines match the line; the page
  // is pinch-zoomed to touch them (styles.css leaves them their size).
  { selector: '.pdf-shape', why: 'box over a PDF line, sized to the line' },
  // Photos' checks show once selecting, which a long press starts.
  { selector: '.ph-check, .ph-day-check', why: 'photo checks: a long press starts selecting' },
  // Excalidraw draws its own toolbar for touch (its mobile layout); it is
  // a third-party editor that covers the window and is not restyled.
  { selector: '.excalidraw', why: 'third-party sketch editor with its own touch layout' },
]

/**
 * Type larger than a page's title (Subtitle1, 20 px) on a phone, each with
 * its reason; the rest of the ramp's large steps are for computers.
 */
const largeType: { selector: string; why: string }[] = [
  // Fluent's Title3 for a large figure (design-system.md, the type ramp).
  { selector: '[data-figure], .hmb-stats dd', why: 'a large figure (Home Overview\'s counts and sizes: Title3)' },
  { selector: '.hmc h1', why: 'Home Today\'s greeting, the layout\'s display title (Title2 on a phone)' },
  // The signed-out pages are designed as a whole (Theming, "Sign-in design").
]

/**
 * Everything measured about one screen: the page itself, then each frame
 * in it that is on the page's own origin (pdf.js, a mail's body), whose
 * fields are held to the 16 px rule too.
 *
 * The frames are measured from inside, by Playwright in each frame's own
 * context, never by the page reaching into them. A cross-origin frame
 * (the Office engine's editor) is out of reach of the page, and WebKit
 * reports every reach as a script error ("Blocked a frame with origin
 * ... from accessing a frame with origin ...") even when the attempt is
 * caught; the audit once logged that as Office's fault (docs/todo.md,
 * 2026-11-25). A frame on another origin answers with nothing.
 */
async function measure(page: Page, allowed: string[]): Promise<{ kind: string; detail: string }[]> {
  const out = await page.evaluate(inDocument, { allowed, frameOf: null, largeTypeAllowed: largeType.map((a) => a.selector) })
  const origin = new URL(page.url()).origin
  for (const f of page.mainFrame().childFrames()) {
    const el = await f.frameElement().catch(() => null)
    if (!el || !(await el.isVisible())) continue
    // A frame that navigates or goes away while it is asked has nothing
    // left to measure; anything else is the audit's own fault and fails.
    try {
      out.push(...await f.evaluate(inDocument, { allowed, frameOf: origin, largeTypeAllowed: [] }))
    } catch (e) {
      if (!f.isDetached() && !/navigat|destroyed|detached/i.test(String(e))) throw e
    }
  }
  return out
}

/**
 * inDocument runs in one document (Playwright serialises it into the page
 * or a frame). frameOf is null for the page; for a frame it is the page's
 * origin, and the frame measures only its form controls (rule 3), and
 * only when it is on that origin: it reads its own origin, nothing of
 * any other window.
 */
function inDocument({ allowed, frameOf, largeTypeAllowed }: { allowed: string[]; frameOf: string | null; largeTypeAllowed: string[] }): { kind: string; detail: string }[] {
  const out: { kind: string; detail: string }[] = []
  const outPush = (kind: string, detail: string) => { out.push({ kind, detail }) }
  // The keyboard's height as lib/viewport.ts writes it (0 while it is down).
  const kbNow = () => parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--kb')) || 0
  if (frameOf !== null && self.origin !== frameOf) return out
  const vw = document.documentElement.clientWidth
  const vh = window.innerHeight
  const name = (el: Element) => {
    const label = el.getAttribute('aria-label') || el.getAttribute('title') || (el as HTMLElement).innerText?.trim().slice(0, 30) || (el as HTMLInputElement).placeholder || ''
    const cls = typeof el.className === 'string' && el.className ? '.' + el.className.trim().split(/\s+/).slice(0, 2).join('.') : ''
    return `${el.tagName.toLowerCase()}${cls}${label ? ` "${label.replace(/\s+/g, ' ')}"` : ''}`
  }
  const shown = (el: Element) => {
    const r = el.getBoundingClientRect()
    if (r.width < 2 || r.height < 2) return false
    if (r.bottom < 0 || r.top > vh || r.right < 0 || r.left > vw) return false
    if (el.closest('[inert], [aria-hidden="true"]')) return false
    // Folded away in a closed <details> (only its summary shows).
    const fold = el.closest('details:not([open])')
    if (fold && !el.closest('summary')) return false
    const s = getComputedStyle(el)
    if (s.visibility === 'hidden' || s.display === 'none') return false
    // Visually hidden (the sr-only pattern).
    if (s.clip === 'rect(0px, 0px, 0px, 0px)' || s.clipPath === 'inset(50%)') return false
    for (let e: Element | null = el; e; e = e.parentElement) if (Number(getComputedStyle(e).opacity) < 0.05) return false
    return true
  }

  // Surfaces laid out by someone else's geometry: the phone rules leave
  // them alone (styles.css keeps the same list).
  const ownLayout = '.annotationLayer, .textLayer, .excalidraw, .ed-stage, [data-own-layout]'

  // The size rules are for touch: a mouse keeps the desktop's density.
  const coarse = matchMedia('(pointer: coarse)').matches

  // 3. Controls at 16 px or more (first: the one rule a frame runs too).
  const fieldSel = 'input:not([type=checkbox]):not([type=radio]):not([type=range]):not([type=color]):not([type=file]):not([type=hidden]):not([type=button]):not([type=submit]):not([type=reset]):not([type=image]), select, textarea, [contenteditable=""], [contenteditable=true], [contenteditable=plaintext-only]'
  // In a frame every control counts (the frame itself was seen to be shown).
  for (const el of coarse ? document.querySelectorAll(fieldSel) : []) {
    if (frameOf === null && !shown(el)) continue
    if ((el as HTMLElement).closest('[contenteditable=false]') && el.getAttribute('contenteditable') === null) continue
    // Someone else's geometry (styles.css's list) keeps its own size: checked by 4b2 instead.
    if ((el as HTMLElement).closest(ownLayout)) continue
    const size = parseFloat(getComputedStyle(el).fontSize)
    if (size < 15.95) out.push({ kind: 'control-font-under-16px', detail: `${name(el)} ${size}px` })
  }
  // A frame is measured for its controls only (the rest is the page's).
  if (frameOf !== null) return out

  // 1. The viewport meta: zoom is never limited.
  const meta = document.querySelector('meta[name=viewport]')?.getAttribute('content') ?? ''
  if (!meta.includes('width=device-width')) out.push({ kind: 'viewport-meta', detail: `no width=device-width: "${meta}"` })
  if (/maximum-scale|user-scalable\s*=\s*(no|0)/i.test(meta)) out.push({ kind: 'viewport-meta', detail: `limits zoom: "${meta}"` })

  // 2. No sideways scroll; name what pokes out.
  if (document.documentElement.scrollWidth > vw + 1) {
    const culprits: string[] = []
    for (const el of document.querySelectorAll('body *')) {
      const r = el.getBoundingClientRect()
      if (r.right <= vw + 1 || r.width < 1) continue
      let clipped = false
      for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
        const s = getComputedStyle(p)
        if (s.overflowX !== 'visible' || s.position === 'fixed') { clipped = true; break }
      }
      if (!clipped) culprits.push(`${name(el)} ..${Math.round(r.right)}`)
      if (culprits.length >= 3) break
    }
    out.push({ kind: 'page-scrolls-sideways', detail: `${document.documentElement.scrollWidth} > ${vw}: ${culprits.join('; ')}` })
  }

  // 4. Tap targets of 44x44 CSS px. A small control counts as big when
  // a label (or a row made to be its hit area) around it is.
  const tapSel = 'button, a[href], [role=button], [role=tab], [role=menuitem], [role=menuitemcheckbox], [role=menuitemradio], [role=option], [role=checkbox], [role=switch], [role=radio], [role=link], input:not([type=hidden]), select, textarea, summary'
  const excused = (el: Element) => allowed.some((s) => el.closest(s))
  const seen = new Set<string>()
  for (const el of coarse ? document.querySelectorAll(tapSel) : []) {
    if (!shown(el) || (el as HTMLButtonElement).disabled) continue
    // A control inside another tappable one is the outer one's business.
    if (el.parentElement?.closest('button, a[href], [role=option], [role=menuitem]') && !el.matches('input, select, textarea')) continue
    if (excused(el)) continue
    const r = el.getBoundingClientRect()
    // Off-screen in a sideways scroller: measured where it is.
    let w = r.width, h = r.height
    // A link out of the tab order inside a list's row (tabIndex -1): the
    // row is what is pressed (ui/selection's rows open on a tap).
    const row = (el as HTMLElement).tabIndex === -1 ? el.closest('[role=row]') : null
    const hit = row ?? el.closest('label') ?? (el.id ? document.querySelector(`label[for="${CSS.escape(el.id)}"]`) : null)
    if (hit) { const lr = hit.getBoundingClientRect(); w = Math.max(w, lr.width); h = Math.max(h, lr.height) }
    if (w < 43.5 || h < 43.5) {
      const key = `${name(el)}|${Math.round(w)}x${Math.round(h)}`
      if (seen.has(key)) continue
      seen.add(key)
      out.push({ kind: 'tap-target-under-44px', detail: `${name(el)} ${Math.round(w)}x${Math.round(h)}` })
    }
  }

  // 4b. Overlays (dialogs, menus, popovers, sheets) stay inside the
  // window and scroll within it when their content is taller: a short
  // window (a phone on its side, 375 px) must still reach every item.
  for (const box of document.querySelectorAll('dialog[open], [role=menu], [role=dialog], [role=listbox], .popover, .side-panel, .app-sidebar-slot, .app-navigation')) {
    if (!shown(box)) continue
    const s = getComputedStyle(box)
    if (s.position !== 'fixed' && s.position !== 'absolute' && box.tagName !== 'DIALOG') continue
    const r = box.getBoundingClientRect()
    if (r.top < -1 || r.bottom > vh + 1) out.push({ kind: 'overlay-past-window', detail: `${name(box)} ${Math.round(r.top)}..${Math.round(r.bottom)} of ${vh}` })
    // Content taller than the box must scroll inside it (or in a child).
    const scrolls = (e: Element) => /(auto|scroll)/.test(getComputedStyle(e).overflowY)
    if (box.scrollHeight > box.clientHeight + 1 && !scrolls(box)) out.push({ kind: 'overlay-cut', detail: `${name(box)} ${box.scrollHeight} > ${box.clientHeight}, not scrollable` })
  }

  // 4b1. A list box as wide as its chosen text: a min-width once let a
  // toolbar squeeze Notes' Style list to 44 px, its text gone. The
  // text is measured in the list's own font.
  const ruler = coarse ? document.createElement('canvas').getContext('2d') : null
  for (const sel of ruler ? document.querySelectorAll('select') : []) {
    if (!ruler || !shown(sel) || sel.multiple || sel.size > 1) continue
    const text = sel.selectedOptions[0]?.textContent?.trim()
    if (!text) continue
    const cs = getComputedStyle(sel)
    ruler.font = `${cs.fontStyle} ${cs.fontWeight} ${cs.fontSize} ${cs.fontFamily}`
    const need = Math.min(ruler.measureText(text).width, 80)
    if (sel.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight) < need) out.push({ kind: 'list-box-text-cut', detail: `${name(sel)} ${Math.round(sel.clientWidth)}px for “${text}”` })
  }

  // 4b2. The phone rules stay out of content laid out by someone else's
  // geometry (styles.css's list): a PDF's form fields drawn 44 px tall
  // sprawled off their places once.
  for (const el of coarse ? document.querySelectorAll(`:is(${ownLayout}) :is(input, select, textarea, button)`) : []) {
    const cs = getComputedStyle(el)
    if (cs.minHeight === '44px' || cs.borderTopWidth === '13px' || (cs.fontSize === '16px' && el.closest('.annotationLayer'))) out.push({ kind: 'phone-rule-in-own-layout', detail: `${name(el)} min-height ${cs.minHeight}, border ${cs.borderTopWidth}` })
  }

  // 4c. Bars (the header, a public page's bar, Office's bar): no control
  // lies under another one. A press on its middle must reach it (the
  // search box once lay over the app menu's button on a phone on its
  // side). The phone's open search covers the header on purpose.
  if (!document.querySelector('.search.expanded')) {
    for (const el of document.querySelectorAll('.topbar :is(button, a[href], input), .pub-bar :is(button, a[href]), .office-bar :is(button, a[href])')) {
      if (!shown(el) || el.closest('.popover, [role=menu]')) continue
      const r = el.getBoundingClientRect()
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
      // Only another part of the same bar counts: an open sheet or
      // viewer over the header is meant to cover it.
      const bar = el.closest('.topbar, .pub-bar, .office-bar')
      if (hit && hit !== el && !el.contains(hit) && hit.closest('.topbar, .pub-bar, .office-bar') === bar && !hit.closest('.popover, [role=menu]')) out.push({ kind: 'bar-control-covered', detail: `${name(el)} under ${name(hit)}` })
    }
  }

  // 5. A control that takes up room but cannot be seen: on a touch
  // screen there is no hover to bring it out.
  // Only where there is no hover (a mouse brings these out by design).
  const hoverNone = matchMedia('(hover: none)').matches
  for (const el of hoverNone ? document.querySelectorAll('button, a[href], [role=button], input[type=checkbox]') : []) {
    const r = el.getBoundingClientRect()
    if (r.width < 8 || r.height < 8 || r.bottom < 0 || r.top > vh || r.right < 0 || r.left > vw) continue
    if (el.closest('[inert], [aria-hidden="true"]')) continue
    const s = getComputedStyle(el)
    if (s.display === 'none' || s.visibility === 'hidden' || (el as HTMLInputElement).classList.contains('sr-only')) continue
    let faded = false
    for (let e: Element | null = el; e && e !== document.body; e = e.parentElement) {
      const cs = getComputedStyle(e)
      if (Number(cs.opacity) < 0.05) { faded = true; break }
      if (cs.visibility === 'hidden') { faded = false; break }
    }
    // A native box drawn by its label (a calendar's colour) is meant to be unseen.
    // A list's selection box (ui/selection) shows on a touch screen only
    // while selecting, which a press and hold or the list's Select starts
    // (decisions.md, 2026-11-25): unseen until then by design.
    if (faded && !excused(el) && !(el.matches('input') && el.closest('label')) && !el.closest('.sel-box')) out.push({ kind: 'hidden-until-hover', detail: name(el) })
  }

  // 7. The phone's layout rules (Maintainer, 2026-11-28: "fix all similar UI
  // issues", after Calendar's editor had no way back, no Save in view and
  // fields from edge to edge). Phones only: under 720 px and touched.
  const phone = coarse && vw < 720
  const label = (el: Element) => `${el.getAttribute('aria-label') ?? ''} ${el.getAttribute('title') ?? ''} ${(el as HTMLElement).innerText ?? ''}`
  // An overlay: what floats over the screen and must be left again.
  const overlays = phone ? [...document.querySelectorAll('dialog[open], [role=dialog], body *')].filter((el, i, all) => {
    if (all.indexOf(el) !== i || !shown(el)) return false
    if (el.matches('dialog[open], [role=dialog]')) return true
    // Anything fixed over nearly the whole window: a full-screen view.
    const s = getComputedStyle(el)
    if (s.position !== 'fixed') return false
    const r = el.getBoundingClientRect()
    return r.width >= vw * 0.95 && r.height >= vh * 0.85 && !el.parentElement?.closest('dialog[open], [role=dialog]')
  }) : []
  for (const box of overlays) {
    // 7a. A way out: Back, Close, Cancel or Done in it, in view.
    const r = box.getBoundingClientRect()
    const full = r.width >= vw * 0.95 && r.height >= vh * 0.85
    // A scrim behind a menu has nothing in it to press; the menu is measured.
    if (!box.querySelector('button, a[href], [role=button], input, textarea, select')) continue
    // The header's search has its Close beside the field, over the results.
    const exit = [...(box.closest('[role=search]') ?? box).querySelectorAll('button, a[href], [role=button]')].some((b) => shown(b) && /\b(back|close|cancel|done|discard|exit|leave)\b/i.test(label(b)))
    if (full && !exit && !box.matches('[role=menu], [role=listbox]')) outPush('no-way-out', `${name(box)} covers the screen with no Back, Close, Cancel or Done`)
    // 7b. The primary action in view: a sheet's or full-screen view's Save
    // is on screen without scrolling (in a bar that stays, as the editor's).
    for (const b of box.querySelectorAll('.btn-primary, button[type=submit]')) {
      if (!(b as HTMLElement).offsetParent || (b as HTMLButtonElement).disabled) continue
      if (b.closest('[hidden], details:not([open])')) continue
      const br = b.getBoundingClientRect()
      // Clipped by a scrolling box between it and the overlay.
      let clip = { top: Math.max(0, r.top), bottom: Math.min(vh, r.bottom) }
      for (let p = b.parentElement; p && p !== box.parentElement; p = p.parentElement) {
        if (/(auto|scroll|hidden)/.test(getComputedStyle(p).overflowY)) { const pr = p.getBoundingClientRect(); clip = { top: Math.max(clip.top, pr.top), bottom: Math.min(clip.bottom, pr.bottom) } }
      }
      if (br.top >= clip.bottom - 4 || br.bottom <= clip.top + 4) outPush('primary-out-of-view', `${name(b)} at ${Math.round(br.top)}..${Math.round(br.bottom)}, seen ${Math.round(clip.top)}..${Math.round(clip.bottom)} in ${name(box)}`)
    }
    // 7c. Dialogs are sheets on a phone: the full width, on the bottom edge
    // (or the whole screen, a page). A box floating in the middle is the
    // desktop's dialog.
    if (box.matches('dialog[open]') && !full) {
      if (r.left > 1 || r.right < vw - 1 || r.bottom < vh - 1 - kbNow()) outPush('dialog-not-sheet', `${name(box)} ${Math.round(r.left)},${Math.round(r.top)} ${Math.round(r.width)}x${Math.round(r.height)} of ${vw}x${vh}`)
    }
  }

  // 7d. Gutters of 16 px: a field, a button with words, a heading or a
  // line of text never nearer the window's edge than that (safe area
  // included). Full-width rows and bars carry their own padding inside;
  // what scrolls sideways in its own box is measured there.
  const gutter = 15.5
  const sideways = (el: Element) => { for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) if (/(auto|scroll)/.test(getComputedStyle(p).overflowX) && p.scrollWidth > p.clientWidth + 1) return true; return false }
  // (A search box draws its border on a wrapper round the input.)
  const textSel = 'input:not([type=checkbox]):not([type=radio]):not([type=hidden]):not([type=range]):not([type=file]), select, textarea, .btn, h1, h2, h3, p, label, .field, .search-field, .search-box'
  for (const el of phone ? document.querySelectorAll(textSel) : []) {
    if (!shown(el) || el.closest(ownLayout) || el.closest('.topbar, .search.expanded, [data-full-bleed], .ProseMirror, .md, .markdown, .pg-body, .note-sheet, .mail-body, .rpdf, .epub, .pic-stage')) continue
    // A paragraph or label is text only when it has words of its own.
    if (el.matches('p, label, h1, h2, h3') && !(el as HTMLElement).innerText?.trim()) continue
    const r = el.getBoundingClientRect()
    if (r.width > vw - 2 * gutter + 2 && el.matches('.btn')) continue
    if ((r.left < gutter && r.left > -2) || (r.right > vw - gutter && r.right < vw + 2)) {
      if (sideways(el)) continue
      // Text counts from its words (a heading that holds a full-width
      // button has its words inside the button's padding).
      let t: { left: number; right: number } = r
      // A field drawn without a border (a full-screen text editor) counts
      // from where its text starts.
      const cs = getComputedStyle(el)
      if (el.matches('textarea, input') && parseFloat(cs.borderLeftWidth) === 0) t = { left: r.left + parseFloat(cs.paddingLeft), right: r.right - parseFloat(cs.paddingRight) }
      else if (!el.matches('input, select, textarea, .field, .btn, .search-field, .search-box')) {
        t = { left: Infinity, right: -Infinity }
        const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
        for (let tn = walker.nextNode(); tn; tn = walker.nextNode()) {
          if (!tn.textContent!.trim()) continue
          const range = document.createRange(); range.selectNodeContents(tn)
          const tr = range.getBoundingClientRect()
          if (tr.width < 1) continue
          t = { left: Math.min(t.left, tr.left), right: Math.max(t.right, tr.right) }
        }
        if (t.left === Infinity) continue
      }
      if (t.left < gutter || t.right > vw - gutter) outPush('gutter-under-16px', `${name(el)} ${Math.round(t.left)}..${Math.round(t.right)} of ${vw}`)
    }
  }

  // 7e. Sizes on Fluent's type ramp, not oversized: on a phone nothing but
  // a document's own text, a large figure or a typed signature is larger
  // than a page's title (Subtitle1, 20 px), and every size is a ramp step.
  // A one-line field is not taller than a touch target needs.
  const steps = [10, 12, 14, 16, 20, 24, 28, 32, 40, 68]
  const content = '.ProseMirror, .md, .markdown, .pg-body, .note-sheet, .mail-body, .rpdf, .epub, .textLayer, .annotationLayer, .excalidraw, .ed-stage, [data-own-layout], .ty-pages, .cm-editor, svg, canvas, code, pre, kbd, .sig-face'
  const typeSeen = new Set<string>()
  const typeAllowed = largeTypeAllowed.join(', ')
  for (const el of phone ? document.querySelectorAll('body *') : []) {
    if (!el.firstChild || ![...el.childNodes].some((n) => n.nodeType === 3 && n.textContent!.trim())) continue
    if (!shown(el) || el.closest(content)) continue
    const size = parseFloat(getComputedStyle(el).fontSize)
    // The signed-out designs keep their own type (lint-tokens.mjs lists them).
    if (el.closest('.sx')) continue
    if (size > 20.5 && typeAllowed && el.closest(typeAllowed)) continue
    const key = `${name(el).slice(0, 40)}|${size}`
    if (typeSeen.has(key)) continue
    if (size > 20.5) { typeSeen.add(key); outPush('type-oversized', `${name(el)} ${size}px`) }
    else if (!steps.some((s) => Math.abs(s - size) < 0.6)) { typeSeen.add(key); outPush('type-off-ramp', `${name(el)} ${size}px`) }
  }
  for (const el of phone ? document.querySelectorAll('input:not([type=checkbox]):not([type=radio]):not([type=range]):not([type=color]):not([type=file]), select:not([multiple])') : []) {
    if (!shown(el) || el.closest(ownLayout)) continue
    const r = el.getBoundingClientRect()
    if (r.height > 52.5) outPush('field-oversized', `${name(el)} ${Math.round(r.height)}px tall`)
  }

  // 7f. What cannot be changed does not look as if it can: a read-only
  // text field, or a switched-off one holding a value, is shown as text
  // (or carries a Copy beside it).
  for (const el of phone ? document.querySelectorAll<HTMLInputElement>('input[readonly]:not([type=checkbox]):not([type=radio]), textarea[readonly], input:disabled:not([type=checkbox]):not([type=radio]):not([type=range]):not([type=button]):not([type=submit]):not([type=date]):not([type=time]):not([type=datetime-local]), textarea:disabled') : []) {
    if (!shown(el) || el.closest(ownLayout) || el.type === 'hidden') continue
    // A switched-off field that holds a value is content (a username that
    // cannot change); an empty one waits on another choice.
    if (el.disabled && !el.value) continue
    const s = getComputedStyle(el)
    if (parseFloat(s.borderTopWidth) + parseFloat(s.borderBottomWidth) < 1 && s.backgroundColor === getComputedStyle(el.parentElement!).backgroundColor) continue
    const copy = el.closest('.field, .field-row, .stack > *, div')?.querySelector('button')
    if (copy && /copy|show|open/i.test(label(copy))) continue
    outPush('read-only-looks-editable', name(el))
  }

  // 7g. Words never lie on other words, and a line of text is never
  // squeezed to a letter or two per line (Teams once drew a team's name
  // one letter per line beside its buttons; Files' Recent once drew each
  // file's folder over the next file's name). A text is measured at the
  // middle of each of its first lines: what is drawn there must be the
  // text itself, not another element's words.
  const ownText = (el: Element) => [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent!.trim())
  // (Events in a day's grid share their hours side by side, overlapping by design.)
  const textSkip = '.annotationLayer, .textLayer, .excalidraw, .ed-stage, [data-own-layout], canvas, svg, .ProseMirror, .cm-editor, .ty-pages, .rpdf, .epub, [aria-hidden="true"], [inert], .sr-only, .ev-block'
  const overlapSeen = new Set<string>()
  const layers = new Map<Element, Element | null>()
  // The nearest box that floats (fixed, sticky, a dialog, a menu): what a text lies in.
  const layerOf = (e: Element): Element | null => {
    if (layers.has(e)) return layers.get(e)!
    const pos = getComputedStyle(e).position
    const p = e.matches('dialog[open], [role=dialog], [role=menu], .popover') || pos === 'fixed' || pos === 'sticky' ? e : e.parentElement ? layerOf(e.parentElement) : null
    layers.set(e, p)
    return p
  }
  for (const el of document.querySelectorAll('body *')) {
    if (!ownText(el) || !shown(el) || el.closest(textSkip)) continue
    for (const n of el.childNodes) {
      if (n.nodeType !== 3 || !n.textContent!.trim()) continue
      const range = document.createRange(); range.selectNodeContents(n)
      // A line cut short by an ellipsis reports its whole length: what
      // shows is what lies inside its own box.
      const own = getComputedStyle(el).overflowX !== 'visible' ? el.getBoundingClientRect() : null
      const rects = [...range.getClientRects()].map((q) => own ? new DOMRect(q.left, q.top, Math.max(0, Math.min(q.right, own.right) - q.left), q.height) : q)
        .filter((r) => r.width > 4 && r.height > 4).slice(0, 2)
      for (const r of rects) {
        const x = r.left + Math.min(r.width / 2, 12), y = r.top + r.height / 2
        if (x < 0 || y < 0 || x > vw || y > vh) continue
        // Scrolled out of its own box (a list under its footer), or past
        // the text's own clip (a snippet held to two lines by
        // line-clamp keeps the later lines' boxes below it, hidden): not
        // drawn there. The text's own box counts, not only its parents'.
        let clipped = false
        for (let a: Element | null = el; a && a !== document.body; a = a.parentElement) {
          if (getComputedStyle(a).overflowY === 'visible' && getComputedStyle(a).overflowX === 'visible') continue
          const ar = a.getBoundingClientRect()
          if (x < ar.left || x > ar.right || y < ar.top || y > ar.bottom) { clipped = true; break }
        }
        if (clipped) continue
        const hit = document.elementFromPoint(x, y)
        if (!hit || hit === el || el.contains(hit) || hit.contains(el)) continue
        // Only words in the same layer: a pane, drawer or dialog over the
        // page covers the page's words by design.
        if (!ownText(hit) || hit.closest(textSkip) || layerOf(hit) !== layerOf(el)) continue
        // Only when the other element's words are really there, over a
        // good part of these (a line cut short by an ellipsis reports its
        // whole length, so a touch at its end is not an overlap).
        let words = false
        for (const m of hit.childNodes) {
          if (m.nodeType !== 3 || !m.textContent!.trim()) continue
          const rr = document.createRange(); rr.selectNodeContents(m)
          for (const q of rr.getClientRects()) {
            if (!(q.left <= x && q.right >= x && q.top <= y && q.bottom >= y)) continue
            const w = Math.min(q.right, r.right) - Math.max(q.left, r.left), h = Math.min(q.bottom, r.bottom) - Math.max(q.top, r.top)
            if (w > 0 && h > 0 && w * h > 0.3 * Math.min(q.width * q.height, r.width * r.height)) words = true
          }
        }
        const key = `${name(el)}|${name(hit)}`
        if (words && !overlapSeen.has(key)) { overlapSeen.add(key); outPush('text-overlap', `${name(el)} under ${name(hit)}`) }
      }
    }
    // Crushed: a long text in a box a few letters wide, many lines tall.
    const r = el.getBoundingClientRect()
    const text = (el as HTMLElement).innerText?.trim() ?? ''
    const lh = parseFloat(getComputedStyle(el).lineHeight) || parseFloat(getComputedStyle(el).fontSize) * 1.3
    if (text.length >= 12 && r.width < 64 && r.height > lh * 3.5) outPush('text-crushed', `${name(el)} ${Math.round(r.width)}x${Math.round(r.height)}`)
  }

  // 7j. Words stand in the middle of what they name. The touch rules' 44 px
  // minimum left a link's name at the top of its box, a gap under it (a
  // booking page's title, 2026-12-22); as a min-width it also lets a row
  // shrink a button below its words (Home's chips, whose words ran over
  // their right edge). And what is placed in a column stays in it: at
  // 44 px a week's events lay over the next day, and the calendar's small
  // month lost its Saturdays past the drawer's edge.
  if (phone) {
    for (const el of document.querySelectorAll<HTMLElement>('button, a[href], [role=tab], [role=button]')) {
      if (el.children.length || !shown(el) || el.closest(textSkip) || getComputedStyle(el).display === 'inline') continue
      const cs = getComputedStyle(el), r = el.getBoundingClientRect()
      const range = document.createRange(); range.selectNodeContents(el)
      const w = range.getBoundingClientRect()
      if (!w.width || !w.height || w.height > r.height) continue
      const down = (w.top + w.bottom - r.top - r.bottom) / 2
      if (Math.abs(down) > 6 && !el.closest('.empty')) outPush('words-off-centre', `${name(el)} ${Math.round(down)}px down`)
      if (cs.overflowX === 'visible' && w.right > r.right - parseFloat(cs.paddingRight) + 3) outPush('words-off-centre', `${name(el)} ${Math.round(w.right - r.right + parseFloat(cs.paddingRight))}px past its padding`)
    }
    for (const el of document.querySelectorAll<HTMLElement>('.ev-block, .mini-grid button')) {
      const box = el.closest('.mini') ?? el.parentElement!
      if (shown(el) && el.getBoundingClientRect().right > box.getBoundingClientRect().right + 2) outPush('past-its-column', name(el))
    }
  }

  // 7i. The header's name of the open app is whole, never cut mid-word
  // ("Setting" at 320 px beside search, the Copilot, the bell and the
  // account): shell/CurrentApp.tsx steps down until it fits. A name held to one line by an ellipsis is wider inside
  // than its box.
  if (phone) {
    for (const el of document.querySelectorAll('.topbar-current')) {
      if (shown(el) && el.scrollWidth > el.clientWidth + 1) outPush('title-cut', `${name(el)} ${el.scrollWidth} > ${el.clientWidth}`)
    }
  }

  // 7h. A row's content stays above its divider: a list's row with a
  // line at its foot never has a chip or a second line drawn over that
  // line (Files' owner chip under a shared folder's name crossed it on
  // phones, 2026-11-29). What is placed on purpose (positioned, a menu)
  // or clipped by a box inside the row is not the row's flow.
  if (phone) for (const row of document.querySelectorAll('[role=row], [role=listitem], li, tr')) {
    if (!shown(row) || row.closest(textSkip)) continue
    const rs = getComputedStyle(row)
    const foot = parseFloat(rs.borderBottomWidth)
    if (!(foot >= 1) || rs.borderBottomStyle === 'none' || rs.overflowY !== 'visible') continue
    const line = row.getBoundingClientRect().bottom - foot
    const placed = (el: Element) => {
      for (let e: Element | null = el; e && e !== row; e = e.parentElement) {
        const cs = getComputedStyle(e)
        if (cs.position === 'absolute' || cs.position === 'fixed' || e.matches('.popover, [role=menu], dialog')) return true
        if (e !== el && (cs.overflowY !== 'visible' || cs.overflowX !== 'visible') && e.getBoundingClientRect().bottom <= line + 1) return true
      }
      return false
    }
    for (const el of row.querySelectorAll('*')) {
      if (!shown(el)) continue
      const r = el.getBoundingClientRect()
      if (r.width < 1 || r.height < 1 || r.bottom <= line + 1 || r.top >= line || placed(el)) continue
      outPush('crosses-divider', `${name(el)} ${Math.round(r.bottom - line)}px past ${name(row)}`)
      break
    }
  }

  // 6. Heights in plain vh (Safari's toolbar is not in them). A rule
  // written with a dvh/svh fallback pair keeps only its last valid
  // declaration in the CSSOM, so a vh seen here is a vh in use.
  const vhSeen = new Set<string>()
  const walk = (rules: CSSRuleList, sheet: string) => {
    for (const rule of rules) {
      if ('cssRules' in rule && (rule as CSSGroupingRule).cssRules) walk((rule as CSSGroupingRule).cssRules, sheet)
      if (!(rule instanceof CSSStyleRule)) continue
      for (const prop of ['height', 'min-height', 'max-height', 'top', 'bottom', 'inset', 'padding-top', 'padding-bottom']) {
        const v = rule.style.getPropertyValue(prop)
        if (/(^|[\s(*+-])[\d.]+vh\b/.test(v) && !vhSeen.has(rule.selectorText + prop)) {
          vhSeen.add(rule.selectorText + prop)
          out.push({ kind: 'plain-vh', detail: `${rule.selectorText} { ${prop}: ${v} } in ${sheet}` })
        }
      }
      // Custom properties (--frame-h) carry heights too.
      for (let i = 0; i < rule.style.length; i++) {
        const p = rule.style[i]
        if (!p.startsWith('--')) continue
        const v = rule.style.getPropertyValue(p)
        if (/(^|[\s(*+-])[\d.]+vh\b/.test(v) && !vhSeen.has(rule.selectorText + p) && p !== '--dvh') {
          vhSeen.add(rule.selectorText + p)
          out.push({ kind: 'plain-vh', detail: `${rule.selectorText} { ${p}: ${v} } in ${sheet}` })
        }
      }
    }
  }
  for (const sheet of document.styleSheets) {
    try { walk(sheet.cssRules, (sheet.href ?? 'inline').replace(location.origin, '')) } catch { /* cross-origin sheet */ }
  }
  return out
}

/**
 * Focuses each visible text field in turn and checks the page did not zoom
 * (visualViewport.scale) or move sideways. Playwright's WebKit does not
 * zoom on focus as iOS Safari does, so this is a guard against layout
 * jumps on focus; the 16 px rule above is what prevents the zoom itself.
 */
async function focusEach(page: Page): Promise<{ kind: string; detail: string }[]> {
  return page.evaluate(async () => {
    const out: { kind: string; detail: string }[] = []
    const fields = [...document.querySelectorAll<HTMLElement>('input:not([type=checkbox]):not([type=radio]):not([type=range]):not([type=file]):not([type=hidden]):not([type=color]):not([type=date]):not([type=time]):not([type=datetime-local]), textarea, [contenteditable=true], [contenteditable=""]')]
      .filter((el) => { const r = el.getBoundingClientRect(); return r.width > 2 && r.height > 2 && r.top < innerHeight && r.bottom > 0 && !(el as HTMLInputElement).disabled && !el.closest('[inert], [aria-hidden="true"]') })
      .slice(0, 8)
    const frame = () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    const before = document.activeElement as HTMLElement | null
    for (const el of fields) {
      const scale = visualViewport?.scale ?? 1
      const sx = scrollX
      const sw = document.documentElement.scrollWidth
      el.focus()
      await frame()
      const now = visualViewport?.scale ?? 1
      const label = el.getAttribute('aria-label') || (el as HTMLInputElement).placeholder || el.tagName.toLowerCase()
      if (Math.abs(now - scale) > 0.01) out.push({ kind: 'focus-zooms', detail: `${label}: scale ${scale} -> ${now}` })
      if (Math.abs(scrollX - sx) > 1 || document.documentElement.scrollWidth > Math.max(sw, document.documentElement.clientWidth) + 1) out.push({ kind: 'focus-shifts-layout', detail: `${label}: scrollX ${sx} -> ${scrollX}, width ${sw} -> ${document.documentElement.scrollWidth}` })
      el.blur()
    }
    before?.focus?.({ preventScroll: true })
    return out
  })
}

/**
 * The notch, the home indicator and the keyboard, simulated: Playwright's
 * WebKit reports no safe-area insets and has no keyboard, so the audit
 * gives the tokens what an iPhone 15 gives them (--safe-top 47 px,
 * --safe-bottom 34 px; lib/viewport.ts's --kb at 45% of the window while a field
 * could be focused) and checks that nothing which stays on screen (fixed
 * or sticky, not scrolled away) lies under them. A rule that reads
 * env(safe-area-inset-*) itself instead of the tokens escapes this, so
 * lint-mobile refuses that outside styles.css.
 */
async function insetsAndKeyboard(page: Page): Promise<{ kind: string; detail: string }[]> {
  if (!(page.viewportSize()!.width < 720)) return []
  const run = (kb: number) => page.evaluate(async ({ kb }) => {
    const out: { kind: string; detail: string }[] = []
    if (!matchMedia('(pointer: coarse)').matches) return out
    const root = document.documentElement
    const before = root.style.getPropertyValue('--kb')
    // A walk that simulates the insets from the start (simulateInsets)
    // keeps them; otherwise they are given for this measuring only.
    const kept = root.style.getPropertyValue('--safe-top') === '47px'
    root.style.setProperty('--safe-top', '47px')
    root.style.setProperty('--safe-bottom', '34px')
    if (kb) root.style.setProperty('--kb', `${kb}px`)
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    const vh = innerHeight
    const vw = root.clientWidth
    try {
      const floor = vh - (kb || 34)
      for (const el of document.querySelectorAll('button, a[href], [role=button], [role=tab], input:not([type=hidden]), select, textarea')) {
        const r = el.getBoundingClientRect()
        if (r.width < 2 || r.height < 2 || r.bottom < 0 || r.top > vh || r.right < 0 || r.left > vw) continue
        if (el.closest('[inert], [aria-hidden="true"], .annotationLayer, .textLayer, .excalidraw, .ed-stage, [data-own-layout]')) continue
        const st = getComputedStyle(el)
        if (st.visibility === 'hidden' || Number(st.opacity) < 0.05) continue
        // What shows of it: its box cut by every box that clips it. Only
        // what stays put counts (inside something fixed or sticky); what
        // a box can still scroll into the clear is the person's to scroll.
        let top = r.top, bottom = r.bottom, stays = false, foot = false, down = false, up = false
        for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
          const cs = getComputedStyle(p)
          if (cs.overflowY !== 'visible') { const pr = p.getBoundingClientRect(); top = Math.max(top, pr.top); bottom = Math.min(bottom, pr.bottom) }
          if (/(auto|scroll)/.test(cs.overflowY) && p.scrollHeight > p.clientHeight + 1) {
            if (p.scrollTop + p.clientHeight < p.scrollHeight - 1) down = true
            if (p.scrollTop > 0) up = true
          }
          // What only sticks to the top is at the foot of the window as
          // any line of the page is: it scrolls clear of a keyboard.
          if (cs.position === 'fixed' || cs.position === 'sticky') { stays = true; foot = cs.position === 'fixed' || cs.bottom !== 'auto'; break }
        }
        if (bottom - top < 2) continue
        const n = `${el.tagName.toLowerCase()} "${(el.getAttribute('aria-label') || (el as HTMLElement).innerText || '').trim().slice(0, 30)}"`
        // The top of a page that is not scrolled cannot be scrolled out
        // from under the notch either: what lies there is under it.
        if (top < 47 - 0.5 && !up && (stays || scrollY === 0)) out.push({ kind: 'under-notch', detail: `${n} top ${Math.round(top)}` })
        if (!foot) continue
        // A field counts when it is hidden, not when its foot is: a tall
        // text box scrolls its caret into view itself.
        const field = el.matches('input, textarea, select')
        if ((field ? top > floor - 20 : bottom > floor + 0.5) && !down) out.push({ kind: kb ? 'under-keyboard' : 'under-home-indicator', detail: `${n} bottom ${Math.round(bottom)} > ${floor}` })
      }
    } finally {
      if (!kept) {
        root.style.removeProperty('--safe-top')
        root.style.removeProperty('--safe-bottom')
      }
      if (kb) { if (before) root.style.setProperty('--kb', before); else root.style.removeProperty('--kb') }
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    }
    return out
  }, { kb })
  const found = await run(0)
  // The keyboard comes up only over a screen with a field to type in.
  // (Not while a menu is open: focus is in the menu, and the keyboard is down.)
  const menu = await page.locator('[role=menu]:visible').count().catch(() => 0)
  // Fields behind a modal dialog cannot take the focus: only its own count.
  const modal = page.locator('dialog:modal').last()
  const over = await modal.count().catch(() => 0) ? modal : page.locator('body')
  const typing = menu ? 0 : await over.locator('input:not([type=checkbox]):not([type=radio]):not([type=hidden]):not([type=range]):not([type=file]):visible, textarea:visible, [contenteditable=true]:visible').count().catch(() => 0)
  // An iPhone's keyboard with its suggestions bar: about 45% of the window.
  if (typing) found.push(...await run(Math.round(page.viewportSize()!.height * 0.45)))
  return found
}

/**
 * simulateInsets gives every page of a walk on a phone an iPhone 15's
 * safe areas from its first paint, as a real one has them: what script
 * places once (a row's menu, kept clear of the home indicator by
 * ui/rowmenu.tsx's edges) is then placed with them, and the walk's
 * pictures show the room they take.
 */
export async function simulateInsets(page: Page) {
  if (!(page.viewportSize()!.width < 720)) return
  await page.addInitScript(() => {
    // On the parsed page's own <html> (the one there when this runs is
    // replaced), and asked then: media queries answer "fine" this early.
    const set = () => {
      if (!matchMedia('(pointer: coarse)').matches) return
      document.documentElement.style.setProperty('--safe-top', '47px')
      document.documentElement.style.setProperty('--safe-bottom', '34px')
    }
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', set)
    else set()
  })
}

/**
 * Text against what it stands on, in either theme: WCAG's 4.5:1 for body
 * text, 3:1 for large text (24 px, or 18.66 px bold). In dark, also a
 * light surface (a white box) left in a dark screen. Text over a picture,
 * a document's own pages and disabled controls are left out.
 */
async function colours(page: Page, dark: boolean): Promise<{ kind: string; detail: string }[]> {
  return page.evaluate(({ dark }) => {
    const out: { kind: string; detail: string }[] = []
    const vw = document.documentElement.clientWidth, vh = innerHeight
    // rgb()/rgba() in 0..255; color(srgb ...) (what color-mix() computes to) in 0..1.
    const parse = (c: string) => { const v = (c.match(/[\d.]+/g) ?? []).map(Number); return c.startsWith('color(') ? [...v.slice(0, 3).map((x) => x * 255), ...v.slice(3)] : v }
    const lum = (c: number[]) => { const f = (v: number) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }; return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]) }
    const skip = '.annotationLayer, .textLayer, .excalidraw, .ed-stage, [data-own-layout], .rpdf, .epub, .pic-stage, .mail-body, canvas, svg, img, video, .ty-pages, [aria-hidden="true"], [inert], .cm-editor, .pdf-page, .page'
    const behind = (el: Element) => {
      // Text drawn over a picture (a video's length on its tile) has the picture behind it.
      for (let e: Element | null = el.parentElement, i = 0; e && i < 2; e = e.parentElement, i++) if (e.querySelector('img, video, canvas, picture')) return null
      for (let e: Element | null = el; e; e = e.parentElement) {
        const cs = getComputedStyle(e)
        if (cs.backgroundImage !== 'none' && !/gradient/.test(cs.backgroundImage) && e !== document.documentElement) return null
        const c = parse(cs.backgroundColor)
        if (c.length >= 3 && (c[3] ?? 1) > 0.9) return c
      }
      return dark ? [0, 0, 0] : [255, 255, 255]
    }
    const seen = new Set<string>()
    let count = 0
    for (const el of document.querySelectorAll('body *')) {
      if (count > 600) break
      if (![...el.childNodes].some((n) => n.nodeType === 3 && n.textContent!.trim())) continue
      const r = el.getBoundingClientRect()
      if (r.width < 2 || r.height < 2 || r.bottom < 0 || r.top > vh || r.right < 0 || r.left > vw) continue
      if (el.closest(skip) || el.closest(':disabled, [aria-disabled=true]')) continue
      const cs = getComputedStyle(el)
      if (cs.visibility === 'hidden') continue
      let faded = false
      for (let e: Element | null = el; e; e = e.parentElement) if (Number(getComputedStyle(e).opacity) < 0.99) { faded = true; break }
      if (faded) continue
      count++
      const bg = behind(el)
      if (!bg) continue
      const fg = parse(cs.color)
      if ((fg[3] ?? 1) < 0.99) continue
      const [a, b] = [lum(fg), lum(bg)].sort((x, y) => y - x)
      const ratio = (a + 0.05) / (b + 0.05)
      const size = parseFloat(cs.fontSize), bold = Number(cs.fontWeight) >= 700
      // The brand's bars hold the theme's colour at 3:1 by design (its
      // name and icons are large: internal/theming PaletteOf).
      const need = size >= 24 || (bold && size >= 18.66) || el.closest('.topbar, .pub-bar') ? 3 : 4.5
      const text = (el as HTMLElement).innerText.trim().slice(0, 30).replace(/\s+/g, ' ')
      if (ratio < need - 0.05 && !seen.has(text)) { seen.add(text); out.push({ kind: dark ? 'dark-low-contrast' : 'low-contrast', detail: `"${text}" ${ratio.toFixed(2)}:1 (${cs.color} on rgb(${bg.slice(0, 3).join(', ')}))` }) }
    }
    // A light box in the dark theme (a surface that kept its light colour).
    if (dark) for (const el of document.querySelectorAll('body *')) {
      const r = el.getBoundingClientRect()
      if (r.width < 40 || r.height < 24 || r.bottom < 0 || r.top > vh) continue
      // A document's own page is paper (the signing page, the reader's in
      // its reading theme).
      // A colour to choose or show is its own colour (a swatch: a box
      // with nothing in it).
      if (el.closest(skip) || el.closest('.sign-page, .reader-scroll, [role=radio], [class*=color], [class*=colour]')) continue
      if (!el.childElementCount && !el.textContent?.trim()) continue
      const c = parse(getComputedStyle(el).backgroundColor)
      if (c.length >= 3 && (c[3] ?? 1) > 0.9 && lum(c) > 0.5) {
        const k = `${el.tagName}.${el.className}`
        if (seen.has(k)) continue
        seen.add(k)
        out.push({ kind: 'dark-light-surface', detail: `${el.tagName.toLowerCase()}.${String(el.className).split(/\s+/).slice(0, 2).join('.')} rgb(${c.slice(0, 3).join(', ')}) ${Math.round(r.width)}x${Math.round(r.height)}` })
      }
    }
    return out
  }, { dark })
}

/** Waits until the page's transitions (not endless animations, as a
 *  spinner's) are over: none running in three looks in a row, two frames
 *  apart, as a busy machine may start one late (Forms' buttons read white
 *  in the dark, 1% into their fade). At most five seconds. */
async function settle(page: Page) {
  await page.evaluate(async () => {
    const until = performance.now() + 5000
    for (let still = 0; still < 3 && performance.now() < until;) {
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
      still = document.getAnimations().some((a) => a instanceof CSSTransition && a.playState === 'running') ? 0 : still + 1
    }
  })
}

let n = 0
const vhReported = new Map<string, Set<string>>()

/**
 * audit takes the step's screenshot (auditDir/<project>/<n>-<name>.png),
 * measures it, writes the findings to findings-<project>.jsonl and returns
 * them. focus: also focus each field (off for steps where focusing would
 * open something, as a search box's suggestions).
 */
/** Only the bar checks (4c) at the current size: the header sweep across widths. */
export async function barFaults(page: Page): Promise<string[]> {
  return (await measure(page, [])).filter((f) => f.kind === 'bar-control-covered' || f.kind === 'page-scrolls-sideways').map((f) => `${f.kind}: ${f.detail}`)
}

export async function audit(page: Page, info: TestInfo, name: string, opts: { focus?: boolean; full?: boolean; dark?: boolean } = {}): Promise<Finding[]> {
  await page.waitForLoadState('networkidle', { timeout: 3_000 }).catch(() => {})
  await page.waitForTimeout(200)
  const dir = `${auditDir}/${info.project.name}`
  mkdirSync(dir, { recursive: true })
  const step = `${String(++n).padStart(3, '0')}-${name}`
  // A long screenshot on a busy server may take more than an action's ten seconds.
  await page.screenshot({ path: `${dir}/${step}.png`, fullPage: opts.full ?? false, timeout: 45_000 })
  const found = await measure(page, smallTargetAllowed.map((a) => a.selector))
  if (opts.focus !== false) found.push(...await focusEach(page))
  found.push(...await insetsAndKeyboard(page))
  found.push(...await colours(page, false))
  // The same screen in the dark theme: its picture beside the light one,
  // and its colours measured. An account with a theme of its own
  // (data-theme) keeps it, so the pass is for the system's choice only.
  if (opts.dark !== false && ['', 'system'].includes(await page.evaluate(() => document.documentElement.dataset.theme ?? ''))) {
    await page.emulateMedia({ colorScheme: 'dark' })
    // Colours fade between themes (a button's background transition): the
    // picture and the measuring wait until the fades are over, or a
    // button caught halfway reads as a light box in the dark.
    await settle(page)
    await page.screenshot({ path: `${dir}/${step}-dark.png`, fullPage: opts.full ?? false, timeout: 45_000 })
    found.push(...(await colours(page, true)))
    await page.emulateMedia({ colorScheme: 'light' })
    await settle(page)
  }
  // A stylesheet's plain vh is named once per run, not on every screen.
  const seen = vhReported.get(info.project.name) ?? new Set<string>()
  vhReported.set(info.project.name, seen)
  const out = found.filter((f) => f.kind !== 'plain-vh' || (!seen.has(f.detail) && seen.add(f.detail))).map((f) => ({ step, ...f }))
  for (const f of out) appendFileSync(`${auditDir}/findings-${info.project.name}.jsonl`, JSON.stringify(f) + '\n')
  return out
}
