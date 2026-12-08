// An engine update reaches a browser without its cache being emptied, and
// what it shows is Hearth Office (hearth-office, change 19; Maintainer,
// 2026-12-07: he had to empty his browser's cache before Office loaded
// after an engine update, and the engine is rebranded Hearth Office).
//
// The engine is scripts/office-engines.sh's, run from the image this
// checkout pins. The update test (desktop only, since it replaces the one
// engine every test of the run shares) first swaps it for the image live
// before this branch, opens a document in a browser until that browser
// keeps the editor (HTTP cache and the editor's service worker), swaps the
// pinned image back in as a deploy would, and reloads the same page in the
// same browser, nothing cleared: the editor must come from the new image.
// Run it alone: `the test runner playwright <worktree> office-engine-update
// --project desktop`, and `--project phone` for the phone's checks.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Frame, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { dismiss, editor, loaded, session } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(600_000)

const script = fileURLToPath(new URL('../../scripts/office-engines.sh', import.meta.url))
// The image live before this branch (deploy/office/Dockerfile on main,
// 2026-12-07): Euro-Office's branding, upstream's caching.
const oldImage = 'ghcr.io/ifedan-ed/hearth-office@sha256:046f51ae26f6f6692b609839f5dba5378613795c4355b90fc21097fc498db32c'
// The image this checkout pins, as the script names it.
const newImage = /^image=\$\{HEARTH_OFFICE_IMAGE:-([^}]+)\}$/m.exec(readFileSync(script, 'utf8'))![1]
const engine = process.env.E2E_OFFICE_URL!

// swap replaces the engine with image (same address and secrets), then
// waits a minute: a new engine container signs with new proof keys, and
// Hearth reads the engine's discovery again on a failed proof at most once
// a minute (internal/office discovery.go, refetchEvery). Without the wait
// an open right after a swap can be refused, as it was on the first run.
async function swap(image: string) {
  execFileSync('bash', [script, 'swap', image], { stdio: ['ignore', 'inherit', 'inherit'], timeout: 480_000 })
  await new Promise((r) => setTimeout(r, 65_000))
}

// tagOf is the versioned prefix of an editor frame's address.
const tagOf = (f: Frame) => /\/(\d+\.\d+\.\d+-[^/]+)\/web-apps\//.exec(f.url())?.[1] ?? ''

// brand says what the editor frame shows of the product: its page title
// and the words of the logo pictures it draws (fetched from the frame,
// through whatever cache the browser has).
async function brand(f: Frame) {
  return f.evaluate(async () => {
    const pics: Record<string, string> = {}
    for (const p of ['about/logo_s.svg', 'about/logo-white_s.svg', 'header/header-logo_s.svg', 'header/dark-logo_s.svg']) {
      const r = await fetch('../../common/main/resources/img/' + p)
      pics[p] = r.ok ? await r.text() : `HTTP ${r.status}`
    }
    return { title: document.title, pics }
  })
}

// open opens a new document of the user's in Office and returns the
// editor's frame.
async function open(page: Page, id: number): Promise<Frame> {
  await page.goto('/office/' + id)
  await loaded(page)
  const f = await editor(page)
  await dismiss(page)
  return f
}

const hearthOffice = (pics: Record<string, string>) => Object.values(pics).every((t) => t.includes('Hearth Office') && !/ONLYOFFICE|EUR<\/text>/.test(t))

