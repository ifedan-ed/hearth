// Shared steps for the end-to-end tests.
import { createHmac } from 'node:crypto'
import { expect, request, type BrowserContext, type Locator, type Page, type TestInfo } from '@playwright/test'

export const adminPassword = () => process.env.E2E_ADMIN_PASSWORD!
export const password = 'a long test password'

// bookerAddress is an address of its own for someone who books: booking
// pages send one address ten mails a day, over every test's pages.
export function bookerAddress(name: string) {
  return `${name.split(' ')[0].toLowerCase()}.${Math.random().toString(36).slice(2, 10)}@hearth.test`
}

// unique gives each test its own names, per browser project.
let n = 0
export function unique(info: TestInfo, base: string) {
  return `${base}${info.project.name[0]}${Date.now().toString(36).slice(-5)}${n++}`
}

// atRest lets an entrance or a colour's change still playing (the sign-in
// card settling in, buttons after a change of theme) finish, so what is
// pictured or measured is the screen at rest; endless animations (spinners)
// are not waited for, and a second and a half is the most.
export async function atRest(page: Page) {
  await page.evaluate(() => Promise.race([
    Promise.all(document.getAnimations().filter((a) => a.effect?.getComputedTiming().iterations !== Infinity).map((a) => a.finished.catch(() => {}))),
    new Promise((r) => setTimeout(r, 1500)),
  ])).catch(() => {})
}

// shot saves a full-width screenshot of the page as it is now, named by
// screen and project: screenshots/<project>/<name>.png. It waits for the
// network to settle, but for five seconds at most: the waiting is only so
// pictures are in the shot, and a request that never settles (a picture
// the browser refuses outright can leave a frame never "idle") must not
// use up the test's whole time.
export async function shot(page: Page, info: TestInfo, name: string) {
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await atRest(page)
  // A full-page picture makes the window as tall as the page for a
  // moment: a panel that scrolls inside it (the calendar's hours) grows,
  // its scroll drops to 0 and stays there once the window is back. The
  // places are put back after the picture, so a shot never moves what
  // the test does next (calendar.spec: a drag at 16:00 landed on 00:00
  // after the editor's shot, whenever the editor made the page taller).
  const kept = await page.evaluate(() => {
    const w = window as unknown as { shotScrolled?: Element[] }
    w.shotScrolled = [...document.querySelectorAll('*')].filter((el) => el.scrollTop > 0 || el.scrollLeft > 0)
    return w.shotScrolled.map((el) => [el.scrollTop, el.scrollLeft])
  }).catch(() => [] as number[][])
  await page.screenshot({ path: `screenshots/${info.project.name}/${name}.png`, fullPage: true, clip: await webkitClip(page, info) })
  if (kept.length) {
    await page.evaluate((at) => {
      const w = window as unknown as { shotScrolled?: Element[] }
      w.shotScrolled?.forEach((el, i) => { el.scrollTop = at[i][0]; el.scrollLeft = at[i][1] })
      delete w.shotScrolled
    }, kept).catch(() => {})
  }
}

// shotThemes is shot in the light theme and then the dark (name-light,
// name-dark), back to light after: a screen whose looks changed is
// looked at in both (AGENTS.md, Tests).
export async function shotThemes(page: Page, info: TestInfo, name: string) {
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await shot(page, info, `${name}-${scheme}`)
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

// webkitClip: Playwright's WebKit on Linux refuses a picture taller or
// wider than 32,767 device pixels ("Cannot take screenshot larger than
// 32767 pixels on any dimension", its wkPage.validateScreenshotDimension;
// Chromium and Firefox have no such limit). A long page in Safari's
// engine (a note of 300 blocks, 2x on the desktop, or a list of 200 jobs
// at an iPhone's 3x) is then pictured from its top down as far as the
// engine allows, not refused; undefined (the whole page) otherwise.
const WEBKIT_MAX_SIDE = 32767
async function webkitClip(page: Page, info: TestInfo) {
  if ((info.project.use.browserName ?? info.project.use.defaultBrowserType) !== 'webkit') return undefined
  const { w, h, dpr } = await page.evaluate(() => ({
    w: document.documentElement.scrollWidth, h: document.documentElement.scrollHeight, dpr: devicePixelRatio,
  }))
  const most = Math.floor(WEBKIT_MAX_SIDE / dpr)
  return w > most || h > most ? { x: 0, y: 0, width: Math.min(w, most), height: Math.min(h, most) } : undefined
}

// api signs in through the API (as the web app does) and returns a client
// carrying the session cookie and CSRF token.
export async function api(baseURL: string, login: string, pw: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password: pw } })
  expect(res.status(), await res.text()).toBe(200)
  const csrf = (await res.json()).csrf as string
  const call = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: { 'X-CSRF-Token': csrf } })
    if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
    return r.status() === 204 ? null : r.json()
  }
  // raw sends bytes as they are (an image for Theming).
  const raw = async (method: string, path: string, body: Buffer, type: string) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data: body, headers: { 'X-CSRF-Token': csrf, 'Content-Type': type } })
    if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
  }
  return { call, raw, dispose: () => ctx.dispose() }
}

