// Files of an end-to-end folder opened in place (screens/files/
// SealedViewer.tsx): a PDF, text, code, Markdown, pictures, sound and video,
// decrypted in the browser; text and Markdown saved back, sealed. The
// browser talks to Hearth through a proxy of the test's own, which keeps
// every byte sent (the page's, its workers' and the service worker's), so
// one test can say that no content, name, passphrase or key ever left.
// Damaged files, a file under another's key, the size limit, and a browser
// without the relay. At desktop, phone, iPhone, and desktop in Safari's
// engine and Firefox.
import { readFileSync } from 'node:fs'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, request, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { makeUser, password, quiet, shot, signIn, signedIn, unique, watchPolicy, wav } from './helpers'
import { audit, type Finding } from './phone-audit'

// Nothing starts by itself in Firefox here. On a machine with no sound
// output Firefox gives up on any sound as it begins (an ordinary file's
// too: OnMediaSinkAudioError), and the test machines have none. That the
// file opens, its length and a jump inside it need no sound.
test.use({ launchOptions: { firefoxUserPrefs: { 'media.autoplay.default': 5, 'media.autoplay.blocking_policy': 2 } } })

const passphrase = 'correct horse battery staple'
const fixture = (name: string) => readFileSync(new URL(`./fixtures/${name}`, import.meta.url))

type Sent = { method: string; url: string; bytes: Buffer }

// proxy passes everything on to Hearth and keeps what was sent.
async function proxy(target: string) {
  const to = new URL(target)
  const sent: Sent[] = []
  const server = http.createServer((req, res) => {
    const parts: Buffer[] = []
    const headers = { ...req.headers, host: to.host }
    if (headers.origin) headers.origin = to.origin
    if (headers.referer) headers.referer = headers.referer.replace(/^http:\/\/[^/]+/, to.origin)
    const up = http.request({ host: to.hostname, port: to.port, method: req.method, path: req.url, headers }, (back) => {
      res.writeHead(back.statusCode!, back.headers)
      back.pipe(res)
    })
    up.on('error', () => res.destroy())
    res.on('close', () => up.destroy())
    req.on('data', (d: Buffer) => parts.push(d))
    req.on('end', () => {
      const head = `${req.method} ${req.url}\n${JSON.stringify(req.headers)}\n`
      sent.push({ method: req.method!, url: req.url!, bytes: Buffer.concat([Buffer.from(head), ...parts]) })
    })
    req.pipe(up)
  })
  await new Promise<void>((r) => server.listen(0, 'localhost', r))
  return {
    origin: `http://localhost:${(server.address() as AddressInfo).port}`,
    sent,
    close: () => { server.closeAllConnections(); server.close() },
  }
}

// go moves within the app without reloading the page (a reload locks the
// keys again, by design).
async function go(page: Page, path: string) {
  await page.evaluate((p) => { history.pushState(null, '', p); dispatchEvent(new PopStateEvent('popstate')) }, path)
}