test('an engine update reaches a browser that used the old engine, with nothing cleared', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'replaces the shared engine: desktop only')
  const who = unique(info, 'oeu')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Update' })
    await swap(oldImage)
    await signIn(page, who, password)
    await signedIn(page)
    // Used under the old engine until the browser keeps the editor: two
    // opens, the second served by the editor's service worker.
    let f = await open(page, doc.id)
    await page.waitForTimeout(3000)
    f = await open(page, doc.id)
    const before = { tag: tagOf(f), ...(await brand(f)) }
    await page.screenshot({ path: `screenshots/${info.project.name}/office-update-old.png` })
    expect(before.tag, 'the old editor ran under a versioned address').not.toBe('')
    expect(hearthOffice(before.pics), 'the old image is not Hearth Office yet').toBe(false)

    // The deploy: the pinned image in its place. The same browser, the
    // same page, reloaded; no cache or site data cleared.
    await swap(newImage)
    await page.reload()
    await loaded(page)
    f = await editor(page)
    await dismiss(page)
    const after = { tag: tagOf(f), ...(await brand(f)) }
    console.log('ENGINE-UPDATE ' + JSON.stringify({ before: { tag: before.tag, title: before.title }, after: { tag: after.tag, title: after.title } }))
    expect(after.tag, 'the editor comes from a new address').not.toBe(before.tag)
    expect(after.title).toContain('Hearth Office')
    expect(hearthOffice(after.pics), 'every logo is Hearth Office').toBe(true)
    await page.screenshot({ path: `screenshots/${info.project.name}/office-update-new.png` })

    // The About box: the product and the notices the licences ask for.
    await f.locator('#left-btn-about').click()
    const about = f.locator('#about-menu-panel')
    await expect(about).toBeVisible()
    const text = await about.innerText()
    for (const want of [
      'Hearth Office is based on Euro-Office',
      'ONLYOFFICE is a trademark of Ascensio System SIA',
      'not affiliated with',
      'GNU Affero General Public License',
      'WITHOUT ANY WARRANTY',
      'Section 7(a)',
      'CC BY-SA 4.0',
    ]) expect(text, want).toContain(want)
    await page.screenshot({ path: `screenshots/${info.project.name}/office-about.png` })
  } finally {
    await api.ctx.dispose()
  }
})

// The engine's own address: a plain page, no redirect, no links.
test('the engine\'s address is a plain Hearth Office page', async ({ page }, info) => {
  const r = await fetch(engine + '/', { redirect: 'manual' })
  expect(r.status).toBe(200)
  const html = await r.text()
  expect(html).toContain('Hearth Office')
  expect(html).toContain('Open documents from Hearth.')
  expect(html).not.toMatch(/<a\b/i)
  expect((await fetch(engine + '/welcome/', { redirect: 'manual' })).status).not.toBe(302)
  await page.goto(engine + '/')
  await expect(page.getByRole('heading', { name: 'Hearth Office' })).toBeVisible()
  await page.screenshot({ path: `screenshots/${info.project.name}/office-root.png` })
})

// How long each kind of address may be kept (static-cache.sh).
test('only addresses under the current tag are kept long', async ({}, info) => {
  test.skip(info.project.name !== 'desktop', 'no browser in it: once')
  const api = await (await fetch(engine + '/web-apps/apps/api/documents/api.js')).text()
  const v = /const ver = '\/([^']+)'/.exec(api)![1]
  const cc = async (p: string) => (await fetch(engine + p, { redirect: 'manual' })).headers.get('cache-control')
  expect(await cc(`/${v}/sdkjs/common/AllFonts.js`)).toContain('immutable')
  expect(await cc(`/${v}/web-apps/apps/documenteditor/main/index.html`)).toContain('immutable')
  expect(await cc('/sdkjs/common/AllFonts.js')).toBe('no-cache')
  expect(await cc('/document_editor_service_worker.js')).toBe('no-cache')
  expect(await cc(`/${v.replace(/-.*/, '-0123')}/sdkjs/common/AllFonts.js`)).toBe('no-store')
  expect(await cc('/web-apps/apps/api/documents/hearth-standby.html')).toBe('no-store')
  expect(await cc('/')).toBe('no-cache')
})

// The phone editor shows Hearth Office too.
test('the phone editor is Hearth Office', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'phone', 'the phone')
  const who = unique(info, 'oep')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Phone' })
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/office/' + doc.id)
    await loaded(page)
    await expect.poll(() => page.frames().some((f) => /\/mobile\/index\.html/.test(f.url())), { timeout: 60_000 }).toBe(true)
    const f = page.frames().find((x) => /\/mobile\/index\.html/.test(x.url()))!
    await page.waitForTimeout(2000)
    const shown = await f.evaluate(async () => {
      const r = await fetch('../../common/mobile/resources/img/about/logo-new.svg')
      return { logo: await r.text() }
    })
    expect(shown.logo).toContain('Hearth Office')
    await page.screenshot({ path: `screenshots/${info.project.name}/office-phone-editor.png` })
  } finally {
    await api.ctx.dispose()
  }
})
