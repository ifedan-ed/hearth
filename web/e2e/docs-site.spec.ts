// The public documentation site (scripts/docs-site.mjs, docs.hearthsuite.cloud):
// built from docs/manual into test-results and opened from the folder, as
// any web server would serve it. Checks the manual layout: the contents
// column against the left edge for the whole height with the search at
// its top and the three manuals as its headings, the
// open page's sections under it, the breadcrumb, the front page an
// introduction rather than a second list of pages; on phones the menu
// button's drawer, 16 px search field, 44 px rows, no sideways scroll;
// the search; and every link and picture of every page. Screenshots go to
// screenshots/<project>/docs-site-*.png.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const web = resolve(import.meta.dirname, '..')
let site = ''
const url = (p: string) => pathToFileURL(join(site, p)).href

// The build mirror contains the full manual. The five engineering notes and
// publication rules used for the technical reference stay in the source
// checkout. Exercise that same generator in a private test directory with
// small reference inputs there, as we do for the OpenAPI download. Never
// change the publication script or let a partial checkout pass unnoticed.
function siteBuilder() {
  const sources = ['development', 'protocols', 'sync-api', 'talk-format', 'signup-hooks']
  if (existsSync(join(web, '../scripts/export')) ||
      sources.some((name) => existsSync(join(web, '../docs', name + '.md')))) {
    return 'scripts/docs-site.mjs'
  }
  const tmp = mkdtempSync(join(web, 'test-results', 'site-source-'))
  const docs = join(tmp, 'docs')
  const scripts = join(tmp, 'web/scripts')
  mkdirSync(docs)
  mkdirSync(scripts, { recursive: true })
  mkdirSync(join(tmp, 'scripts/export'), { recursive: true })
  symlinkSync(join(web, '../docs/manual'), join(docs, 'manual'), 'dir')
  for (const asset of ['docs-site.mjs', 'manual.mjs', 'docs-site', '../src/modules/help.ts']) {
    cpSync(join(web, 'scripts', asset), join(scripts, asset), { recursive: true })
  }
  writeFileSync(join(tmp, 'scripts/export/public-replace.txt'), 'example-author==>maintainer\n')
  const table = '\n\n| Property name | What the client receives |\n| --- | --- |\n| Long property name | A value in the response. |\n'
  const notes = [
    '# Development\n\n## Layout\n\nSource folders.\n\n## Building\n\nBuild steps.',
    '# WebDAV, CalDAV and CardDAV',
    '# The sync API\n\nBy example-author.\n\n## Block transfer' + table + '\n## 18. Open points\n\nUnsettled.',
    '# Talk formats' + table,
    '# Sign-up hooks',
  ]
  sources.forEach((name, i) => writeFileSync(join(docs, name + '.md'), notes[i]))
  return join(scripts, 'docs-site.mjs')
}

test.beforeAll(({}, info) => {
  site = join(web, 'test-results', `docs-site-${info.project.name}`)
  // A small OpenAPI document stands in for the one ops-ansible takes from
  // the running release: the operations page and its download.
  execFileSync(process.execPath, [siteBuilder(), site, '--openapi', 'e2e/fixtures/openapi-small.json', '--version', 'test'], { cwd: web, stdio: 'pipe' })
})

const phone = (page: Page) => (page.viewportSize()?.width ?? 1440) <= 860

async function shot(page: Page, name: string) {
  await page.screenshot({ path: `screenshots/${test.info().project.name}/docs-site-${name}.png` })
}

/** noSideways fails when the page scrolls sideways (AGENTS.md, Phones). */
async function noSideways(page: Page) {
  const w = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth])
  expect(w[0], 'no sideways scroll').toBeLessThanOrEqual(w[1])
}