// uploadFile puts a file in a person's files through the API and returns
// its id.
export async function uploadFile(baseURL: string, login: string, path: string, data: Buffer): Promise<number> {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  const csrf = (await res.json()).csrf as string
  const put = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: { 'X-CSRF-Token': csrf } })
  expect(put.status(), await put.text()).toBeLessThan(300)
  const id = (await put.json()).id as number
  await ctx.dispose()
  return id
}

// placeShare is the recipient's Add to My files (Files, Shared): a share
// is in their files at once unless they add shares by hand, and then it
// answers where it is; specs call it so the share's place is settled
// before they go on. login signs in with the shared test password.
export async function placeShare(baseURL: string, login: string, shareId: number) {
  const r = await api(baseURL, login, password)
  await r.call('POST', `/shares/${shareId}/place`)
  await r.dispose()
}

// hasPictures says whether the test server has the picture engine
// (scripts/build-image-engine.sh: previews, made pictures, pictures on
// slides); a spec that needs it skips without it, and runs where it is.
export async function hasPictures(baseURL: string) {
  const a = await api(baseURL, 'admin', adminPassword())
  try {
    return !!(await a.call('GET', '/auth/me')).pictures
  } finally {
    await a.dispose()
  }
}

// makeUser creates an account as the admin and returns its username.
export async function makeUser(baseURL: string, username: string, extra: Record<string, unknown> = {}) {
  const admin = await api(baseURL, 'admin', adminPassword())
  const u = await admin.call('POST', '/admin/users', { username, password, displayName: extra.displayName ?? cap(username), ...extra })
  await admin.dispose()
  return u as { id: number; username: string }
}

function cap(s: string) {
  return s[0].toUpperCase() + s.slice(1)
}

// signIn goes through the sign-in screen.
// allowLarge lets people choose the stand-in's other chat model
// (Administration, Copilot: models people may choose). People see only
// the default model and the admins' list (copilot-prefs, 2026-11-27), so
// a spec that answers with another model or picks one allows it first.
export async function allowLarge(baseURL: string) {
  const admin = await api(baseURL, 'admin', adminPassword())
  await admin.call('PUT', '/admin/copilot/people-models', { models: ['standin-large'], imageModels: [] })
  await admin.dispose()
}

export async function signIn(page: Page, login: string, pw: string) {
  await page.goto('/')
  await fillSignIn(page, login, pw)
}

// fillSignIn signs in on the sign-in page as it stands (wherever a
// signed-out visitor was sent through it): the name, Next, then the
// password on its own page.
export async function fillSignIn(page: Page, login: string, pw: string) {
  await page.getByLabel('Username or email').fill(login)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await page.getByLabel('Password', { exact: true }).fill(pw)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}

// signedIn waits for the dashboard's greeting.
export async function signedIn(page: Page) {
  await expect(page.getByRole('heading', { level: 1, name: /^Good (morning|afternoon|evening)/ })).toBeVisible()
}

// totp computes an authenticator app's code (RFC 6238) from the secret as
// the setup screen shows it.
export function totp(secret: string, offset = 0) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  let bits = ''
  for (const c of secret.replace(/[-\s]/g, '').toUpperCase()) bits += alphabet.indexOf(c).toString(2).padStart(5, '0')
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)))
  const step = Math.floor(Date.now() / 30000) + offset
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(step))
  const h = createHmac('sha1', key).update(msg).digest()
  const o = h[h.length - 1] & 15
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1000000).padStart(6, '0')
}

