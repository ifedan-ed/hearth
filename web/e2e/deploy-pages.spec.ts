// A deploy leaves the pages people have open working (2026-12-08: a
// reply in Mail failed on an iPhone two minutes after a deploy, "This
// page could not be shown", and Reload did not mend it).
//
// - The proxy answers 503 for a part of a screen while the server
//   restarts (as Nginx did): the page loads itself again, once, through
//   an answer that clears the browser's cache for the site
//   (Clear-Site-Data), and the part then opens. The message with Reload
//   never shows.
// - A part that stays missing after that load is said, with Reload, under
//   a header that is still there.
// - A real deploy: a Hearth of its own is stopped and started again with
//   another build, in which a part's file has another name. The page
//   opened before goes on to open that part with the earlier build's
//   file, which the server kept (WEB_ASSETS_DIR), with no load of the
//   page; its next move to another screen brings the new build.
// - The server away altogether (stopped, nothing answering at its
//   address) when a part is asked for: the page stays the app's (its
//   header, the screen waiting), asks for its address until the server
//   is back, and loads itself then, once (lib/stale.ts, whenBack). It
//   used to load itself at once: Chrome left for its own error page, and
//   Safari stayed on a page that took itself for loading ever after.
//
// At desktop and phone width and on an iPhone (WebKit). The part is
// Files' Compress dialog: a chunk of its own, fetched when first opened.
import { spawn, type ChildProcess } from 'node:child_process'
import { cpSync, mkdtempSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page, type Request } from '@playwright/test'
import { api, makeUser, openApp, password, signIn, signedIn, unique } from './helpers'

const repo = (path: string) => fileURLToPath(new URL('../../' + path, import.meta.url))

const CHUNK = /\/assets\/Compress-[\w-]+\.js$/
const FAILED = 'This page could not be shown'

const row = (page: Page, name: string) => page.locator('.files-main [role="row"]').filter({ has: page.getByRole('button', { name, exact: true }) })

async function compress(page: Page, name: string) {
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Compress' }).click()
}

// person makes an account with one folder to compress.
async function person(baseURL: string, who: string) {
  await makeUser(baseURL, who)
  const me = await api(baseURL, who, password)
  await me.call('POST', '/files/folder', { path: '/Docs' })
  await me.dispose()
}

// loads counts the page's own loads (not its frames').
function countLoads(page: Page) {
  const seen: string[] = []
  page.on('request', (r) => { if (r.isNavigationRequest() && r.frame() === page.mainFrame()) seen.push(new URL(r.url()).search) })
  return seen
}

// codeInFlight counts the page's requests for the app's code that have
// not ended yet. Started before the page is opened.
function codeInFlight(page: Page) {
  const open = new Set<Request>()
  const done = (r: Request) => { open.delete(r) }
  page.on('request', (r) => { if (r.url().includes('/assets/')) open.add(r) })
  page.on('requestfinished', done)
  page.on('requestfailed', done)
  return () => open.size
}

// settled waits until the page has fetched what it fetches ahead of use
// once it is idle (lib/idle.ts: the header's menus, Files' details
// sections; in Safari's engine 1.2 s after the load). A test that stops
// the server sooner stops it under those fetches, which is another case
// than a page that was open before (on the iPhone the third test here
// failed so since before 2026-12-09: the launcher's code was asked for
// in the second the server was away).
async function settled(page: Page, inFlight: () => number) {
  // The page's own idle work was asked for before this, so runs before it.
  await page.evaluate(() => new Promise<void>((done) => {
    if (typeof requestIdleCallback === 'function') requestIdleCallback(() => done(), { timeout: 5000 })
    else setTimeout(done, 1300)
  }))
  await expect.poll(async () => {
    if (inFlight() > 0) return false
    await page.waitForTimeout(300)
    return inFlight() === 0
  }, { timeout: 30_000 }).toBe(true)
}

