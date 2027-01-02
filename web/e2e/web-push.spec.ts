// Browser notifications by Web Push (internal/push web.go, public/sw.js,
// shell/webPush.ts), against a stand-in push service on the port the
// config chose (E2E_WEBPUSH_PORT; the server allows it as
// PUSH_WEB_TEST_SERVICE). The browser's own push service cannot be reached
// from a test, so the Push API's subscription is a stand-in too: its keys
// are the test's, which decrypts what Hearth sent as the browser would
// (RFC 8291) and hands it to the service worker as the browser does. In
// Chromium, where Playwright reaches service workers, the worker's push
// and press are checked. Firefox and WebKit check the subscription and
// what Hearth sends. A WebKit run that needs a stand-in for an existing
// notification grant identifies it in the test report and the log.
import { createDecipheriv, createECDH, hkdfSync, randomBytes } from 'node:crypto'
import { createServer, type IncomingHttpHeaders, type Server } from 'node:http'
import { expect, test, type Page, type Worker } from '@playwright/test'
import { adminPassword, api, gotoSettings, isIPhone, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, deliver, message, openMail, releaseMail, row } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

// Chromium's headless shell has no notifications (the permission is
// always denied): Chromium itself, in its new headless mode, has.
test.use({ channel: async ({ browserName }, use) => use(browserName === 'chromium' ? 'chromium' : undefined) })

type Got = { path: string, headers: IncomingHttpHeaders, body: Buffer }
type Sent = { kind: string, title: string, body?: string, tag: string, url: string, account?: number, mailbox?: string, room?: number }

// The stand-in push service: it keeps each request and answers 201.
const got: Got[] = []
let service: Server
test.beforeAll(async () => {
  service = createServer((req, res) => {
    const parts: Buffer[] = []
    req.on('data', (c: Buffer) => parts.push(c))
    req.on('end', () => {
      got.push({ path: req.url ?? '', headers: req.headers, body: Buffer.concat(parts) })
      res.writeHead(201).end()
    })
  })
  await new Promise<void>((resolve) => service.listen(Number(process.env.E2E_WEBPUSH_PORT), '127.0.0.1', resolve))
})
test.afterAll(() => new Promise<void>((resolve) => service.close(() => resolve())))

const b64u = (b: Buffer) => b.toString('base64url')

// browserKeys is a subscription's keys, held by the test.
function browserKeys() {
  const ecdh = createECDH('prime256v1')
  ecdh.generateKeys()
  return { ecdh, auth: randomBytes(16) }
}

// open is RFC 8291 section 3.4 read backwards: what the browser does with
// a message before handing it to the service worker.
function open(body: Buffer, k: ReturnType<typeof browserKeys>): Sent {
  const salt = body.subarray(0, 16), idlen = body[20], asPublic = body.subarray(21, 21 + idlen)
  const shared = k.ecdh.computeSecret(asPublic)
  const ikm = Buffer.from(hkdfSync('sha256', shared, k.auth, Buffer.concat([Buffer.from('WebPush: info\0'), k.ecdh.getPublicKey(), asPublic]), 32))
  const cek = Buffer.from(hkdfSync('sha256', ikm, salt, Buffer.from('Content-Encoding: aes128gcm\0'), 16))
  const nonce = Buffer.from(hkdfSync('sha256', ikm, salt, Buffer.from('Content-Encoding: nonce\0'), 12))
  const sealed = body.subarray(21 + idlen)
  const d = createDecipheriv('aes-128-gcm', cek, nonce)
  d.setAuthTag(sealed.subarray(sealed.length - 16))
  const plain = Buffer.concat([d.update(sealed.subarray(0, sealed.length - 16)), d.final()])
  return JSON.parse(plain.subarray(0, plain.lastIndexOf(2)).toString())
}

