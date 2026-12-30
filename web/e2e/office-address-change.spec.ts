// Hearth's address changes; Office must still open in a browser that used
// it under the old address (Maintainer, 2026-12-06: after hearth.example
// became cloud.example, Firefox showed "office.example will not
// allow Firefox to display the page if another site has embedded it").
//
// The cause, which this test builds from its parts: the proxy in front of
// the engine added `Content-Security-Policy: frame-ancestors 'self'
// <Hearth's address>` to every answer, and the engine serves the editor's
// own page (/<version>-<tag>/web-apps/apps/<editor>/main/index.html) as
// immutable for a year, and its service worker keeps that page too. A
// browser therefore keeps the page with the header of the day it fetched
// it, and after an address change shows the kept page with the old header:
// the frame is refused, though the server's header is right.
//
// The set-up: the real engine (scripts/office-engines.sh) behind a small
// proxy here that sends the header for the address of the moment and
// serves three names on one port, all one site as the real three are:
// hearth.e2e.localhost (the old address), cloud.e2e.localhost (the new
// one), office.e2e.localhost (the engine). A parent page frames the
// engine's page, which loads the editor as the engine's WOPI page does
// (api.js under its versioned address, the editor in a frame of its own).
// The browser first uses Office under the old address until the service
// worker serves the editor's page; then the address changes.
import { appendFileSync, readFileSync } from 'node:fs'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { loaded } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(240_000)

const names = { old: 'hearth.e2e.localhost', now: 'cloud.e2e.localhost', office: 'office.e2e.localhost' }

// What follows the address change:
//   none  the editor's addresses stay as they were (the engine before
//         hearth-office's change 18, the header added by a proxy): the
//         fault;
//   tag   the engine's cache tag differs under the new address, so every
//         address of the editor does (change 18: the engine hashes its
//         setting HEARTH_FRAME_ANCESTORS into the tag).
// The proxy stands in for the engine's setting in both: it takes the
// engine's own frame-ancestors header away and sends the one for the
// address of the moment, and in mode tag shows the engine's tag as
// another one once the address has changed. That the real engine's tag
// follows its setting is checked where the image is built
// (hearth-office, hearth/frame-ancestors.sh); that it sends the header
// with every answer, in the last test here.
type Mode = 'none' | 'tag'

type Site = {
  origin: (name: string) => string
  /** The address Hearth has now: the one the header allows. */
  allow: (name: string) => void
  /** Requests that reached the engine since the last call, by path. */
  taken: () => string[]
  close: () => Promise<void>
}

// site starts the proxy. The engine is at E2E_OFFICE_URL.
async function site(mode: Mode): Promise<Site> {
  const engine = new URL(process.env.E2E_OFFICE_URL!)
  const api = await (await fetch(new URL('/web-apps/apps/api/documents/api.js', engine))).text()
  const version = /const ver = '\/([^']+)'/.exec(api)?.[1]
  if (!version) throw new Error('no version in api.js')
  const tag = version.split('-')[1]
  let allowed = names.old
  let seen: string[] = []
  let port = 0
  const origin = (name: string) => `http://${name}:${port}`
  // The tag browsers see: the engine's own, or (mode tag) one per address.
  const shown = () => (mode === 'tag' && allowed === names.now ? 'f'.repeat(tag.length) : tag)
  const policy = () => `frame-ancestors 'self' ${origin(allowed)}`

  const server = http.createServer((req, res) => {
    const host = (req.headers.host ?? '').split(':')[0]
    const url = req.url ?? '/'
    if (host !== names.office) {
      // Hearth's page: the engine's page in a frame.
      res.writeHead(200, { 'Content-Type': 'text/html', 'Cache-Control': 'no-store' })
      res.end(`<!doctype html><title>Hearth</title><body style="margin:0">
<iframe id="office" src="${origin(names.office)}/hosting/wopi/word/edit?t=${Date.now()}" style="border:0;width:100vw;height:100vh"></iframe>`)
      return
    }
    if (url.startsWith('/hosting/wopi/')) {
      // The engine's WOPI page, as far as it matters here: never cached,
      // api.js from its versioned address, the editor made in a frame.
      res.writeHead(200, { 'Content-Type': 'text/html', 'Cache-Control': 'no-store', 'Content-Security-Policy': policy() })
      res.end(`<!doctype html><title>Editor</title><body style="margin:0;height:100vh"><div id="ph"></div>
<script src="/${version.replace(tag, shown())}/web-apps/apps/api/documents/api.js"></script>
<script>new DocsAPI.DocEditor('ph', { type: 'desktop', width: '100%', height: '100%', documentType: 'word',
  document: { fileType: 'docx', key: 'address-change', title: 'a.docx', url: location.origin + '/none.docx' },
  editorConfig: { mode: 'edit', lang: 'en' } })</script>`)
      return
    }
    // Everything else is the engine's, with the header for the address of
    // the moment in place of its own.
    const path = url.split(shown()).join(tag)
    // No document is opened here: the editor's line to the document
    // service is refused, so the engine is never asked to fetch or
    // convert the document that does not exist.
    if (/\/doc\/[^/]+\/c\//.test(path)) { res.writeHead(404, { 'Content-Security-Policy': policy() }); res.end(); return }
    seen.push(path.split('?')[0])
    const isApi = /\/api\/documents\/api\.js$/.test(path.split('?')[0])
    const up = http.request({
      host: engine.hostname, port: engine.port, method: req.method, path,
      headers: { ...req.headers, host: req.headers.host, ...(isApi ? { 'accept-encoding': 'identity' } : {}) },
    }, (ans) => {
      const headers = { ...ans.headers }
      const own = headers['content-security-policy']
      headers['content-security-policy'] = [
        ...(Array.isArray(own) ? own : own ? [own] : []).filter((p) => !p.startsWith('frame-ancestors')), policy(),
      ]
      if (typeof headers.location === 'string') headers.location = headers.location.split(tag).join(shown())
      if (isApi && mode === 'tag') {
        // api.js names its tag; under the new address it names the new one.
        const parts: Buffer[] = []
        ans.on('data', (d: Buffer) => parts.push(d))
        ans.on('end', () => {
          const body = Buffer.from(Buffer.concat(parts).toString('utf8').split(tag).join(shown()))
          delete headers['content-length']
          res.writeHead(ans.statusCode ?? 502, headers)
          res.end(body)
        })
        return
      }
      res.writeHead(ans.statusCode ?? 502, headers)
      ans.pipe(res)
    })
    up.on('error', () => { res.writeHead(502); res.end() })
    req.pipe(up)
  })
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done))
  port = (server.address() as AddressInfo).port
  return {
    origin,
    allow: (name) => { allowed = name },
    taken: () => { const s = seen; seen = []; return s },
    close: () => new Promise((done) => { server.closeAllConnections(); server.close(() => done()) }),
  }
}