// vault is a person with an end-to-end folder open in a browser of their
// own that reaches Hearth through a proxy.
async function vault(browser: Browser, info: TestInfo, baseURL: string, o: { relay?: boolean } = {}) {
  const who = unique(info, 'eop')
  await makeUser(baseURL, who)
  const api = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await api.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  expect((await api.post('/api/v1/files/folder', { data: { path: '/Vault', e2ee: true }, headers: h })).status()).toBe(201)
  const net = await proxy(baseURL)
  const ctx = await browser.newContext({ ...info.project.use, baseURL: net.origin, acceptDownloads: true, serviceWorkers: o.relay === false ? 'block' : 'allow' })
  await quiet(ctx)
  const page = await ctx.newPage()
  const bad = watchPolicy(page)
  // Every 32-byte value the page hands its encryption worker is a key.
  await page.addInitScript(() => {
    const keys = new Set<string>()
    Object.assign(window, { sealedKeys: keys })
    const post = Worker.prototype.postMessage
    Worker.prototype.postMessage = function (this: Worker, m: unknown, ...rest: unknown[]) {
      const args = (m as { args?: Record<string, unknown> } | null)?.args
      for (const v of Object.values(args ?? {})) {
        if (v instanceof Uint8Array && v.length === 32) keys.add(Array.from(v, (b) => b.toString(16).padStart(2, '0')).join(''))
      }
      return (post as (...a: unknown[]) => void).call(this, m, ...rest)
    }
  })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/settings/encryption')
  await page.getByLabel('Passphrase', { exact: true }).fill(passphrase)
  await page.getByLabel('Passphrase again').fill(passphrase)
  await page.getByRole('button', { name: 'Set up keys' }).click()
  await expect(page.getByTestId('recovery-key')).not.toBeEmpty({ timeout: 30_000 })
  await page.getByLabel('I have kept my recovery key').check()
  await page.getByRole('button', { name: 'Done' }).click()
  await go(page, '/files/all/Vault')
  await page.getByRole('button', { name: 'Turn on end-to-end encryption' }).click()
  await expect(page.getByText('Empty encrypted folder')).toBeVisible({ timeout: 30_000 })

  type Child = { name: string; etag: string; size: number }
  const list = async () => ((await (await api.get('/api/v1/files/list?path=%2FVault')).json()).children ?? []) as Child[]
  const at = (name: string) => `/api/v1/files/content?path=${encodeURIComponent('/Vault/' + name)}`
  const names = new Map<string, string>()
  return {
    page, bad, net, list,
    // add puts files in through the screen and learns their server names.
    add: async (...files: { name: string; mimeType: string; buffer: Buffer }[]) => {
      for (const f of files) {
        const before = new Set((await list()).map((c) => c.name))
        await page.getByLabel('Choose files to encrypt and upload').setInputFiles(f)
        await expect(page.getByRole('button', { name: f.name, exact: true })).toBeVisible({ timeout: 60_000 })
        names.set(f.name, (await list()).find((c) => !before.has(c.name))!.name)
      }
    },
    sealed: async (name: string) => (await api.get(at(names.get(name)!))).body(),
    put: (name: string, body: Buffer) => api.put(at(names.get(name)!), { data: body, headers: h }),
    open: (name: string) => page.getByRole('button', { name, exact: true }).click(),
    viewer: (name: string) => page.getByRole('dialog', { name }),
    close: async () => { await ctx.close(); await api.dispose(); net.close() },
  }
}

// forms is a secret as it might travel: as it is, in base64 (both
// alphabets, at each of the three offsets a longer text may give it) and in
// hex.
function forms(secret: Buffer): Buffer[] {
  const out = [secret, Buffer.from(secret.toString('hex')), Buffer.from(secret.toString('hex').toUpperCase())]
  for (let pad = 0; pad < 3; pad++) {
    // The groups that depend on what stands before or after are left out.
    const b = Buffer.concat([Buffer.alloc(pad), secret]).toString('base64').slice(4, -4)
    // Fewer letters than this are met by chance in sealed data.
    if (b.length >= 12) out.push(Buffer.from(b), Buffer.from(b.replaceAll('+', '-').replaceAll('/', '_')))
  }
  return out
}

const DAMAGED = 'The file does not open: it was changed or damaged, or the key is wrong'

