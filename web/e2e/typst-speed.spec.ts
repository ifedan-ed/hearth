// The Typst preview's speed budgets (docs/performance.md, "Typst
// documents"), as tests that fail:
//
//   - opening a .typ file to its first page drawn: cold (nothing cached:
//     the compiler's WebAssembly and the fonts are fetched) and warm (a
//     new worker starts with the WebAssembly the first one compiled, and
//     fetches none);
//   - a key typed in a 20-page document to the page under it redrawn;
//   - typing: the keys themselves make React render nothing but the
//     Typst screen's own parts (the Files list, header and shell never),
//     and less than one render per key (compiles are coalesced).
//
// Timed inside the page from the click or key to the page's canvas
// holding the new picture; medians of several runs; the budgets stretch
// with the shared calibration (budget.ts) on a slower machine.
import { expect, test, type Page } from '@playwright/test'
import { calibrate, fmt, median } from './budget'
import { countReactCommits, reactCommits } from './cpu'
import { api, isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'

const COLD_MS = 6000
const WARM_MS = 1200
const KEY_MS = 350

// The 20-page document of the budgets.
const twenty = '#set page(paper: "a4")\n#set text(font: "Libertinus Serif", size: 11pt)\n' +
  Array.from({ length: 20 }, (_, i) => `= Section ${i + 1}\n#lorem(380)\n$ integral_0^1 x^${i + 1} dif x $\n#pagebreak(weak: true)\n`).join('')

// openTimed clicks a file and resolves with the time until its first page
// is drawn.
async function openTimed(page: Page, name: string): Promise<number> {
  await page.evaluate(() => {
    const w = window as unknown as { __tyStart: number; __tyDone: Promise<number> }
    w.__tyDone = new Promise((ok) => {
      const mo = new MutationObserver(() => {
        const c = document.querySelector('.ty-page[data-drawn]')
        if (c) { mo.disconnect(); ok(performance.now()) }
      })
      mo.observe(document.body, { subtree: true, attributes: true, attributeFilter: ['data-drawn'], childList: true })
    })
    addEventListener('click', () => { w.__tyStart = performance.now() }, { capture: true, once: true })
  })
  await page.getByRole('button', { name, exact: true }).click()
  return page.evaluate(async () => {
    const w = window as unknown as { __tyStart: number; __tyDone: Promise<number> }
    return (await w.__tyDone) - w.__tyStart
  })
}

test('opening, typing and the preview hold their budgets', async ({ browser, baseURL }, info) => {
  test.skip(isPhone(info), 'the budgets are held on the desktop; the phone runs the walkthrough')
  test.setTimeout(300_000)
  const name = unique(info, 'tys')
  await makeUser(baseURL!, name)
  // Cold: a fresh browser context, nothing in its cache.
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
  const page = await ctx.newPage()
  await countReactCommits(page)
  await signIn(page, name, password)
  await signedIn(page)
  const { factor, ms } = await calibrate(page)
  const a = await api(baseURL!, name, password)
  await a.call('PUT', '/files/content?path=' + encodeURIComponent('/twenty.typ'), twenty)
  await a.call('PUT', '/files/content?path=' + encodeURIComponent('/one.typ'), '= One page\n#lorem(200)')
  await a.dispose()
  await page.goto('/files')

  const cold = await openTimed(page, 'one.typ')
  await page.keyboard.press('Escape')
  // A warm open's worker is given the compiled WebAssembly (preview.ts):
  // it fetches and compiles none of it again, in any engine.
  const wasm: string[] = []
  page.on('request', (r) => { if (r.url().endsWith('.wasm')) wasm.push(r.url()) })
  const warm: number[] = []
  for (let i = 0; i < 5; i++) {
    warm.push(await openTimed(page, 'one.typ'))
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog')).toHaveCount(0)
  }
  console.log(`typst open: cold ${Math.round(cold)} ms, warm ${fmt(warm)} (calibration ${ms.toFixed(1)} ms, budgets x${factor.toFixed(2)})`)
  expect(wasm, 'WebAssembly fetched again by a warm open').toEqual([])
  expect(cold).toBeLessThan(COLD_MS * factor)
  expect(median(warm)).toBeLessThan(WARM_MS * factor)

  // A key in the 20-page document to its page redrawn.
  await openTimed(page, 'twenty.typ')
  const v = page.getByRole('dialog', { name: 'twenty.typ' })
  await v.getByRole('button', { name: 'Edit' }).click()
  const editor = v.getByRole('textbox', { name: 'Typst source' })
  await expect(editor).toBeVisible()
  await expect.poll(() => page.getByTestId('typst-pages').getAttribute('data-pages')).toBe('20')
  // The caret at the start of the document: page 1's text changes, and
  // page 1 is in view.
  await editor.click()
  await page.keyboard.press('Control+Home')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('ArrowDown')
  const keys: number[] = []
  for (let i = 0; i < 9; i++) {
    const timed = page.evaluate(() => new Promise<number>((ok) => {
      const pages = document.querySelector('[data-testid=typst-pages]')!
      const before = pages.getAttribute('data-version')
      let t0 = 0
      const mo = new MutationObserver(() => {
        const v = pages.getAttribute('data-version')
        const c = pages.querySelector('.ty-page') as HTMLCanvasElement
        if (v !== before && c.dataset.drawn === v) { mo.disconnect(); ok(performance.now() - t0) }
      })
      mo.observe(pages, { subtree: true, attributes: true })
      addEventListener('keydown', () => { t0 = performance.now() }, { capture: true, once: true })
    }))
    await page.waitForTimeout(50)
    await page.keyboard.type('x')
    keys.push(await timed)
  }
  console.log(`typst key to page redrawn (20 pages): ${fmt(keys)}`)
  expect(median(keys)).toBeLessThan(KEY_MS * factor)

  // Typing: nothing outside the Typst screen changes (the production
  // build's component names are minified, so the page's own DOM is the
  // measure), and React commits less than once per key.
  await page.evaluate(() => {
    const w = window as unknown as { __tyOutside: string[] }
    w.__tyOutside = []
    new MutationObserver((ms) => {
      for (const m of ms) {
        const el = m.target instanceof Element ? m.target : m.target.parentElement
        if (el && !el.closest('.ty-viewer')) w.__tyOutside.push(`${m.type} ${el.tagName.toLowerCase()}.${el.className}`)
      }
    }).observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true })
  })
  const before = (await reactCommits(page)).length
  const compiledBefore = Number(await page.getByTestId('typst-pages').getAttribute('data-version'))
  await page.keyboard.type('the quick brown fox jumps over', { delay: 30 })
  await expect.poll(async () => Number(await page.getByTestId('typst-pages').getAttribute('data-version')), { timeout: 10_000 }).toBeGreaterThan(compiledBefore)
  await page.waitForTimeout(500)
  const commits = (await reactCommits(page)).slice(before).filter((c) => c.length > 0)
  const outside = await page.evaluate(() => (window as unknown as { __tyOutside: string[] }).__tyOutside)
  console.log(`typst typing: 30 keys, ${commits.length} React commits, ${outside.length} changes outside the Typst screen`)
  expect(outside).toEqual([])
  expect(commits.length).toBeLessThan(30)
  await ctx.close()
})
