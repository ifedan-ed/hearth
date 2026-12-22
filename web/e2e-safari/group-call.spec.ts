// Three people in one call, one of them on the Mac's own Safari (driven
// by safaridriver, whose sessions have a stand-in camera and microphone),
// the other two on Chromium, in every order of coming in and all at once.
// Everyone lists the other two, and decodes pictures and sound from each,
// before and after the call's key changes. It runs the web app's own call
// code (main.tsx) against a real LiveKit; Hearth's server is not there.
//
// Why a Mac: WebKit has encoded transforms, which an encrypted call
// needs, only on Apple's systems, so the Linux WebKit of the other specs
// cannot join a call (e2e/talk-group-call.spec.ts holds that).
import { createHmac, randomBytes } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { createServer, type Server } from 'node:http'
import { extname, join, normalize } from 'node:path'
import { chromium, expect, test, type Browser } from '@playwright/test'

const PAGE = join(import.meta.dirname, '../../.work/safari-page')
const LIVEKIT = process.env.SAFARI_LIVEKIT_URL!
const SECRET = process.env.SAFARI_LIVEKIT_SECRET!
const DRIVER = 'http://127.0.0.1:4445'

// Tab is a browser's page as this spec uses it: it runs one of the page's
// harness functions with one plain argument.
type Tab = { run<T>(fn: string, arg?: unknown): Promise<T>; close(): Promise<void> }
type Sees = { tiles: string[]; videos: number; phase?: string; note?: string; encrypted?: boolean; muteAudio?: boolean; others: Record<string, { frames: number; sound: number; tracks: string[] }> }

