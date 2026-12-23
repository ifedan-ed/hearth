// The web clipper (screens/notes/bookmarklet.ts, Clip.tsx, Clipper.tsx)
// and Save a web page (SavePage.tsx, internal/notes/clip.go): the settings
// page's steps, the bookmark's code on real pages in Chromium and Firefox,
// a page longer than an address may be, and an address saved by Hearth.
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test, type BrowserContext, type Page, type TestInfo } from '@playwright/test'
import { audit } from './a11y'
import { isPhone, makeUser, nav, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64')
const para = (i: number) => `<p class="x" style="color:red" data-n="${i}">Paragraph ${i}: “knead” the <b onclick="no()">dough</b> für zehn Minuten.</p>`

// site is somebody's website, on this machine: a recipe, a very long page
// and one that is empty until its script runs.
let site: Server, at = ''
test.beforeAll(async () => {
  site = createServer((req, res) => {
    const html = (body: string) => { res.setHeader('Content-Type', 'text/html; charset=utf-8'); res.end(`<!doctype html><html><head><title>Bread recipe</title><style>p{margin:0}</style></head><body>${body}</body></html>`) }
    if (req.url === '/bread') html(`<nav>Menu</nav><article><h1>Bread</h1>${Array.from({ length: 6 }, (_, i) => para(i)).join('')}<img data-src="/loaf.png" alt="A loaf"><script>var secret=1</script></article>`)
    else if (req.url === '/long') html(`<article><h1>All of it</h1>${Array.from({ length: 24_000 }, (_, i) => para(i)).join('')}</article>`)
    else if (req.url === '/app') html('<div id="root"></div><script>void 0</script>')
    else if (req.url === '/loaf.png') { res.setHeader('Content-Type', 'image/png'); res.end(png) }
    else { res.statusCode = 404; res.end() }
  })
  await new Promise<void>((done) => site.listen(0, '127.0.0.1', done))
  at = `http://127.0.0.1:${(site.address() as AddressInfo).port}`
})
test.afterAll(() => { site.close() })

async function person(page: Page, baseURL: string, info: TestInfo) {
  const name = unique(info, 'ncl')
  await makeUser(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
}

// clipFrom runs the bookmark's code on a page, as a click on it does, and
// answers the clipper's tab.
async function clipFrom(context: BrowserContext, code: string, url: string) {
  const other = await context.newPage()
  await other.goto(url)
  const tab = context.waitForEvent('page')
  await other.evaluate(decodeURIComponent(code.slice('javascript:'.length)))
  const clip = await tab
  await other.close()
  await expect(clip.getByRole('heading', { name: 'Clip to Notes' })).toBeVisible({ timeout: 30_000 })
  return clip
}

test('notes: the web clipper in three steps, and a page too long is shortened and says so', async ({ page, context, baseURL }, info) => {
  test.skip(isPhone(info), 'a phone has no bookmarks bar: Save a web page is its way')
  test.setTimeout(180_000)
  await person(page, baseURL!, info)
  await page.goto('/settings/notes')
  const steps = page.getByRole('main').getByRole('listitem').filter({ hasText: /bookmarks bar|Drag this|On a web page/ })
  await expect(steps).toHaveCount(3)
  const mark = page.getByRole('link', { name: 'Clip to Hearth' })
  await expect(mark).toHaveAttribute('href', /^javascript:/)
  const code = (await mark.getAttribute('href'))!
  await shotThemes(page, info, 'nk1-settings')
  expect((await audit(page, info, 'the clipper\'s settings', [], '.note-settings')).fresh).toEqual([])
  // Dragged, it carries its code as a link, which is what a bookmarks bar
  // takes.
  await page.evaluate(() => {
    addEventListener('dragstart', (e) => { (window as unknown as { dragged: string }).dragged = e.dataTransfer!.getData('text/uri-list') || e.dataTransfer!.getData('text/x-moz-url') || e.dataTransfer!.types.join() }, { once: true })
  })
  const box = (await mark.boundingBox())!
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width / 2 + 60, box.y - 40, { steps: 8 })
  await expect.poll(() => page.evaluate(() => (window as unknown as { dragged?: string }).dragged ?? '')).toMatch(/^javascript:/)
  await page.mouse.up()

  // The page's main part, without what no note keeps.
  let clip = await clipFrom(context, code, at + '/bread')
  await expect(clip.getByLabel('Title')).toHaveValue('Bread recipe')
  await expect(clip.locator('.note-clip').getByRole('status')).toHaveCount(0)
  await clip.getByRole('button', { name: 'Save to Notes' }).click()
  const text = clip.getByRole('textbox', { name: 'Page text' })
  await expect(text).toContainText('Paragraph 5: “knead” the dough für zehn Minuten.')
  await expect(text).not.toContainText(/Menu|secret/)
  await expect(text.locator('img[alt="A loaf"]')).toBeVisible()
  await clip.close()

  // Longer than an address may be: as much as fits, from the start.
  clip = await clipFrom(context, code, at + '/long')
  await expect(clip.locator('.note-clip').getByRole('status')).toContainText('its end is left out')
  await expect(clip.getByLabel('Title')).toHaveValue('Bread recipe')
  await shot(clip, info, 'nk2-shortened')
  await clip.getByRole('button', { name: 'Save to Notes' }).click()
  await expect(text2(clip)).toContainText('without its end: the page was too long for the clipper', { timeout: 60_000 })
  await expect(text2(clip)).toContainText('Paragraph 3000:')
  await expect(text2(clip)).not.toContainText('Paragraph 23999:')
  await clip.close()

  // A browser that stops the new tab: said, not silent.
  const other = await context.newPage()
  await other.goto(at + '/bread')
  await other.evaluate(() => { window.open = () => null })
  const said = other.waitForEvent('dialog')
  const run = other.evaluate(decodeURIComponent(code.slice('javascript:'.length)))
  const d = await said
  expect(d.message()).toContain('Allow pop-ups for this page')
  await d.accept()
  await run
})
const text2 = (p: Page) => p.getByRole('textbox', { name: 'Page text' })

test('notes: Save a web page keeps its text and pictures', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  await person(page, baseURL!, info)
  // From the settings page's line, and from the navigation.
  await page.goto('/settings/notes')
  await page.getByRole('link', { name: 'Save a web page' }).click()
  const d = page.getByRole('dialog', { name: 'Save a web page' })
  await expect(d.getByLabel('Address')).toBeVisible()
  await d.getByRole('button', { name: 'Cancel' }).click()
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Save a web page' }).click()
  await d.getByLabel('Address').fill(at + '/app')
  await d.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(d.getByRole('alert')).toContainText('found no text on that page')
  await shotThemes(page, info, 'nk3-save')
  await d.getByLabel('Address').fill(at + '/bread')
  await d.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Bread recipe', { timeout: 30_000 })
  await expect(text2(page)).toContainText('Paragraph 5: “knead” the dough für zehn Minuten.')
  await expect(text2(page)).not.toContainText('Menu')
  await expect(text2(page).locator('img[alt="A loaf"]')).toBeVisible()
  await shot(page, info, 'nk4-saved')
  expect(policy).toEqual([])
})