// editorShown opens Hearth's page at name and says whether the editor's
// own page came up inside the engine's frame (false: the browser refused
// it or it never loaded within the wait).
async function editorShown(page: Page, at: string, wait = 45_000): Promise<boolean> {
  await page.goto(at + '/', { waitUntil: 'commit' })
  const end = Date.now() + wait
  while (Date.now() < end) {
    for (const f of page.frames()) {
      if (!/\/main\/index\.html/.test(f.url())) continue
      if (await f.locator('#viewport').count().catch(() => 0)) return true
    }
    await page.waitForTimeout(250)
  }
  return false
}

// worker waits until the editor's service worker is active in the
// editor's frame, and says whether it controls the frame.
async function worker(page: Page): Promise<boolean> {
  const f = page.frames().find((x) => /\/main\/index\.html/.test(x.url()))
  if (!f) return false
  return f.evaluate(async () => {
    await Promise.race([navigator.serviceWorker.ready, new Promise((r) => setTimeout(r, 20_000))])
    return !!navigator.serviceWorker.controller
  }).catch(() => false)
}

const editorPage = (paths: string[]) => paths.filter((p) => /\/main\/index\.html$/.test(p)).length

test.beforeAll(() => {
  // Chromium and Firefox answer *.localhost themselves; WebKit asks the
  // system, which may not.
  try {
    if (!readFileSync('/etc/hosts', 'utf8').includes(names.office)) {
      appendFileSync('/etc/hosts', `\n127.0.0.1 ${Object.values(names).join(' ')}\n`)
    }
  } catch { /* not ours to write: the browser's own answer must do */ }
})