// openUserMenu opens the account card (the picture at the header's
// right end) and returns it.
export async function openUserMenu(page: Page) {
  await page.getByRole('button', { name: 'Account menu' }).click()
  const card = page.getByRole('dialog', { name: 'Account' })
  await expect(card).toBeVisible()
  return card
}

export async function signOut(page: Page) {
  await (await openUserMenu(page)).getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
}

// isPhone reports whether the test runs at phone width (the Chromium
// phone and the WebKit iPhones).
export const isPhone = (info: TestInfo) => (info.project.use.viewport?.width ?? 1440) < 720
// isIPhone: an iPhone project in WebKit, the everyday iphone one or
// E2E_WEBKIT's iphone-webkit (and the audit's iphone-*): no mouse, no
// folder picking, iOS's own rules.
export const isIPhone = (info: TestInfo) => info.project.name.startsWith('iphone')

// sendChat sends what is typed in a Copilot composer or an edited
// question (scope: the box holding its Send button), as the app reads the
// screen: Enter with a keyboard and mouse; on a touch screen Enter is a
// new line and Send sends, as phone chat apps have it.
export async function sendChat(page: Page, scope: Locator = page.locator('.cp-composer').last()) {
  if (await page.evaluate(() => matchMedia('(hover: none) and (pointer: coarse)').matches)) await scope.getByRole('button', { name: 'Send', exact: true }).click()
  else await page.keyboard.press('Enter')
}

// openSteps opens the Summary of an answer's steps (its thoughts and
// tool steps; Summary under the answer, the person's default "Show
// steps") and gives the sheet, whose rows are .cp-sum-row with the step's
// state as cp-step-<state> and its tool as data-tool; failed steps are
// not listed. scope is the turn, or the thread for its last one. Close it
// with closeSteps before going on in the chat.
export async function openSteps(scope: Locator): Promise<Locator> {
  const button = scope.locator('.cp-details').last()
  await expect(button).toBeVisible({ timeout: 30_000 })
  await button.click()
  const sheet = scope.page().getByRole('dialog', { name: 'Summary' })
  await expect(sheet).toBeVisible()
  return sheet
}

export async function closeSteps(sheet: Locator) {
  await sheet.getByRole('button', { name: 'Close' }).click()
  await expect(sheet).toBeHidden()
}

export async function openSources(scope: Locator) {
  const row = scope.locator('.cp-sources-row').last()
  await expect(row).toBeVisible({ timeout: 30_000 })
  if (await row.getAttribute('aria-expanded') !== 'true') await row.click()
  await expect(row).toHaveAttribute('aria-expanded', 'true')
}

// nav is an app's left navigation, opened first on a phone (where it is
// an overlay behind the toggle).
export async function nav(page: Page, label: string) {
  const n = page.getByRole('navigation', { name: label, exact: true })
  const toggle = page.getByRole('button', { name: 'Open navigation' })
  // The screen may still be loading: wait for either to show.
  await expect(n.or(toggle).first()).toBeVisible()
  // The toggle's name says the state at once (a closing navigation is
  // still visible while it slides away).
  if (await toggle.isVisible()) await toggle.click()
  await expect(n).toBeVisible()
  return n
}

// openApp opens an app as a person does: the header's launcher (the
// nine dots), then the app's tile, under "All apps" when it is not among
// the first.
export async function openApp(page: Page, name: string) {
  // An app with unread items is named "Mail, 3 unread".
  const named = new RegExp(`^${name}(, \\d+ unread)?$`)
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const all = page.getByRole('navigation', { name: 'All apps' })
  await expect(all).toBeVisible()
  const tile = all.getByRole('link', { name: named })
  if (!(await tile.count())) await all.getByRole('button', { name: 'All apps' }).click()
  await tile.click()
}

// openNew opens Files' own New menu, the one place things are made
// (Maintainer, 2026-11-25), going to Files first when elsewhere, and returns
// it.
export async function openNew(page: Page) {
  if (!/\/files(\/|$)/.test(new URL(page.url()).pathname)) await page.goto('/files')
  await page.locator('.app-frame').getByRole('button', { name: 'New', exact: true }).first().click()
  const menu = page.getByRole('menu').filter({ has: page.getByRole('menuitem', { name: 'New folder' }) })
  await expect(menu).toBeVisible()
  return menu
}