// standInSubscription makes the page's Push API answer with the test's
// subscription, and records every notification a page raises itself
// (there must be none: the worker shows them).
async function standInSubscription(page: Page, origin: string, endpoint: string, k: ReturnType<typeof browserKeys>) {
  await page.addInitScript(({ origin, endpoint, p256dh, auth }) => {
    if (location.origin !== origin || !isSecureContext || window !== top || !('Notification' in window)) return
    const w = window as unknown as { __pageNotes: string[] }
    w.__pageNotes = []
    // Keep the native constructor as the receiver of static getters
    // (especially permission). A subclass reads them with a different
    // receiver. Count attempts even if the native constructor throws.
    window.Notification = new Proxy(window.Notification, {
      get: (target, key) => Reflect.get(target, key, target),
      construct(target, args) {
        w.__pageNotes.push(args[0])
        return Reflect.construct(target, args)
      },
    })
    if (typeof PushManager === 'undefined') return
    const sub = {
      endpoint, expirationTime: null, options: {},
      toJSON: () => ({ endpoint, expirationTime: null, keys: { p256dh, auth } }),
      unsubscribe: async () => { localStorage.removeItem('e2e-sub'); return true },
    }
    PushManager.prototype.getSubscription = async () => (localStorage.getItem('e2e-sub') ? sub : null) as unknown as PushSubscription
    PushManager.prototype.subscribe = async (o?: PushSubscriptionOptionsInit) => {
      localStorage.setItem('e2e-asked', JSON.stringify({ visible: o?.userVisibleOnly === true, keyBytes: (o?.applicationServerKey as Uint8Array).byteLength }))
      localStorage.setItem('e2e-sub', '1')
      return sub as unknown as PushSubscription
    }
  }, { origin, endpoint, p256dh: b64u(k.ecdh.getPublicKey()), auth: b64u(k.auth) })
}

// In some WebKit builds Playwright accepts the grant, yet the page's
// Notification.permission still says 'default'. Emulate only the prior
// permission on this test page. Leave grants and refusals untouched.
async function standInWebKitGrant(page: Page, origin: string) {
  const state = await page.evaluate(async () => {
    if (!navigator.permissions) return 'unavailable'
    try { return (await navigator.permissions.query({ name: 'notifications' })).state } catch (e) {
      if (e instanceof TypeError || (e instanceof DOMException && e.name === 'NotSupportedError')) return 'unavailable'
      throw e
    }
  })
  expect(state, 'WebKit did not refuse notifications').not.toBe('denied')
  await page.addInitScript((origin) => {
    if (location.origin !== origin || !isSecureContext || window !== top) return
    window.Notification = new Proxy(window.Notification, {
      get(target, key) {
        const value = Reflect.get(target, key, target)
        if (key !== 'permission' || value !== 'default') return value
        Reflect.set(window, '__webKitGrantUsed', true)
        return 'granted'
      },
    })
  }, origin)
  // The shell samples permission once on startup. Give it a fresh load
  // with the pre-authorised state, the same path as the native grant.
  await page.reload()
  await signedIn(page)
  const observed = await page.evaluate(() => ({
    permission: Notification.permission, simulated: Reflect.get(window, '__webKitGrantUsed') === true,
  }))
  if (observed.simulated) {
    const description = `WebKit notification grant simulated on localhost. Native permission was default (Permissions API ${state}). No browser prompt tested.`
    test.info().annotations.push({ type: 'simulated-permission', description })
    console.log(description)
  }
  expect(observed.permission, 'WebKit pre-authorised notification state after reload').toBe('granted')
}

// sentTo waits for Hearth's next message to an endpoint matching what,
// and opens it.
async function sentTo(path: string, k: ReturnType<typeof browserKeys>, what: (m: Sent) => boolean): Promise<{ m: Sent, headers: IncomingHttpHeaders }> {
  let found: { m: Sent, headers: IncomingHttpHeaders } | undefined
  await expect.poll(() => {
    for (const g of got.filter((x) => x.path === path)) {
      const m = open(g.body, k)
      if (what(m)) found = { m, headers: g.headers }
    }
    return !!found
  }, { timeout: 20_000 }).toBe(true)
  return found!
}