let server: Server
let base = ''
let chrome: Browser
test.beforeAll(async () => {
  const types: Record<string, string> = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' }
  server = createServer((req, res) => {
    const path = normalize(new URL(req.url!, 'http://x').pathname)
    readFile(join(PAGE, path === '/' ? 'index.html' : path)).then(
      (b) => res.writeHead(200, { 'Content-Type': types[extname(path)] ?? (path === '/' ? 'text/html' : 'application/octet-stream') }).end(b),
      () => res.writeHead(404).end())
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  base = `http://localhost:${(server.address() as { port: number }).port}/`
  chrome = await chromium.launch({ args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required'] })
})
test.afterAll(async () => {
  await chrome?.close()
  server?.close()
})

async function chromiumTab(who: string): Promise<Tab> {
  const ctx = await chrome.newContext({ permissions: ['camera', 'microphone'] })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${who}] ${e.message}`))
  page.on('console', (m) => ['error', 'warning'].includes(m.type()) && console.log(`[${who}] ${m.text().slice(0, 400)}`))
  await page.goto(base)
  await page.waitForFunction(() => 'harness' in globalThis)
  return {
    run: (fn, arg) => page.evaluate(([f, a]) => (globalThis as unknown as { harness: Record<string, (x: unknown) => Promise<never>> }).harness[f as string](a), [fn, arg] as const),
    close: () => ctx.close(),
  }
}

// safariTab is a window of the Mac's own Safari, by WebDriver.
async function safariTab(): Promise<Tab> {
  const wd = async (method: string, path: string, body?: unknown) => {
    const res = await fetch(DRIVER + path, { method, body: body === undefined ? undefined : JSON.stringify(body), headers: { 'Content-Type': 'application/json' } })
    const { value } = await res.json() as { value: { error?: string; message?: string } & Record<string, unknown> }
    if (!res.ok) throw new Error(`safaridriver ${method} ${path}: ${value?.error} ${value?.message}`)
    return value
  }
  const { sessionId } = await wd('POST', '/session', { capabilities: { alwaysMatch: {
    browserName: 'safari', // The page is on plain http://localhost. Safari's own filtering of
    // its addresses stays on, as for everyone.
    'webkit:WebRTC': { DisableInsecureMediaCapture: true } } } }) as unknown as { sessionId: string }
  const at = `/session/${sessionId}`
  await wd('POST', `${at}/timeouts`, { script: 60_000 })
  await wd('POST', `${at}/url`, { url: base })
  const run = async <T,>(fn: string, arg?: unknown) => {
    const got = await wd('POST', `${at}/execute/async`, {
      script: `const [fn, arg, done] = arguments
        const go = () => window.harness ? window.harness[fn](arg) : new Promise((r) => setTimeout(r, 100)).then(go)
        Promise.resolve().then(go).then((v) => done({ v }), (e) => done({ e: String(e && e.stack || e) }))`,
      args: [fn, arg ?? null],
    }) as unknown as { v: T; e?: string }
    if (got.e) throw new Error(`Safari: ${got.e}`)
    return got.v
  }
  return { run, close: async () => { await wd('DELETE', at) } }
}

function token(room: string, identity: string, name: string) {
  const b64 = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url')
  const now = Math.floor(Date.now() / 1000)
  const body = `${b64({ alg: 'HS256', typ: 'JWT' })}.${b64({ iss: 'safari', sub: identity, name, nbf: now - 10, exp: now + 600,
    video: { room, roomJoin: true, canSubscribe: true, canPublish: true, canPublishData: true, canUpdateOwnMetadata: true } })}`
  return `${body}.${createHmac('sha256', SECRET).update(body).digest('base64url')}`
}

const names = ['Ada', 'Ben', 'Cleo']
const ids = ['1', '2', '3']
// Ben is the one on Safari: last, in the middle, first, and all at once.
for (const [title, order, together] of [
  ['Ada, Cleo, Ben', [0, 2, 1], false], ['Ada, Ben, Cleo', [0, 1, 2], false], ['Ben, Ada, Cleo', [1, 0, 2], false], ['all at once', [0, 1, 2], true],
] as const) test(`everyone lists, sees and hears everyone: ${title}`, async () => {
  const tabs: Tab[] = []
  try {
    tabs.push(await chromiumTab('Ada'), await safariTab(), await chromiumTab('Cleo'))
    const can = await tabs[1].run<{ transform: boolean; peer: boolean; agent: string }>('can')
    console.log(`Ben's browser: ${JSON.stringify(can)}`)
    expect(can.transform, 'encoded transforms, which an encrypted call needs').toBe(true)
    const room = `group-${order.join('')}-${together}`
    const key = [...randomBytes(32)]
    const enter = async (i: number) => {
      const got = await tabs[i].run<{ phase?: string; note?: string }>('enter', { url: LIVEKIT, token: token(room, ids[i], names[i]), key })
      if (got.phase !== 'in') console.log(`${names[i]}: ${JSON.stringify(got)}`)
      expect(got, `${names[i]} is in the call`).toMatchObject({ phase: 'in', mic: true, camera: true })
    }
    if (together) await Promise.all(order.map(enter))
    else for (const i of order) await enter(i)

    const all = async (when: string) => {
      for (const i of [0, 1, 2]) {
        const sees = () => tabs[i].run<Sees>('sees')
        await expect.poll(async () => (await sees()).tiles, { timeout: 30_000, message: `${names[i]} lists all three, ${when}` }).toEqual(ids)
        const was = (await sees()).others
        try {
          for (const id of ids.filter((x) => x !== ids[i])) {
            const who = `${names[i]} from ${names[ids.indexOf(id)]}, ${when}`
            await expect.poll(async () => ((await sees()).others[id]?.frames ?? 0) - (was[id]?.frames ?? 0), { timeout: 30_000, message: `pictures: ${who}` }).toBeGreaterThan(5)
            await expect.poll(async () => ((await sees()).others[id]?.sound ?? 0) - (was[id]?.sound ?? 0), { timeout: 30_000, message: `sound: ${who}` }).toBeGreaterThan(0)
          }
        } finally {
          console.log(`${when}: ${names[i]} ${JSON.stringify(await sees())}`)
        }
        expect((await sees()).encrypted, `${names[i]}: encrypted`).toBe(true)
      }
    }
    await all('at first')
    // Someone left the chat: the call moves to its next key.
    const next = { key: [...randomBytes(32)], seq: 2, n: 1 }
    expect(await Promise.all(tabs.map((t) => t.run('move', next)))).toEqual([2, 2, 2])
    await all('after the key changed')
  } finally {
    await Promise.all(tabs.map((t) => t.close().catch((e: unknown) => console.log(`close: ${String(e)}`))))
  }
})