// openCopilot opens the Copilot's full screen from its panel: the
// header's button opens the panel, and the panel's button the screen.
// (Its app in the launcher opens the same screen: launcher.spec.ts.)
export async function openCopilot(page: Page) {
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  await page.getByRole('complementary', { name: 'Copilot' }).getByRole('button', { name: 'Open full screen' }).click()
  await expect(page).toHaveURL(/\/copilot(\/c\/\d+)?$/)
}

// gotoSettings opens a settings section from the account card ("Manage
// account") and the settings navigation.
export async function gotoSettings(page: Page, title: string) {
  await (await openUserMenu(page)).getByRole('link', { name: 'Manage account' }).click()
  await (await nav(page, 'Settings')).getByRole('link', { name: title, exact: true }).click()
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
}


// SHOT_STYLE is what the page logs when it sees Playwright's screenshot
// stylesheet (markShotStyle).
const SHOT_STYLE = 'hearth-e2e: the screenshot tool\'s stylesheet'

// markShotStyle runs in the page (an init script) and logs SHOT_STYLE
// each time Playwright's screenshot stylesheet comes and goes. To take a
// screenshot in Safari's engine, Playwright adds <style>body {}</style>
// to the head and removes it at once (its screenshotter, to settle
// animations); the page's policy rightly refuses it, and Safari logs the
// refusal while the element is added, before this observer hears of it.
// This happens for the test tool's own screenshots too, the ones taken
// when a context closes or a test ends, which no spec can wrap.
function markShotStyle(mark: string) {
  // Once per document: a page watched both by itself and through its
  // context (watchPopupPolicy) must not log the mark twice, or the second
  // would take away a real refusal.
  const w = window as unknown as { hearthShotMark?: boolean }
  if (w.hearthShotMark) return
  w.hearthShotMark = true
  new MutationObserver((records) => {
    for (const r of records) {
      for (const n of r.addedNodes) {
        if (n instanceof HTMLStyleElement && !n.isConnected && n.textContent === 'body {}') console.debug(mark)
      }
    }
  }).observe(document, { childList: true, subtree: true })
}

// watchPolicy collects every Content-Security-Policy or Trusted Types
// complaint the page logs; a test asserts the list stays empty. Call it
// before the page's first navigation (the screenshot mark is an init
// script). The one refusal left out is that of Playwright's screenshot
// stylesheet, by its mark (markShotStyle): the refusal just before the
// mark is that stylesheet's. Any other inline style still fails, in
// every engine.
export function watchPolicy(page: Page): string[] {
  const seen: string[] = []
  void page.addInitScript(markShotStyle, SHOT_STYLE).catch(() => {})
  page.on('console', (m) => noteConsole(seen, m.text()))
  page.on('pageerror', (e) => noteError(seen, e))
  return seen
}

// watchPopupPolicy is watchPolicy for the pages a context opens from now
// on (a window a page opens, such as the web clipper's): a popup exists
// only once it has loaded, too late for its own init script and console,
// so the mark is installed on the context first and the context's console
// is read for pages that were not there yet. Await it before the opening.
export async function watchPopupPolicy(context: BrowserContext): Promise<string[]> {
  const seen: string[] = []
  const before = new Set(context.pages())
  await context.addInitScript(markShotStyle, SHOT_STYLE)
  context.on('console', (m) => {
    const p = m.page()
    if (p && !before.has(p)) noteConsole(seen, m.text())
  })
  context.on('weberror', (e) => {
    const p = e.page()
    if (p && !before.has(p)) noteError(seen, e.error())
  })
  return seen
}

// noteConsole keeps a console line about the policy; the screenshot
// mark takes away the refusal just before it (markShotStyle).
function noteConsole(seen: string[], t: string) {
  if (t === SHOT_STYLE) {
    const i = seen.findLastIndex((x) => x.startsWith('Refused to apply a stylesheet'))
    if (i >= 0) seen.splice(i, 1)
    return
  }
  if (/Content.Security.Policy|Trusted ?Type|TrustedHTML|TrustedScript/i.test(t)) seen.push(t)
}

// noteError keeps a page error about the policy.
function noteError(seen: string[], e: Error) {
  if (/Trusted|Content Security/i.test(e.message)) seen.push(e.message)
}