test('a part refused while the server restarts opens after one load of the page', async ({ page, baseURL }, info) => {
  const who = unique(info, 'dpl')
  await person(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files?sort=name')
  await expect(row(page, 'Docs')).toBeVisible()

  // The restart: the proxy's 503 page for the part's file, until the
  // page has been loaded again.
  const loads = countLoads(page)
  let refused = 0
  await page.route(CHUNK, (route) => {
    if (loads.length > 0) return route.continue()
    refused++
    return route.fulfill({ status: 503, contentType: 'text/html; charset=utf-8', headers: { 'Cache-Control': 'no-store', 'Retry-After': '30' }, body: '<html><body>Back in a minute</body></html>' })
  })
  let said = false
  const watch = setInterval(() => { void page.getByText(FAILED).count().then((n) => { if (n) said = true }, () => {}) }, 50)
  const cleared = page.waitForResponse((r) => r.request().isNavigationRequest() && r.frame() === page.mainFrame())

  await compress(page, 'Docs')
  // One load, marked; its answer clears the site's cache.
  const answer = await cleared
  expect(refused).toBeGreaterThan(0)
  expect(new URL(answer.url()).searchParams.get('_fresh')).toBe('1')
  expect((await answer.allHeaders())['clear-site-data']).toBe('"cache"')
  // The page is back where it was, its address as before.
  await expect(row(page, 'Docs')).toBeVisible()
  await expect(page).toHaveURL(/\/files\?sort=name$/)
  // And the part opens.
  await compress(page, 'Docs')
  await expect(page.getByRole('dialog', { name: 'Compress' }).getByLabel('Name')).toHaveValue('Docs.zip')
  clearInterval(watch)
  expect(said, 'the failure message showed on the way').toBe(false)
  expect(loads).toEqual(['?sort=name&_fresh=1'])
})

test('a part still missing after that load is said, under the header', async ({ page, baseURL }, info) => {
  const who = unique(info, 'dpm')
  await person(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await expect(row(page, 'Docs')).toBeVisible()
  const loads = countLoads(page)
  await page.route(CHUNK, (route) => route.fulfill({ status: 404, contentType: 'text/plain; charset=utf-8', body: '404 page not found' }))

  await compress(page, 'Docs')
  await expect.poll(() => loads.length).toBe(1)
  await expect(row(page, 'Docs')).toBeVisible()
  await compress(page, 'Docs')
  await expect(page.getByRole('alert').getByText(FAILED)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Reload' })).toBeVisible()
  await expect(page.getByRole('banner')).toBeVisible()
  // Not a loop of loads.
  await page.waitForTimeout(1000)
  expect(loads.length).toBe(1)
})

// --- A real deploy ---------------------------------------------------

// The test server's folder (scripts/e2e-server.sh): its binary, key and
// file store, which the Hearth started here shares, as a second instance
// of one deployment does.
function serverFolder(): string {
  const root = process.env.E2E_WORK_ROOT ?? repo('.work/e2e')
  const all = readdirSync(root).filter((d) => d.startsWith('server.')).map((d) => join(root, d))
  all.sort((a, b) => statSync(b).mtimeMs - statSync(a).mtimeMs)
  if (!all[0]) throw new Error(`no test server folder in ${root}`)
  return all[0]
}

const freePort = () => new Promise<number>((res, rej) => {
  const s = createServer().listen(0, '127.0.0.1', () => {
    const { port } = s.address() as { port: number }
    s.close(() => res(port))
  }).on('error', rej)
})

// start runs a web-only Hearth on port, serving the build in webDir and
// keeping builds' files in assetsDir, and waits until it answers.
async function start(port: number, webDir: string, assetsDir: string): Promise<ChildProcess> {
  const from = serverFolder()
  const p = spawn(join(from, 'hearth'), ['serve'], {
    stdio: ['ignore', 'inherit', 'inherit'],
    env: {
      PATH: process.env.PATH, HOME: process.env.HOME,
      HEARTH_ROLE: 'web', MIGRATE_ON_START: 'false', LOG_LEVEL: 'warn',
      PUBLIC_URL: `http://localhost:${port}`, LISTEN: `127.0.0.1:${port}`,
      DATABASE_URL: process.env.TEST_DATABASE_URL, VALKEY_URL: process.env.TEST_VALKEY_URL,
      MASTER_KEY_FILE: join(from, 'master.key'), STORAGE: 'local', STORAGE_DIR: join(from, 'files'), SYNC_LINEAGE_DIR: join(from, 'lineage'),
      SIGNIN_FAILURES_PER_IP: '10000',
      WEB_DIR: webDir, WEB_ASSETS_DIR: assetsDir,
    } as NodeJS.ProcessEnv,
  })
  await expect.poll(async () => fetch(`http://localhost:${port}/readyz`).then((r) => r.status, () => 0), { timeout: 60_000, intervals: [200] }).toBe(200)
  return p
}

const stop = (p: ChildProcess) => new Promise<void>((res) => {
  if (p.exitCode !== null) return res()
  p.once('exit', () => res())
  p.kill('SIGTERM')
})

// renamed copies the build in `from` to `to` with the Compress chunk
// under another name, as a build whose Compress code changed names it,
// every mention of it rewritten (its importers, Vite's manifest).
// Returns the old and the new name.
function renamed(from: string, to: string): { was: string; now: string } {
  cpSync(from, to, { recursive: true })
  const was = readdirSync(join(to, 'assets')).find((f) => /^Compress-[\w-]+\.js$/.test(f))
  if (!was) throw new Error('the build has no Compress chunk')
  const now = 'Compress-nextbuild.js'
  renameSync(join(to, 'assets', was), join(to, 'assets', now))
  const rewrite = (file: string) => {
    const text = readFileSync(file, 'utf8')
    if (text.includes(was)) writeFileSync(file, text.split(was).join(now))
  }
  for (const f of readdirSync(join(to, 'assets'))) if (f.endsWith('.js')) rewrite(join(to, 'assets', f))
  rewrite(join(to, '.vite/manifest.json'))
  return { was, now }
}

// openFiles signs who in at a Hearth started here and opens Files, with
// everything the page fetches by itself fetched.
async function openFiles(page: Page, site: string, who: string) {
  await page.goto(site + '/')
  await page.getByLabel('Username or email').fill(who)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await signedIn(page)
  const inFlight = codeInFlight(page)
  await page.goto(site + '/files')
  await expect(row(page, 'Docs')).toBeVisible()
  await settled(page, inFlight)
}

test('a page opened before a deploy opens a part with the earlier build\'s file', async ({ page, baseURL }, info) => {
  test.skip(!!process.env.E2E_BASE_URL, 'needs the test server\'s own folder')
  test.setTimeout(180_000)
  const who = unique(info, 'dpk')
  await person(baseURL!, who)

  const work = mkdtempSync(join(serverFolder(), 'deploy-'))
  const assets = join(work, 'web-assets')
  mkdirSync(assets)
  const first = join(work, 'build-1')
  cpSync(repo('internal/web/dist'), first, { recursive: true })
  const second = join(work, 'build-2')
  const { was, now } = renamed(first, second)
  const port = await freePort()
  const site = `http://localhost:${port}`
  let server = await start(port, first, assets)
  try {
    await openFiles(page, site, who)
    const build = () => page.evaluate(() => document.getElementById('boot')!.dataset.build)
    const before = await build()
    expect(before).toMatch(/^[0-9a-f]{12}$/)

    // The deploy.
    await stop(server)
    server = await start(port, second, assets)
    // The new build no longer has the file under its old name: a server
    // that kept nothing answers 404 for it, as every deploy did.
    expect(readdirSync(join(second, 'assets'))).not.toContain(was)
    expect(readdirSync(join(second, 'assets'))).toContain(now)

    const loads = countLoads(page)
    const got = page.waitForResponse((r) => r.url().endsWith('/assets/' + was))
    await compress(page, 'Docs')
    const kept = await got
    expect(kept.status()).toBe(200)
    expect((await kept.allHeaders())['cache-control']).toContain('immutable')
    await expect(page.getByRole('dialog', { name: 'Compress' }).getByLabel('Name')).toHaveValue('Docs.zip')
    await expect(page.getByText(FAILED)).toHaveCount(0)
    expect(loads, 'the page was not loaded again').toEqual([])
    expect(await build()).toBe(before)
    await page.getByRole('dialog', { name: 'Compress' }).getByRole('button', { name: 'Cancel' }).click()

    // The page has heard of the new build from the API's answers (the
    // folder's list just now); its next move to another screen is a load
    // of that address, which brings the new build.
    await openApp(page, 'Tasks')
    await expect(page).toHaveURL(site + '/tasks')
    await expect.poll(build).not.toBe(before)
    expect(loads.length).toBe(1)
  } finally {
    await stop(server)
    rmSync(work, { recursive: true, force: true })
  }
})

test('a part asked for while the server is away opens once it is back, after one load of the page', async ({ page, baseURL }, info) => {
  test.skip(!!process.env.E2E_BASE_URL, 'needs the test server\'s own folder')
  test.setTimeout(180_000)
  const who = unique(info, 'dpa')
  await person(baseURL!, who)

  const work = mkdtempSync(join(serverFolder(), 'away-'))
  const assets = join(work, 'web-assets')
  mkdirSync(assets)
  const build = join(work, 'build')
  cpSync(repo('internal/web/dist'), build, { recursive: true })
  const port = await freePort()
  const site = `http://localhost:${port}`
  let server = await start(port, build, assets)
  try {
    await openFiles(page, site, who)
    const loads = countLoads(page)

    // The server goes away, and the person asks for the part.
    await stop(server)
    await compress(page, 'Docs')
    // Nothing answers at the address: the page is not loaded from it. It
    // stays the app's own, under its header (the screen waits for the
    // part), with neither the browser's error page nor the failure's
    // message, while it asks (twice by now).
    await page.waitForTimeout(2500)
    expect(loads, 'no load while the server is away').toEqual([])
    await expect(page.getByRole('banner').getByRole('button', { name: 'Apps', exact: true })).toBeVisible()
    await expect(page.getByText(FAILED)).toHaveCount(0)

    // Back: one load, marked, and the part opens.
    server = await start(port, build, assets)
    await expect.poll(() => loads, { timeout: 60_000 }).toEqual(['?_fresh=1'])
    await expect(row(page, 'Docs')).toBeVisible()
    await expect(page).toHaveURL(site + '/files')
    await compress(page, 'Docs')
    await expect(page.getByRole('dialog', { name: 'Compress' }).getByLabel('Name')).toHaveValue('Docs.zip')
    await expect(page.getByText(FAILED)).toHaveCount(0)
    expect(loads).toEqual(['?_fresh=1'])
  } finally {
    await stop(server)
    rmSync(work, { recursive: true, force: true })
  }
})