// worker is Hearth's service worker as Playwright reaches it (Chromium).
async function worker(page: Page): Promise<Worker> {
  const sw = () => page.context().serviceWorkers().find((w) => new URL(w.url()).pathname === '/sw.js')
  await expect.poll(() => !!sw()).toBe(true)
  return sw()!
}

// pushIn hands a message to the worker as the browser does on a push.
async function pushIn(w: Worker, m: Sent) {
  await w.evaluate((data) => {
    // An event made here is not the browser's: the worker's waitUntil
    // refuses it, but the handler has started its work by then, and the
    // test waits on the notifications it leaves.
    self.dispatchEvent(new PushEvent('push', { data }))
  }, JSON.stringify(m))
}

const shown = (page: Page) => page.evaluate(async () =>
  (await (await navigator.serviceWorker.ready).getNotifications()).map((n) => ({ title: n.title, body: n.body, tag: n.tag, stays: n.requireInteraction, icon: n.icon })))

test('browser notifications: subscribe, new mail by Web Push, shown by the service worker, a press opens it', async ({ page, context, baseURL, browserName }, info) => {
  const origin = new URL(baseURL!).origin
  expect(origin, 'grant only on the local test server').toBe(`http://localhost:${Number(process.env.E2E_PORT ?? 18930)}`)
  const [one, two] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'wp')
  const u = await makeUser(baseURL!, who, { displayName: 'Wren Push' })
  await connect(baseURL!, who, password, [one])
  // WebKit applies permission overrides per page. Give it a document on
  // the test origin before applying the override, then sign in normally.
  if (browserName === 'webkit') {
    await page.goto('/')
    expect(await page.evaluate(() => ({ origin: location.origin, secure: isSecureContext }))).toEqual({ origin, secure: true })
  }
  await context.grantPermissions(['notifications'], { origin })
  const k = browserKeys()
  const path = `/push/${who}`
  await standInSubscription(page, origin, `http://127.0.0.1:${process.env.E2E_WEBPUSH_PORT}${path}`, k)
  let keyStatus: number | null = null
  let saved: { method: string, status: number } | null = null
  page.on('response', (r) => {
    const path = new URL(r.url()).pathname
    if (path === '/api/v1/push/web/key') keyStatus = r.status()
    if (path === '/api/v1/push/web') saved = { method: r.request().method(), status: r.status() }
  })
  // The browser stores its subscription before Hearth even receives the
  // PUT. Check each change on both sides before toggling again or sending
  // mail. The intervening DELETE also rules out reusing the initial PUT.
  const savedByHearth = (method: 'PUT' | 'DELETE') =>
    expect.poll(() => saved, { message: `Hearth acknowledged Web Push ${method}` }).toEqual({ method, status: 204 })
  page.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') console.log(`web-push page ${m.type()}: ${m.text()}`) })
  page.on('pageerror', (e) => console.log(`web-push page error: ${e.message}`))
  await signIn(page, who, password)
  await signedIn(page)
  const native = await page.evaluate(() => ({
    origin: location.origin, secure: isSecureContext, push: 'PushManager' in window,
    worker: 'serviceWorker' in navigator, permission: globalThis.Notification?.permission,
  }))
  // An iPhone's browser has Web Push only in an app on the home screen,
  // which no test engine is: a page there has no PushManager.
  test.skip(!native.push && isIPhone(info), 'no Web Push in a page on an iPhone')
  expect(native).toMatchObject({ origin, secure: true, push: true, worker: true })
  if (browserName === 'webkit' && native.permission === 'default') await standInWebKitGrant(page, origin)
  else expect(native.permission, 'notification grant on the signed-in origin').toBe('granted')

  // Notifications allowed already and the switch on (its default): the
  // page subscribes by itself once idle (as for everyone who had them on
  // before Web Push), with Hearth's key, visible notifications only.
  // (Read from storage: the subscribing may happen on a page loaded before this one.)
  const asked = () => page.evaluate(async (keyStatus) => {
    const request = localStorage.getItem('e2e-asked')
    if (request) return JSON.parse(request)
    // The shell keeps notifications best-effort while idle. If it never
    // subscribes, show how far it got without registering a worker here.
    const reg = await navigator.serviceWorker.getRegistration()
    return {
      worker: reg?.active?.state ?? reg?.waiting?.state ?? reg?.installing?.state ?? 'missing',
      pushManager: !!reg?.pushManager,
      keyStatus,
    }
  }, keyStatus)
  await expect.poll(asked, { timeout: 20_000 }).toEqual({ visible: true, keyBytes: 65 })
  await savedByHearth('PUT')
  // Turned off and on again in Settings.
  await gotoSettings(page, 'Profile')
  const sw = page.getByRole('switch', { name: 'Notifications in this browser' })
  await expect(sw).toBeChecked()
  await sw.click()
  await expect(sw).not.toBeChecked()
  await expect.poll(() => page.evaluate(() => localStorage.getItem('e2e-sub'))).toBe(null)
  await savedByHearth('DELETE')
  await sw.click()
  await expect(sw).toBeChecked()
  await expect.poll(() => page.evaluate(() => localStorage.getItem('e2e-sub'))).toBe('1')
  await savedByHearth('PUT')

  // New mail on another screen: Hearth sends it to the browser's push
  // service, encrypted for it, signed with its VAPID key.
  const mark = unique(info, 'p')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Waiting ${mark}`, text: 'Already here.' }))
  await expect(async () => {
    await page.goto('/files')
    await expect(page).toHaveTitle(/^\(\d+\+?\) /, { timeout: 5_000 })
  }).toPass({ timeout: 30_000 })
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Ping ${mark}`, text: 'Are you there?' }))
  const { m, headers } = await sentTo(path, k, (x) => x.kind === 'mail' && !!x.body?.includes(`Ping ${mark}`))
  expect(m).toMatchObject({ title: 'Test Two' })
  expect(m.url).toMatch(/^\/mail\?open=\d+:/)
  expect(headers['content-encoding']).toBe('aes128gcm')
  expect(headers.authorization).toMatch(/^vapid t=[\w-]+\.[\w-]+\.[\w-]+, k=[\w-]{87}$/)
  expect(Number(headers.ttl)).toBeGreaterThan(0)

  if (browserName === 'chromium') {
    // The worker shows it with another app's options (the browser's timed
    // notification: not asked to stay); the page raised nothing itself.
    const w = await worker(page)
    await pushIn(w, m)
    await expect.poll(() => shown(page)).toEqual([expect.objectContaining({ title: 'Test Two', stays: false, tag: m.tag, icon: expect.stringMatching(/\/notification-icon\.png$/) })])
    // The same message again (two tabs, a retry) replaces it: still one.
    await pushIn(w, m)
    await page.waitForTimeout(300)
    expect((await shown(page)).length).toBe(1)

    // A press opens the message in this tab, with its router (no reload).
    await page.evaluate(() => { (window as unknown as { __same: boolean }).__same = true })
    await w.evaluate(async () => {
      const g = self as unknown as ServiceWorkerGlobalScope
      const [n] = await g.registration.getNotifications()
      g.dispatchEvent(new NotificationEvent('notificationclick', { notification: n }))
    })
    await expect(page).toHaveURL(/\/mail\?open=\d+:/)
    await expect(page.getByRole('region', { name: 'Conversation' }).getByRole('heading', { name: `Ping ${mark}` })).toBeVisible()
    expect(await page.evaluate(() => (window as unknown as { __same?: boolean }).__same)).toBe(true)
    await expect.poll(() => shown(page)).toEqual([])

    // With this tab in front on that mailbox, new mail shows in the list
    // and nowhere else (when the browser reports the tab in front).
    await openMail(page)
    await expect(row(page, `Ping ${mark}`)).toBeVisible()
    await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Here ${mark}`, text: 'In view.' }))
    const here = (await sentTo(path, k, (x) => !!x.body?.includes(`Here ${mark}`))).m
    await expect(row(page, `Here ${mark}`)).toBeVisible()
    const inFront = await w.evaluate(async () => (await (self as unknown as ServiceWorkerGlobalScope).clients.matchAll({ type: 'window' })).some((c) => c.focused))
    await pushIn(w, here)
    await page.waitForTimeout(1000)
    if (inFront) expect(await shown(page)).toEqual([])
    else console.log('web-push: the browser does not report the tab in front; the in-view rule is not checked here')

    // A bell notification read elsewhere leaves the notification centre.
    const admin = await api(baseURL!, 'admin', adminPassword())
    const g = await admin.call('POST', '/admin/groups', { name: unique(info, 'Bell ') })
    await admin.call('PATCH', `/admin/users/${u.id}`, { groupIds: [g.id] })
    await admin.dispose()
    const bell = (await sentTo(path, k, (x) => x.kind === 'bell')).m
    expect(bell).toMatchObject({ kind: 'bell', body: expect.stringMatching(/^Added to the group Bell /) })
    expect(bell.tag).toMatch(/^hearth-n:\d+$/)
    // Shown while away (what the worker does with no tab in front).
    await page.evaluate(async (b) => {
      await (await navigator.serviceWorker.ready).showNotification(b.title, { body: b.body, tag: b.tag })
    }, bell)
    await expect.poll(async () => (await shown(page)).map((n) => n.tag)).toEqual([bell.tag])
    const id = Number(bell.tag.split(':')[1])
    const elsewhere = await api(baseURL!, who, password)
    await elsewhere.call('POST', '/notifications/read', { id })
    await elsewhere.dispose()
    await expect.poll(() => shown(page)).toEqual([])

    // A chat's new messages: one notification per chat (its tag), left to
    // a tab in front only when that tab shows that chat.
    if (inFront) {
      await page.goto('/talk/r/424242')
      await expect(page.getByText("This chat doesn't exist, or you're not in it")).toBeVisible()
      const chat = (room: number, body: string): Sent => ({ kind: 'talk', title: 'Standup', body, tag: `hearth-talk:${room}`, url: `/talk/r/${room}`, room } as Sent)
      await pushIn(w, chat(424242, 'New message from Bob'))
      await page.waitForTimeout(500)
      expect(await shown(page)).toEqual([])
      await pushIn(w, chat(424243, 'New message from Bob'))
      await pushIn(w, chat(424243, '2 new messages'))
      await expect.poll(() => shown(page)).toEqual([expect.objectContaining({ tag: 'hearth-talk:424243', body: '2 new messages' })])
      // A stale chat notification must still let a phone return to the
      // chat list and the account menu where notifications are managed.
      await page.getByRole('button', { name: 'Back to chats' }).click()
      await expect(page).toHaveURL(/\/talk$/)
      await expect(page.getByRole('region', { name: 'Chats' })).toBeVisible()
    }
  }

  expect(await page.evaluate(() => (window as unknown as { __pageNotes: string[] }).__pageNotes)).toEqual([])

  // Turned off: Hearth forgets the browser and sends it nothing more.
  await gotoSettings(page, 'Profile')
  await page.getByRole('switch', { name: 'Notifications in this browser' }).click()
  await expect(page.getByRole('switch', { name: 'Notifications in this browser' })).not.toBeChecked()
  await expect.poll(() => page.evaluate(() => localStorage.getItem('e2e-sub'))).toBe(null)
  await savedByHearth('DELETE')
  const before = got.filter((x) => x.path === path).length
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `After ${mark}`, text: 'Off.' }))
  await page.goto('/files')
  await page.waitForTimeout(5000)
  expect(got.filter((x) => x.path === path).length).toBe(before)
  expect(policy).toEqual([])
})