// expectInside checks that every field, label and button of a dialog (or
// any box) lies within it from side to side, and that it lies within the
// window: a date-time field once ran past the "Add to calendar" dialog's
// right edge. Run it at desktop and phone width.
export async function expectInside(box: Locator) {
  const faults = await box.evaluate((el) => {
    const b = el.getBoundingClientRect()
    const out: string[] = []
    if (b.left < 0 || b.right > document.documentElement.clientWidth) out.push(`the box ${Math.round(b.left)}..${Math.round(b.right)} is wider than the window`)
    for (const c of el.querySelectorAll('input, select, textarea, button, label, a')) {
      const r = c.getBoundingClientRect()
      if (r.width === 0 && r.height === 0) continue
      if (r.left < b.left - 1 || r.right > b.right + 1) out.push(`${c.tagName.toLowerCase()} "${(c.getAttribute('aria-label') ?? c.textContent ?? '').trim().slice(0, 30)}" ${Math.round(r.left)}..${Math.round(r.right)} outside ${Math.round(b.left)}..${Math.round(b.right)}`)
    }
    return out
  })
  expect(faults).toEqual([])
}

// openDetails opens a row's details pane from its menu.
export async function openDetails(page: Page, name: string) {
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  await expect(details).toBeVisible()
  return details
}

// section opens a section of a file's details pane, when it is closed,
// and returns its region. A header's name may end in a count
// ("Comments 2").
export async function section(details: Locator, name: string) {
  const label = new RegExp(`^${name}( \\d+)?$`)
  const head = details.getByRole('button', { name: label })
  if ((await head.getAttribute('aria-expanded')) !== 'true') await head.click()
  await expect(head).toHaveAttribute('aria-expanded', 'true')
  return details.getByRole('region', { name: label })
}

// chooseView picks Files' List, Grid or Timeline: the View group's own
// button where it shows (wider than a phone), else the head's Folder
// actions menu, which offers the views not in use (Browser.tsx).
export async function chooseView(page: Page, name: 'List' | 'Grid' | 'Timeline') {
  await expect(page.locator('.files-tools')).toBeVisible()
  const group = page.getByRole('group', { name: 'View' })
  if (await group.isVisible()) {
    await group.getByRole('button', { name, exact: true }).click()
    await expect(group.getByRole('button', { name, exact: true })).toHaveAttribute('aria-pressed', 'true')
    return
  }
  await page.getByRole('button', { name: 'Folder actions' }).click()
  const item = page.getByRole('menuitem', { name, exact: true })
  if (await item.count()) await item.click()
  else await page.keyboard.press('Escape')
}

// wav is seconds of a quiet tone: a sound any engine plays, as long as
// the test needs.
export function wav(seconds: number): Buffer {
  const rate = 48_000
  const data = Buffer.alloc(seconds * rate * 4)
  for (let i = 0; i < data.length / 4; i++) {
    const v = Math.round(Math.sin(i / 20) * 500)
    data.writeInt16LE(v, i * 4)
    data.writeInt16LE(v, i * 4 + 2)
  }
  const head = Buffer.alloc(44)
  head.write('RIFF', 0); head.writeUInt32LE(36 + data.length, 4); head.write('WAVEfmt ', 8)
  head.writeUInt32LE(16, 16); head.writeUInt16LE(1, 20); head.writeUInt16LE(2, 22)
  head.writeUInt32LE(rate, 24); head.writeUInt32LE(rate * 4, 28); head.writeUInt16LE(4, 32); head.writeUInt16LE(16, 34)
  head.write('data', 36); head.writeUInt32LE(data.length, 40)
  return Buffer.concat([head, data])
}

// quiet mutes what plays in Firefox. On a machine with no sound output
// Firefox gives up on any sound a moment after it begins
// (OnMediaSinkAudioError), an ordinary file's as well; muted, it plays.
// Everything else about the playing is as for a person.
export async function quiet(ctx: BrowserContext) {
  if (ctx.browser()?.browserType().name() !== 'firefox') return
  await ctx.addInitScript(() => document.addEventListener('loadstart', (e) => { (e.target as HTMLMediaElement).muted = true }, true))
}

/**
 * From here on the administrator's password is given whenever the page
 * asks for it again: a change of the server's settings needs a recent
 * sign-in (CONFIRM_MINUTES, 1 on the test server), and a slow machine
 * takes longer than that.
 */
export async function confirming(page: Page) {
  const prompt = page.getByRole('dialog', { name: 'Confirm your password' })
  await page.addLocatorHandler(prompt, async () => {
    await prompt.getByLabel('Password').fill(adminPassword())
    await prompt.getByRole('button', { name: 'Confirm' }).click()
  })
}