test('each kind opens in place, and nothing readable leaves the browser', async ({ browser, baseURL }, info) => {
  test.setTimeout(300_000)
  const v = await vault(browser, info, baseURL!)
  const { page } = v
  const findings: Finding[] = []
  const shoot = async (name: string) => {
    await shot(page, info, name)
    if (info.project.name === 'phone' || info.project.name === 'iphone') findings.push(...await audit(page, info, name))
  }
  const png = fixture('sunset.png')
  const pdf = fixture('doc.pdf')
  const clip = fixture('clip.webm')
  const tone = wav(2)
  const text = 'Heliotrope ledger: the seventh account is under the lighthouse.\n'
  const code = 'package main\n\nconst quarrySong = "tangerine anvil"\n'
  const md = '# Marzipan protocol\n\nMeet at the *observatory gate*.\n\n![vermilion map](vermilion-map.png)\n\n[cobalt annex](cobalt-annex.md)\n\n<script>window.ran = 1</script>\n'
  const html = '<!doctype html><title>x</title><script>window.ran = 1; fetch("/ran-html")</script><p>Obsidian timetable</p>'
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="80" height="60"><rect width="80" height="60" fill="teal"/><script>window.ran = 1; fetch("/ran-svg")</script><!-- juniper cipher wheel --></svg>'
  await v.add(
    { name: 'Saffron-photo.png', mimeType: 'image/png', buffer: png },
    { name: 'Saffron-drawing.svg', mimeType: 'image/svg+xml', buffer: Buffer.from(svg) },
    { name: 'Tamarind-tickets.pdf', mimeType: 'application/pdf', buffer: pdf },
    { name: 'Fennel-notes.txt', mimeType: 'text/plain', buffer: Buffer.from(text) },
    { name: 'Fennel-main.go', mimeType: 'application/octet-stream', buffer: Buffer.from(code) },
    { name: 'Cardamom-plan.md', mimeType: 'text/markdown', buffer: Buffer.from(md) },
    { name: 'Sorrel-page.html', mimeType: 'text/html', buffer: Buffer.from(html) },
    { name: 'Lovage-clip.webm', mimeType: 'video/webm', buffer: clip },
    { name: 'Lovage-tone.wav', mimeType: 'audio/wav', buffer: tone },
  )

  // The picture, then the next one: the drawing, whose script never runs.
  await v.open('Saffron-photo.png')
  const drawn = (name: string) => expect.poll(() => v.viewer(name).getByRole('img', { name }).evaluate((i: HTMLImageElement) => i.naturalWidth), { timeout: 30_000 }).toBeGreaterThan(0)
  await drawn('Saffron-photo.png')
  await shoot('110-e2ee-open-picture')
  await v.viewer('Saffron-photo.png').getByRole('button', { name: 'Previous' }).click()
  await drawn('Saffron-drawing.svg')
  // As data:, not an address of Hearth's own that a new tab could run.
  expect(await v.viewer('Saffron-drawing.svg').getByRole('img').getAttribute('src')).toMatch(/^data:image\/svg/)
  await v.viewer('Saffron-drawing.svg').getByRole('button', { name: 'Close' }).click()

  // The PDF.
  await v.open('Tamarind-tickets.pdf')
  const p1 = v.viewer('Tamarind-tickets.pdf').getByLabel('Page 1', { exact: true })
  await expect.poll(() => p1.evaluate((c: HTMLCanvasElement) => c.style.aspectRatio !== ''), { timeout: 30_000 }).toBe(true)
  await shoot('111-e2ee-open-pdf')
  await v.viewer('Tamarind-tickets.pdf').getByRole('button', { name: /^(Close|Back)$/ }).first().click()

  // Text and code; what would tell the server is not there.
  await v.open('Fennel-main.go')
  await expect(v.viewer('Fennel-main.go').getByText('tangerine anvil')).toBeVisible({ timeout: 30_000 })
  await expect(v.viewer('Fennel-main.go').getByRole('button', { name: 'Details' })).toHaveCount(0)
  await v.viewer('Fennel-main.go').getByRole('button', { name: 'Close' }).click()
  await v.open('Fennel-notes.txt')
  await expect(v.viewer('Fennel-notes.txt').getByText('Heliotrope ledger')).toBeVisible({ timeout: 30_000 })
  await shoot('112-e2ee-open-text')
  // Edited and saved, sealed again.
  const was = (await v.sealed('Fennel-notes.txt')).toString('hex')
  await v.viewer('Fennel-notes.txt').getByRole('button', { name: 'Edit' }).click()
  await v.viewer('Fennel-notes.txt').getByLabel('Text', { exact: true }).fill(text + 'Persimmon addendum, typed in the browser.\n')
  await v.viewer('Fennel-notes.txt').getByRole('button', { name: 'Save' }).click()
  await expect(v.viewer('Fennel-notes.txt').getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  await v.viewer('Fennel-notes.txt').getByRole('button', { name: 'Close' }).click()
  const now = await v.sealed('Fennel-notes.txt')
  expect(now.subarray(0, 4).toString()).toBe('HRTH')
  expect(now.toString('hex')).not.toBe(was)
  await v.open('Fennel-notes.txt')
  await expect(v.viewer('Fennel-notes.txt').getByText('Persimmon addendum')).toBeVisible({ timeout: 30_000 })
  await v.viewer('Fennel-notes.txt').getByRole('button', { name: 'Close' }).click()

  // Markdown drawn; its paths are not followed.
  await v.open('Cardamom-plan.md')
  const plan = v.viewer('Cardamom-plan.md')
  await expect(plan.getByRole('heading', { name: 'Marzipan protocol' })).toBeVisible({ timeout: 30_000 })
  await expect(plan.locator('article img')).toHaveCount(0)
  await expect(plan.getByRole('link', { name: 'cobalt annex' })).toHaveCount(0)
  await expect(plan.getByRole('button', { name: /Export|Dictate/ })).toHaveCount(0)
  await shoot('113-e2ee-open-markdown')
  await plan.getByRole('button', { name: 'Edit' }).click()
  await expect(plan.getByRole('button', { name: /Export|Dictate/ })).toHaveCount(0)
  await plan.getByLabel('Markdown', { exact: true }).fill(md + '\nKumquat appendix.\n')
  await plan.getByRole('button', { name: 'Save' }).click()
  await expect(plan.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  await plan.getByRole('button', { name: 'Close' }).click()

  // A page is its source.
  await v.open('Sorrel-page.html')
  await expect(v.viewer('Sorrel-page.html').getByText('<p>Obsidian timetable</p>')).toBeVisible({ timeout: 30_000 })
  await v.viewer('Sorrel-page.html').getByRole('button', { name: 'Close' }).click()

  // Video and sound, through the relay.
  for (const [name, kind] of [['Lovage-clip.webm', 'video'], ['Lovage-tone.wav', 'audio']] as const) {
    await v.open(name)
    const player = v.viewer(name).frameLocator('iframe').locator(kind)
    await expect.poll(() => player.evaluate((m: HTMLMediaElement) => m.readyState), { timeout: 30_000 }).toBeGreaterThanOrEqual(1)
    expect(await player.evaluate((m: HTMLMediaElement) => m.duration)).toBeGreaterThan(0)
    expect(await player.evaluate((m: HTMLMediaElement) => m.currentSrc)).toContain('/e/player/stream/')
    await shoot(kind === 'video' ? '114-e2ee-open-video' : '115-e2ee-open-sound')
    await v.viewer(name).getByRole('button', { name: 'Close' }).click()
  }
  expect(await page.evaluate(() => 'ran' in window)).toBe(false)

  // What the browser sent, all of it.
  const keys = await page.evaluate(() => [...(window as unknown as { sealedKeys: Set<string> }).sealedKeys])
  expect(keys.length).toBeGreaterThanOrEqual(10) // each file's and the folder's
  const secrets: [string, Buffer][] = [
    ...['Heliotrope ledger', 'Persimmon addendum', 'tangerine anvil', 'Marzipan protocol', 'observatory gate', 'Kumquat appendix', 'vermilion-map', 'cobalt-annex',
      'Obsidian timetable', 'juniper cipher wheel', 'Saffron-photo.png', 'Saffron-drawing.svg', 'Tamarind-tickets.pdf', 'Fennel-notes.txt', 'Fennel-main.go',
      'Cardamom-plan.md', 'Sorrel-page.html', 'Lovage-clip.webm', 'Lovage-tone.wav', 'ran-html', 'ran-svg', passphrase]
      .map((s): [string, Buffer] => [s, Buffer.from(s)]),
    ...([['picture', png], ['PDF', pdf], ['video', clip], ['sound', tone]] as const).map(([n, b]): [string, Buffer] => [n, b.subarray(b.length >> 1, (b.length >> 1) + 48)]),
    ...keys.map((k, i): [string, Buffer] => [`key ${i}`, Buffer.from(k, 'hex')]),
  ]
  const leaks: string[] = []
  for (const [what, secret] of secrets) {
    const looks = forms(secret)
    for (const s of v.net.sent) if (looks.some((l) => s.bytes.includes(l))) leaks.push(`${what} in ${s.method} ${s.url}`)
  }
  expect(leaks).toEqual([])
  // The check can see: the sealed uploads went through the same proxy, and
  // a server name is found in it.
  expect(v.net.sent.some((s) => s.method === 'PUT' && s.bytes.includes(Buffer.from('HRTH')))).toBe(true)
  // No preview, search, Office or conversion was asked for these files.
  const asked = v.net.sent.map((s) => s.url).filter((u) => /\/files\/(preview|thumb)|\/office\/open|\/documents\/|\/dictate/.test(u))
  expect(asked).toEqual([])
  expect(findings).toEqual([])
  expect(v.bad).toEqual([])
  await v.close()
})

test('a file changed meanwhile: the save asks, and both are kept', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const v = await vault(browser, info, baseURL!)
  await v.add({ name: 'Minutes.txt', mimeType: 'text/plain', buffer: Buffer.from('first\n') })
  await v.open('Minutes.txt')
  const d = v.viewer('Minutes.txt')
  await d.getByRole('button', { name: 'Edit' }).click()
  const write = (t: string) => d.getByLabel('Text', { exact: true }).fill(t)
  const save = async (t: string) => {
    const was = (await v.list())[0].etag
    await write(t)
    await d.getByRole('button', { name: 'Save' }).click()
    await expect.poll(async () => (await v.list())[0].etag, { timeout: 30_000 }).not.toBe(was)
    await expect(d.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  }
  await save('second\n')
  const second = await v.sealed('Minutes.txt')
  await save('third\n')
  // Another device stores content of its own (the second again, sealed
  // under the file's key) while this one is writing.
  await write('mine\n')
  expect((await v.put('Minutes.txt', second)).ok()).toBe(true)
  await d.getByRole('button', { name: 'Save' }).click()
  await expect(d.getByText('The file changed meanwhile')).toBeVisible({ timeout: 30_000 })
  await d.getByRole('button', { name: 'Keep both' }).click()
  const copy = v.viewer('Minutes (2).txt')
  await expect(copy.getByText('mine')).toBeVisible({ timeout: 30_000 })
  await copy.getByRole('button', { name: 'Close' }).click()
  await v.open('Minutes.txt')
  await expect(d.getByText('second')).toBeVisible({ timeout: 30_000 })
  await d.getByRole('button', { name: 'Close' }).click()
  // The copy went up sealed, under a random name.
  for (const c of await v.list()) expect(c.name).toMatch(/^[0-9a-f]{32}$/)
  expect(await v.list()).toHaveLength(2)
  expect(v.bad).toEqual([])
  await v.close()
})

test('damaged files and a wrong key say so', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const v = await vault(browser, info, baseURL!)
  await v.add(
    { name: 'a.txt', mimeType: 'text/plain', buffer: Buffer.from('intact text') },
    { name: 'b.png', mimeType: 'image/png', buffer: fixture('sunset.png') },
    { name: 'c.pdf', mimeType: 'application/pdf', buffer: fixture('doc.pdf') },
    { name: 'd.wav', mimeType: 'audio/wav', buffer: wav(1) },
    { name: 'e.txt', mimeType: 'text/plain', buffer: Buffer.from('another file') },
  )
  // One bit of the content.
  for (const name of ['a.txt', 'b.png', 'c.pdf', 'd.wav']) {
    const b = await v.sealed(name)
    b[b.length - 20] ^= 1
    expect((await v.put(name, b)).ok()).toBe(true)
  }
  // Another file's bytes: whole, but this file's key does not open them.
  expect((await v.put('e.txt', await v.sealed('b.png'))).ok()).toBe(true)
  // Plain content never gets that far.
  const plain = await v.put('e.txt', Buffer.from('plain text from a program without the keys'))
  expect(plain.status()).toBe(409)
  expect((await plain.json()).code).toBe('crypt_not_sealed')
  // The folder as it now is.
  await go(v.page, '/files')
  await expect(v.page.getByRole('link', { name: 'Vault' }).first()).toBeVisible()
  await go(v.page, '/files/all/Vault')
  for (const name of ['a.txt', 'b.png', 'c.pdf', 'd.wav', 'e.txt']) {
    await v.open(name)
    const d = v.viewer(name)
    await expect(d.getByRole('alert').first()).toContainText(DAMAGED, { timeout: 30_000 })
    await expect(d.locator('pre, textarea, img, canvas')).toHaveCount(0)
    if (name === 'b.png') await shot(v.page, info, '116-e2ee-open-damaged')
    await d.getByRole('button', { name: 'Close' }).click()
    await expect(d).toHaveCount(0)
  }
  expect(v.bad).toEqual([])
  await v.close()
})

test('a long recording plays in parts; what is too large says so', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const v = await vault(browser, info, baseURL!)
  await v.add({ name: 'Lecture.wav', mimeType: 'audio/wav', buffer: wav(150) }) // 27 MB
  v.net.sent.length = 0
  await v.open('Lecture.wav')
  const audio = v.viewer('Lecture.wav').frameLocator('iframe').locator('audio')
  await expect.poll(() => audio.evaluate((m: HTMLMediaElement) => m.readyState), { timeout: 30_000 }).toBeGreaterThanOrEqual(1)
  expect(Math.round(await audio.evaluate((m: HTMLMediaElement) => m.duration))).toBe(150)
  await audio.evaluate((m: HTMLMediaElement) => { m.pause(); m.currentTime = 140 })
  await expect.poll(() => audio.evaluate((m: HTMLMediaElement) => !m.seeking && m.readyState >= 2), { timeout: 30_000 }).toBe(true)
  // Every read of it asked for a part, none larger than a few chunks.
  const reads = v.net.sent.filter((s) => s.method === 'GET' && s.url.startsWith('/api/v1/files/content'))
  expect(reads.length).toBeGreaterThan(1)
  for (const r of reads) {
    const m = /"range":"bytes=(\d+)-(\d+)"/.exec(r.bytes.toString())
    expect(m, r.bytes.toString()).not.toBeNull()
    expect(Number(m![2]) - Number(m![1])).toBeLessThan(6 * 1024 * 1024)
  }
  await v.viewer('Lecture.wav').getByRole('button', { name: 'Close' }).click()

  // Over the limit (told by the listing, so that no such file is needed).
  await v.add({ name: 'Poster.png', mimeType: 'image/png', buffer: fixture('photo.png') })
  await v.page.route('**/api/v1/files/list?*', async (r) => {
    const res = await r.fetch()
    const body = await res.json()
    for (const c of body.children ?? []) c.size = 300 * 1024 * 1024
    await r.fulfill({ response: res, json: body })
  })
  await go(v.page, '/files')
  await expect(v.page.getByRole('link', { name: 'Vault' }).first()).toBeVisible()
  await go(v.page, '/files/all/Vault')
  await v.open('Poster.png')
  await expect(v.viewer('Poster.png').getByRole('status')).toContainText('over the 100 MB that can be opened here')
  await expect(v.viewer('Poster.png').getByRole('button', { name: 'Download' }).last()).toBeVisible()
  await shot(v.page, info, '117-e2ee-open-too-large')
  expect(v.bad).toEqual([])
  await v.close()
})

test('without the relay, sound is opened whole', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const v = await vault(browser, info, baseURL!, { relay: false })
  await v.add({ name: 'Tone.wav', mimeType: 'audio/wav', buffer: wav(2) })
  await v.open('Tone.wav')
  const audio = v.viewer('Tone.wav').locator('audio')
  await expect.poll(() => audio.evaluate((m: HTMLMediaElement) => m.readyState), { timeout: 30_000 }).toBeGreaterThanOrEqual(1)
  expect(await audio.evaluate((m: HTMLMediaElement) => m.currentSrc)).toMatch(/^blob:/)
  await v.close()
})