// A real open through Hearth, with the engine's own header: Hearth's page
// is the one site allowed, and a later open's time is printed for the
// record (docs/office-speed-capacity.md, section 9).
test('Hearth frames the editor under the engine\'s own header; later opens timed', async ({ page, baseURL }, info) => {
  test.skip(!info.project.name.startsWith('desktop'), 'the desktop browsers')
  const who = unique(info, 'ofa')
  await makeUser(baseURL!, who, { displayName: 'Ada Address' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('menuitem', { name: 'New document' }).click()
  const dlg = page.getByRole('dialog', { name: 'New document' })
  await dlg.getByLabel('Name').fill('Address')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page).toHaveURL(/\/office\/\d+$/)
  const first = await loaded(page)
  const at = page.url()
  const later: number[] = []
  for (let i = 0; i < 5; i++) {
    await page.goto('/files')
    await page.waitForTimeout(1000)
    await page.goto(at)
    later.push(await loaded(page))
  }
  console.log('OFFICE-OPEN-MS ' + JSON.stringify({ browser: info.project.name, first, later }))
})

for (const mode of ['none', 'tag'] as Mode[]) {
  const title = mode === 'none'
    ? 'the editor kept under the old address is refused under the new one while its addresses stay'
    : 'with the address in the cache tag, the editor opens under the new address and is kept again'
  test(title, async ({ page }, info) => {
    test.skip(!info.project.name.startsWith('desktop'), 'the desktop browsers')
    const s = await site(mode)
    const out: Record<string, unknown> = { browser: info.project.name, mode }
    // open opens Hearth's page at name; what it took.
    const open = async (name: string, wait?: number) => {
      s.taken()
      const t0 = Date.now()
      const shown = await editorShown(page, s.origin(name), wait)
      const ms = Date.now() - t0
      const controlled = shown && await worker(page)
      await page.waitForTimeout(1500)
      const asked = s.taken()
      return { shown, controlled, pageAsked: editorPage(asked), asked: asked.length, files: asked.slice(0, 3), ms }
    }
    try {
      // Office used under the old address until the browser keeps the
      // editor's page: the third open does not ask the engine for it.
      for (let i = 1; i <= 3; i++) {
        const o = out[`old${i}`] = await open(names.old)
        expect(o.shown, `open ${i} under the old address`).toBe(true)
        if (i === 3) expect(o.pageAsked, 'the editor\'s page is kept').toBe(0)
      }
      // The address changes: the header now allows only the new one.
      s.allow(names.now)
      await page.goto('about:blank')
      const first = out.afterChange = await open(names.now, mode === 'none' ? 20_000 : 45_000)
      await page.screenshot({ path: `screenshots/${info.project.name}/office-address-${mode}.png` })
      if (mode === 'none') {
        // The fault, as Maintainer saw it: the kept page comes with the old
        // header, the engine is not even asked, the frame is refused.
        expect(first.shown, 'the editor is refused').toBe(false)
        expect(first.pageAsked).toBe(0)
        return
      }
      expect(first.shown, 'the editor opens under the new address').toBe(true)
      expect(first.pageAsked, 'its page was fetched anew').toBe(1)
      // Later opens cost what they did before the change: the page is
      // kept again and the engine is asked for no more than before.
      const before = out.old3 as { asked: number }
      for (let i = 2; i <= 3; i++) {
        const o = out[`new${i}`] = await open(names.now)
        expect(o.shown).toBe(true)
        expect(o.pageAsked, 'kept again').toBe(0)
        if (i === 3) expect(o.asked, 'a later open asks the engine for no more than before the change').toBeLessThanOrEqual(before.asked)
      }
    } finally {
      console.log('ADDRESS-CHANGE ' + JSON.stringify(out))
      await s.close()
    }
  })
}

// The engine sends the header itself, from its one setting
// HEARTH_FRAME_ANCESTORS (hearth-office, change 18). Here: the engine of scripts/office-engines.sh, asked
// directly, sends the header with every kind of answer, since nginx drops
// a server's header in any location that sets one of its own.
test('the engine says who may frame the editor, with every kind of answer', async ({ baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'no browser in it: once')
  const engine = process.env.E2E_OFFICE_URL!
  const api = await (await fetch(engine + '/web-apps/apps/api/documents/api.js')).text()
  const v = /const ver = '\/([^']+)'/.exec(api)![1]
  const port = new URL(baseURL!).port
  const want = `frame-ancestors 'self' http://localhost:${port} http://127.0.0.1:${port}`
  const paths = [
    '/', // a redirect
    '/healthcheck', '/hosting/discovery', '/hosting/wopi/word/edit', // the document service
    '/web-apps/apps/api/documents/api.js', // no-store
    `/${v}/web-apps/apps/api/documents/api.js`, // kept for a year
    `/${v.replace(/.$/, 'x')}/web-apps/apps/api/documents/api.js`, // another tag: refused
    `/${v}/web-apps/apps/documenteditor/main/index.html`, // the editor's page
    `/${v}/web-apps/apps/api/documents/hearth-standby.html`,
    `/${v}/web-apps/apps/api/documents/hearth-prime.html`,
    `/${v}/document_editor_service_worker.js`,
    `/${v}/web-apps/apps/documenteditor/main/locale/en.json`,
    `/${v}/sdkjs/common/AllFonts.js`,
    `/${v}/meta/formats`,
    '/cache/files/data/none/Editor.bin', // refused without its signature
    '/web-apps/apps/api/documents/hearth-standby.html', // sent on to the version
    '/no-such-page',
  ]
  const missing: string[] = []
  for (const p of paths) {
    const r = await fetch(engine + p, { redirect: 'manual' })
    // (Several policies come joined by commas; the editor's page has two.)
    if (!(r.headers.get('content-security-policy') ?? '').split(/,\s*/).includes(want)) missing.push(`${p} (${r.status}): ${r.headers.get('content-security-policy')}`)
  }
  expect(missing, 'answers without the frame policy').toEqual([])
})