test('the front page introduces the guides; the column lists the pages once', async ({ page }) => {
  await page.goto(url('index.html'))
  const nav = page.locator('#toc')
  await expect(nav.locator('.cap')).toHaveText(['User manual', 'Administration manual', 'Technical reference'])
  // The body links only to the guides themselves, never page by page.
  const bodyLinks = await page.locator('main a').evaluateAll((as) => as.map((a) => (a as HTMLAnchorElement).getAttribute('href')))
  expect(bodyLinks).toEqual(['user/index.html', 'admin/index.html', 'reference/index.html'])
  await expect(page.locator('main .guide')).toHaveCount(3)
  await expect(page.locator('main .guide').first()).toContainText('This manual explains how to use Hearth')
  await expect(page.locator('.crumbs')).toHaveCount(0)
  if (phone(page)) {
    await expect(nav).toBeHidden()
    await noSideways(page)
  } else {
    // Against the left edge, the full height; the search at its top.
    const side = await page.locator('.side').boundingBox()
    expect(side!.x).toBe(0)
    expect(side!.y).toBe(0)
    expect(side!.height).toBe(900)
    const q = await page.locator('#q').boundingBox()
    expect(q!.y).toBeLessThan(120)
    expect(q!.x + q!.width).toBeLessThanOrEqual(side!.width)
    const main = await page.locator('main').boundingBox()
    expect(main!.x).toBeGreaterThanOrEqual(side!.width)
  }
  await shot(page, 'front')
})

// The technical reference: its own pages and those made from the
// project's technical files, with the public copy's replacements, without
// the sync API's working sections, and the "may change" note on the
// interfaces not settled before 1.0.
test('the technical reference: its pages, notes, drawing and tables', async ({ page }) => {
  await page.goto(url('reference/index.html'))
  await expect(page.locator('article h1')).toHaveText('Technical reference')
  await expect(page.locator('#toc .cap').nth(2).locator('xpath=following-sibling::ul[1]/li/a')).toHaveText(['Architecture', 'Building from source', 'Running the tests', 'Adding a module', 'Your first app', 'HTTP API', 'API operations', 'WebDAV, CalDAV and CardDAV', 'Sync API', 'Talk formats', 'Sign-up hooks'])
  await expect(page.locator('.version')).toHaveCount(1)
  await page.goto(url('reference/sync-api.html'))
  await expect(page.locator('h1')).toContainText('The sync API')
  await expect(page.locator('.crumbs li')).toHaveText(['Home', 'Technical reference', 'Sync API'])
  await expect(page.locator('article .callout.note').first()).toContainText('may change before 1.0')
  await expect(page.locator('h2', { hasText: 'Open points' })).toHaveCount(0)
  await expect(page.locator('h2', { hasText: 'Block transfer' })).toHaveCount(1)
  const text = await page.locator('article').innerText()
  expect(text).not.toContain('example-author')
  expect(text).not.toMatch(/\bDaniel\b|decisions\.md|docs\/sync\.md|changelog/)
  if (phone(page)) await noSideways(page)
  await shot(page, 'reference')
  await page.goto(url('reference/talk-format.html'))
  await expect(page.locator('article .callout.note').first()).toContainText('may change before 1.0')
  expect(await page.locator('article').innerText()).not.toMatch(/docs\/plans|step T\d/)
  await page.goto(url('reference/architecture.html'))
  await expect(page.locator('article picture img')).toBeVisible()
  if (phone(page)) await noSideways(page)
  await shot(page, 'architecture')
  await page.goto(url('reference/api-operations.html'))
  await expect(page.locator('article h2')).toHaveText(['Files', 'Settings', 'Sync'])
  await expect(page.locator('article')).toContainText('GET /api/v1/files/list')
  await expect(page.locator('article a[href="../openapi.json"]')).toHaveCount(1)
  await page.goto(url('reference/modules.html'))
  await expect(page.locator('article pre code').first()).toContainText("id: 'help'")
  // A wide table scrolls in its own box on a phone; its columns keep a
  // readable width and names in code stay whole.
  for (const p of ['admin/virus-scan', 'admin/signin', 'reference/talk-format', 'reference/sync-api']) {
    await page.goto(url(`${p}.html`))
    const table = page.locator('article .table-wrap').first()
    await table.scrollIntoViewIfNeeded()
    expect((await table.locator('td').first().boundingBox())!.width).toBeGreaterThanOrEqual(80)
    if (phone(page)) await noSideways(page)
    await shot(page, `table-${p.replace('/', '-')}`)
  }
})

test("a guide's page is its introduction; its pages are in the column only", async ({ page }) => {
  for (const [part, title, words] of [['user', 'User manual', 'This manual explains how to use Hearth'], ['admin', 'Administration manual', 'This manual is for the people who install and run Hearth']] as const) {
    await page.goto(url(`${part}/index.html`))
    await expect(page.locator('article h1')).toHaveText(title)
    await expect(page.locator('article')).toContainText(words)
    // No list of the guide's pages in the body (pages.txt orders the column).
    await expect(page.locator('article a')).toHaveCount(0)
    await expect(page.locator('article ol, article ul')).toHaveCount(0)
    await expect(page.locator(`#toc .cap a[href$="${part}/index.html"]`)).toHaveAttribute('aria-current', 'page')
    if (phone(page)) await noSideways(page)
    await shot(page, `${part}-index`)
  }
})

