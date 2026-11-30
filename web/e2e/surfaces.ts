// The surface rule as a check (AGENTS.md, "Surfaces"; docs/design.md,
// "Surfaces"): every side panel, navigation column, dialog, sheet, menu,
// popover and card stands on an opaque neutral colour, never on the
// page's background, a gradient, a translucent tint or the primary colour.
//
// Surfaces are found by their kind (data-surface, which the shared
// components in web/src/ui and the shell carry, so a new screen built from
// them is checked without a line here) and by the shared classes screens
// use directly (.card, .popover). For each one visible, the computed
// styles are read from it up the tree to the first element that paints a
// colour: that colour must be opaque and neutral, and no element on the
// way (itself included) may paint a gradient or picture or blur what is
// behind it. Reaching <body> or <html> first means the surface shows the
// page through it, which is the fault the rule exists for.
import { expect, type Page } from '@playwright/test'

// The selectors of everything that must be a solid surface.
export const surfaceSelector = '[data-surface], .card, .popover, dialog[open]'

// solidSurfaceFaults lists, for the page as it is now, every visible
// surface that breaks the rule, with why ("" when all are solid). It also
// checks the signed-in page itself is a plain neutral colour.
export async function solidSurfaceFaults(page: Page): Promise<string[]> {
  return page.evaluate((sel) => {
    // rgba parses a computed colour ("rgb(1 2 3)", "rgba(1, 2, 3, 0.5)").
    const rgba = (c: string) => {
      const n = c.match(/[\d.]+/g)?.map(Number) ?? [0, 0, 0, 0]
      return { r: n[0], g: n[1], b: n[2], a: n.length > 3 ? n[3] : 1 }
    }
    // A tint of the primary colour has chroma; Hearth's neutrals have
    // none (a little room for rounding in colour-mix).
    const chroma = (c: { r: number; g: number; b: number }) => Math.max(c.r, c.g, c.b) - Math.min(c.r, c.g, c.b)
    const root = getComputedStyle(document.documentElement)
    const probe = document.createElement('i')
    document.body.append(probe)
    const resolve = (v: string) => { probe.style.color = v; return rgba(getComputedStyle(probe).color) }
    const brand = resolve(root.getPropertyValue('--brand'))
    const accent = resolve(root.getPropertyValue('--accent'))
    probe.remove()
    const near = (x: { r: number; g: number; b: number }, y: { r: number; g: number; b: number }) => Math.abs(x.r - y.r) + Math.abs(x.g - y.g) + Math.abs(x.b - y.b) < 40
    const name = (el: Element) => {
      const kind = el.getAttribute('data-surface')
      const label = el.getAttribute('aria-label')
      return `${el.tagName.toLowerCase()}${kind ? `[${kind}]` : ''}.${[...el.classList].join('.')}${label ? ` "${label}"` : ''}`
    }
    const faults: string[] = []
    const body = getComputedStyle(document.body)
    if (body.backgroundImage !== 'none') faults.push(`the page paints ${body.backgroundImage.slice(0, 40)}`)
    if (chroma(rgba(body.backgroundColor)) > 6) faults.push(`the page is ${body.backgroundColor}, not neutral`)
    for (const el of document.querySelectorAll(sel)) {
      const box = el.getBoundingClientRect()
      if (box.width < 2 || box.height < 2 || getComputedStyle(el).visibility === 'hidden') continue
      let fault = ''
      for (let at: Element | null = el; at; at = at.parentElement) {
        if (at === document.body || at === document.documentElement) { fault = 'shows the page through it'; break }
        const s = getComputedStyle(at)
        if (s.backgroundImage !== 'none') { fault = `${at === el ? 'paints' : `stands on ${name(at)} painting`} ${s.backgroundImage.slice(0, 40)}`; break }
        if (s.backdropFilter && s.backdropFilter !== 'none') { fault = `${at === el ? '' : `stands on ${name(at)}, which `}blurs what is behind (translucent)`; break }
        const c = rgba(s.backgroundColor)
        if (c.a === 0) continue
        if (c.a < 1) fault = `${at === el ? 'is' : `stands on ${name(at)}, which is`} translucent (${s.backgroundColor})`
        else if (near(c, brand) || near(c, accent)) fault = `${at === el ? 'is' : `stands on ${name(at)}, which is`} the primary colour (${s.backgroundColor})`
        else if (chroma(c) > 6) fault = `${at === el ? 'is' : `stands on ${name(at)}, which is`} tinted (${s.backgroundColor})`
        break
      }
      if (fault) faults.push(`${name(el)}: ${fault}`)
    }
    return faults
  }, surfaceSelector)
}

// expectSolidSurfaces records the faults on the page now; the test fails
// at its end with every screen's list, not only the first screen's.
export async function expectSolidSurfaces(page: Page, where: string) {
  expect.soft(await solidSurfaceFaults(page), where).toEqual([])
}