test('a deep page: breadcrumb, its sections in the column, previous and next', async ({ page }) => {
  await page.goto(url('admin/configuration.html'))
  await expect(page.locator('.crumbs li')).toHaveText(['Home', 'Administration manual', 'Configuration reference'])
  const open = page.locator('#toc li.open')
  await expect(open.locator('> a')).toHaveAttribute('aria-current', 'page')
  // Every "##" section of the page, and none of its "###" settings.
  const h2 = await page.locator('article h2').count()
  await expect(open.locator('.here a')).toHaveCount(h2)
  await expect(page.locator('.pager .prev')).toContainText('Installing and updating')
  await expect(page.locator('.pager .next')).toContainText('Choosing the apps')
  if (phone(page)) {
    await noSideways(page)
    await shot(page, 'deep')
    await page.locator('.toc-btn').click()
    await expect(page.locator('#toc')).toBeVisible()
    await expect(page.locator('.toc-btn')).toHaveAttribute('aria-expanded', 'true')
    // Rows a finger can take.
    for (const h of await page.locator('#toc a').evaluateAll((as) => as.slice(0, 12).map((a) => a.getBoundingClientRect().height))) expect(h).toBeGreaterThanOrEqual(44)
    await shot(page, 'deep-menu')
    // A section from the drawer: the drawer closes and the page is there.
    await open.locator('.here a').nth(2).click()
    await expect(page.locator('#toc')).toBeHidden()
    expect(page.url()).toContain('#')
  } else {
    // The open page is scrolled into view in a long column.
    const inView = await open.evaluate((li) => {
      const nav = li.closest('nav')!.getBoundingClientRect()
      const r = li.getBoundingClientRect()
      return r.top >= nav.top && r.top < nav.bottom
    })
    expect(inView).toBe(true)
    await shot(page, 'deep')
    await page.emulateMedia({ colorScheme: 'dark' })
    await shot(page, 'deep-dark')
  }
})

test('search finds a section and leads to it; Escape brings the page back', async ({ page }) => {
  await page.goto(url('user/files.html'))
  const q = page.locator('#q')
  await expect(q).toBeVisible()
  expect(parseFloat(await q.evaluate((el) => getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(16)
  if (phone(page)) expect((await q.boundingBox())!.height).toBeGreaterThanOrEqual(44)
  await textContrast(q, '::placeholder')
  await q.fill('passkey')
  await expect(page.locator('main h1')).toHaveText('Search')
  const first = page.locator('.results a').first()
  await expect(first).toBeVisible()
  if (phone(page)) await noSideways(page)
  await shot(page, 'search')
  await q.press('Escape')
  await expect(page.locator('main h1')).toHaveText('Files')
  await q.fill('passkey')
  const href = await first.getAttribute('href')
  await first.click()
  await expect(page).toHaveURL(new RegExp(href!.replace(/^(\.\.\/)+/, '').replace(/[.#]/g, '\\$&') + '$'))
})

test('search marks the words whatever their capitals, and only them', async ({ page }) => {
  await page.goto(url('user/files.html'))
  const q = page.locator('#q')
  await q.fill('passkey')
  await expect(page.locator('.results a').first()).toBeVisible()
  await page.evaluate(() => (window as unknown as { HEARTH_DOCS: object[] }).HEARTH_DOCS.push({ p: 'Zebra', s: 'Zebra', g: 'User', h: 'user/files.html', t: 'Backup & restore <b>: each backup, an example' }))
  await q.fill('zebra backup amp')
  const found = page.locator('.results p')
  await expect(found).toHaveText('Backup & restore <b>: each backup, an example')
  await expect(found.locator('mark')).toHaveText(['Backup', 'backup', 'amp'])
})

// Labels sit on the callout's grey, highlighted words on their own gold.
async function textContrast(text: Locator, pseudo = '') {
  const ratio = await text.evaluate((el, part) => {
    const luminance = (rgb: string) => {
      const [r, g, b] = rgb.match(/[\d.]+/g)!.map((n) => {
        const x = Number(n) / 255
        return x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4
      })
      return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }
    const a = luminance(getComputedStyle(el, part).color)
    const b = luminance(getComputedStyle(el.closest('.callout') ?? el).backgroundColor)
    return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)
  }, pseudo)
  expect(ratio, 'small text contrast').toBeGreaterThanOrEqual(4.5)
}

test('dark mode keeps callout labels and highlighted search text readable', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.goto(url('user/getting-started.html'))
  await textContrast(page.locator('#q'), '::placeholder')
  await textContrast(page.locator('.callout.note .callout-label').first())
  await textContrast(page.locator('.callout.warning .callout-label').first())
  await page.locator('#q').fill('passkey')
  await textContrast(page.locator('.results mark').first())
  await shot(page, 'search-dark')
})

// file: loads cannot be delayed with page.route. Serve the built files
// through Playwright so the search script can arrive after more typing.
async function holdSearch(page: Page, failFirst = false) {
  let release!: () => void
  const gate = new Promise<void>((ready) => { release = ready })
  let requests = 0
  await page.route('https://docs.test/**', async (route) => {
    const path = new URL(route.request().url()).pathname
    if (path === '/search-index.js') {
      requests++
      if (failFirst && requests === 1) return route.abort()
      await gate
    }
    const file = join(site, path)
    if (!existsSync(file)) return route.fulfill({ status: 404 })
    await route.fulfill({ path: file })
  })
  await page.goto('https://docs.test/user/files.html')
  expect(requests).toBe(0)
  return { release, requests: () => requests }
}

test('one delayed index for several keystrokes, Escape still keeps the article', async ({ page }) => {
  const { release, requests } = await holdSearch(page)
  const q = page.locator('#q')
  const script = page.locator('script[src$="search-index.js"]')
  try {
    await q.fill('pa')
    await expect.poll(requests).toBe(1)
    await q.fill('passkey')
    await expect(script).toHaveCount(1)
    await script.evaluate((s) => s.addEventListener('load', () => s.setAttribute('data-loaded', 'yes')))
    await q.press('Escape')
    await expect(page.locator('main h1')).toHaveText('Files')
  } finally {
    release()
  }
  await expect(script).toHaveAttribute('data-loaded', 'yes')
  await expect(page.locator('main h1')).toHaveText('Files')
  await expect(q).toHaveValue('')
  await q.fill('passkey')
  await expect(page.locator('.results a').first()).toBeVisible()
  expect(requests()).toBe(1)
})

test('a failed index can be retried and uses the latest query', async ({ page }) => {
  const { release, requests } = await holdSearch(page, true)
  const q = page.locator('#q')
  try {
    await q.fill('missing-word')
    await expect(page.getByRole('alert')).toContainText('Could not load')
    await expect(q).toHaveValue('missing-word')
    const retry = page.getByRole('button', { name: 'Try again' })
    expect((await retry.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    await retry.click()
    await expect.poll(requests).toBe(2)
    await q.fill('using passkeys')
  } finally {
    release()
  }
  await expect(page.locator('.results a[href$="getting-started.html#using-passkeys"]')).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
  expect(requests()).toBe(2)
})

test('every page: links and pictures resolve, no sideways scroll on phones', async ({ page }) => {
  test.skip(!phone(page), 'the link walk runs once, on the phone')
  const pages: string[] = []
  const walk = (d: string) => { for (const e of readdirSync(join(site, d), { withFileTypes: true })) { if (e.isDirectory()) walk(join(d, e.name)); else if (e.name.endsWith('.html') && e.name !== '404.html') pages.push(join(d, e.name)) } }
  walk('')
  expect(pages.length).toBeGreaterThan(50)
  const broken: string[] = []
  for (const p of pages) {
    const html = readFileSync(join(site, p), 'utf8')
    for (const m of html.matchAll(/(?:href|src)="([^"#]+)(#[^"]*)?"/g)) {
      if (/^[a-z]+:/i.test(m[1])) continue
      if (!existsSync(join(site, dirname(p), m[1]))) broken.push(`${p}: ${m[1]}`)
    }
  }
  expect(broken).toEqual([])
  for (const p of ['user/index.html', 'user/pdf.html', 'admin/install.html', 'admin/quick-start.html', 'admin/configuration.html', 'reference/sync-api.html', 'reference/talk-format.html', 'reference/http-api.html', 'privacy/index.html']) {
    await page.goto(url(p))
    await noSideways(page)
  }
})
