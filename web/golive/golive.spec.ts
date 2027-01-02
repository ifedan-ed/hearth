// The go-live check: what a person uses every day,
// done once by hand-like steps against a running Hearth with two
// temporary accounts (web/golive.config.ts): Office open, edit, save and
// reopen; a PDF drawn on, saved and reopened; Notes text and ink; Talk
// between the two (encrypted messages, a call started and ended); Photos
// upload and view; Files: a share from A to B, versions and the trash.
//
// Every step leaves a screenshot in screenshots/<project>/golive-*.png to
// be looked at, and the pages' script errors are printed. The accounts
// are made and deleted by whoever runs it (never a real person's); all
// data is generated or from e2e/fixtures, under names carrying the
// project, so the desktop and iPhone runs never meet.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { inflateRawSync } from 'node:zlib'
import { expect, request, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, nav, section, shot as save, signIn, signedIn, watchPolicy } from '../e2e/helpers'
import { dismiss, loaded, until } from '../e2e/office-helpers'
import { drag, open as openPdf, tool } from '../e2e/pdfpage'

const A = process.env.GOLIVE_A!
const B = process.env.GOLIVE_B!
const PW = process.env.GOLIVE_PASSWORD!
const fx = (n: string) => readFileSync(fileURLToPath(new URL(`../e2e/fixtures/${n}`, import.meta.url)))

// shot names every picture of this walk golive-<step>.
const shot = (page: Page, info: TestInfo, name: string) => save(page, info, `golive-${name}`)

// tag keeps each project's and each run's files apart in the shared
// accounts (a rerun with the same accounts meets no name it made before).
const run = Date.now().toString(36).slice(-5)
const tag = (info: TestInfo) => `${info.project.name} ${run}`

// person signs one of the two accounts in, in a context of its own with
// the project's device, printing the page's script errors and policy
// violations as they come (the check reports them; the report says
// which matter).
async function person(browser: Browser, info: TestInfo, login: string) {
  const ctx = await browser.newContext({ ...info.project.use, baseURL: info.project.use.baseURL })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${info.project.name} ${login}] pageerror: ${e.message}`))
  page.on('console', (m) => m.type() === 'error' && console.log(`[${info.project.name} ${login}] console: ${m.text()}`))
  const policy = watchPolicy(page)
  await signIn(page, login, PW)
  await signedIn(page)
  return { ctx, page, policy }
}

// client is an API session for set-up and checks (the shared test
// password of e2e/helpers is not these accounts').
const client = (login: string) => api(process.env.E2E_BASE_URL!, login, PW)

// named gives the two accounts the names the Talk and Files steps find
// them by (Golive Ada and Golive Ben), whatever they were made with.
async function named() {
  for (const [login, name] of [[A, 'Golive Ada'], [B, 'Golive Ben']]) {
    const c = await client(login)
    await c.call('PATCH', '/me/profile', { displayName: name })
    await c.dispose()
  }
}

// upload puts a file in a person's files and returns its id.
async function upload(login: string, path: string, data: Buffer): Promise<number> {
  const base = process.env.E2E_BASE_URL!
  const ctx = await request.newContext({ baseURL: base, extraHTTPHeaders: { Origin: base } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login, password: PW } })).json()).csrf as string
  const put = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: { 'X-CSRF-Token': csrf } })
  expect(put.status(), await put.text()).toBeLessThan(300)
  const id = (await put.json()).id as number
  await ctx.dispose()
  return id
}

// docText is a .docx's text, read from its zip in place (the test
// machine's runner has no unzip): the central directory names
// word/document.xml and where its deflated bytes begin. A file still
// being written (no end record yet) reads as ''.
function docText(b: Buffer): string {
  const end = b.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]))
  if (end < 0) return ''
  let at = b.readUInt32LE(end + 16)
  for (let i = 0; i < b.readUInt16LE(end + 10); i++) {
    const method = b.readUInt16LE(at + 10), size = b.readUInt32LE(at + 20)
    const nameLen = b.readUInt16LE(at + 28), extra = b.readUInt16LE(at + 30), comment = b.readUInt16LE(at + 32)
    const local = b.readUInt32LE(at + 42)
    if (b.toString('utf8', at + 46, at + 46 + nameLen) === 'word/document.xml') {
      const start = local + 30 + b.readUInt16LE(local + 26) + b.readUInt16LE(local + 28)
      const data = b.subarray(start, start + size)
      // The phone editor turns a space between two numbers into a
      // non-breaking one (its digit grouping): read as a space.
      return (method === 8 ? inflateRawSync(data) : data).toString().replace(/<[^>]+>/g, '').replace(/\u00a0/g, ' ')
    }
    at += 46 + nameLen + extra + comment
  }
  return ''
}

// bytes reads a file of the signed-in person through the page.
const bytes = (page: Page, path: string) => page.evaluate(async (p) => {
  const r = await fetch('/api/v1/files/content?path=' + encodeURIComponent(p))
  if (!r.ok) throw new Error(`GET ${p}: ${r.status}`)
  return Array.from(new Uint8Array(await r.arrayBuffer()))
}, path).then((a) => Buffer.from(a))

// newDocument makes a document from Files' New menu, opens it and returns
// its address and its path as the editor names it (a name taken by an
// earlier run gets " (2)").
async function newDocument(page: Page, info: TestInfo, name: string) {
  await page.goto('/files')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('menuitem', { name: 'New document' }).click()
  const dlg = page.getByRole('dialog', { name: 'New document' })
  await dlg.getByLabel('Name').fill(name)
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page).toHaveURL(/\/office\/\d+$/)
  console.log(`[${info.project.name}] office: drawn in ${await loaded(page)} ms`)
  await dismiss(page)
  return { url: page.url(), file: '/' + (await page.locator('.office-name').first().textContent())!.trim() }
}

// typeInto types a line into the open document: on a phone through the
// phone editor (its pencil first), on a computer at the start of the
// text; save presses Ctrl+S on a computer.
async function typeInto(page: Page, info: TestInfo, line: string, save: boolean) {
  const box = (await page.locator('.office-frame').boundingBox())!
  if (isPhone(info)) {
    // The phone editor opens in its reader: its pencil starts editing.
    // The phone editor's frame, once its own bar is drawn.
    await expect.poll(() => page.frames().some((f) => /\/mobile\/index\.html/.test(f.url())), { timeout: 60_000 }).toBe(true)
    const ed = page.frames().find((f) => /\/mobile\/index\.html/.test(f.url()))!
    await expect(ed.locator('#btn-coauth')).toBeVisible({ timeout: 60_000 })
    const pencil = ed.locator('.fab')
    if (await pencil.isVisible()) await pencil.tap()
    await page.waitForTimeout(800)
    await page.touchscreen.tap(box.x + box.width / 2, box.y + box.height * 0.2)
    await page.waitForTimeout(800)
    await page.keyboard.type(line, { delay: 25 })
  } else {
    await page.mouse.click(box.x + box.width / 2, box.y + box.height * 0.55)
    await page.keyboard.press('Control+Home')
    await page.keyboard.type(line, { delay: 25 })
    if (save) await page.keyboard.press('Control+s')
  }
}

test('Office: a document opened, edited, saved and opened again', async ({ browser }, info) => {
  const a = await person(browser, info, A)
  const { page } = a
  const { url: docURL, file } = await newDocument(page, info, `Golive ${tag(info)}`)
  await shot(page, info, 'office-1-open')
  const line = `Saved from the go-live check ${tag(info)} ${Date.now() % 100000}`
  await typeInto(page, info, line, true)
  await shot(page, info, 'office-2-typed')
  // Back to the folder: the last editor leaving saves the file.
  await page.getByRole('button', { name: 'Back to files' }).click()
  // On a computer Ctrl+S saves at once; a phone has no Save, and the
  // engine writes the file once its last editor has gone (seconds).
  let last = ''
  const kept = await until(async () => (last = docText(await bytes(page, file))).includes(line), 90_000)
  expect(kept, `the typed line is in ${file} (it holds: "${last.slice(0, 200)}")`).toBe(true)
  await shot(page, info, 'office-3-back-in-files')
  await page.goto(docURL)
  await loaded(page)
  await page.waitForTimeout(2000)
  await shot(page, info, 'office-4-reopened')
  expect(a.policy).toEqual([])
  await a.ctx.close()
})

// What is typed is kept when the tab is closed straight after, with no
// Back and no Save: the editor's own session saves it once its last
// editor has gone.
test('Office: typed text kept when the tab closes', async ({ browser }, info) => {
  const a = await person(browser, info, A)
  const { file } = await newDocument(a.page, info, `Golive closed ${tag(info)}`)
  const line = `Kept after closing ${tag(info)} ${Date.now() % 100000}`
  await typeInto(a.page, info, line, false)
  await a.page.waitForTimeout(2000)
  await shot(a.page, info, 'office-5-before-close')
  await a.ctx.close()
  // Read from a session of its own: the browser's is gone.
  const base = process.env.E2E_BASE_URL!
  const ctx = await request.newContext({ baseURL: base, extraHTTPHeaders: { Origin: base } })
  await ctx.post('/api/v1/auth/signin', { data: { login: A, password: PW } })
  const read = async () => docText(await (await ctx.get('/api/v1/files/content?path=' + encodeURIComponent(file))).body())
  try {
    expect(await until(async () => (await read()).includes(line), 120_000), 'the line typed before closing is in the file').toBe(true)
  } finally {
    await ctx.dispose()
  }
})

test('PDF: drawn on, saved and opened again', async ({ browser }, info) => {
  const a = await person(browser, info, A)
  const { page } = a
  const c = await client(A)
  const path = `/golive-${tag(info).replace(' ', '-')}.pdf`
  const id = await upload(A, path, fx('fw9.pdf'))
  await openPdf(page, id)
  await shot(page, info, 'pdf-1-open')
  await tool(page, 'Draw')
  await drag(page, 1, [0.3, 0.5], [0.6, 0.55])
  const saveBtn = page.getByRole('button', { name: 'Save', exact: true })
  await expect(saveBtn).toBeEnabled()
  await shot(page, info, 'pdf-2-drawn')
  await saveBtn.click()
  await expect(saveBtn).toBeDisabled({ timeout: 60_000 })
  // (Save is disabled while saving too: the version is waited for.)
  await expect.poll(async () => (await c.call('GET', `/files/versions?path=${encodeURIComponent(path)}`)).versions.length,
    { message: 'the save kept the old file as a version', timeout: 30_000 }).toBeGreaterThan(0)
  // Opened again: the drawing is in the file (an ink annotation).
  await page.reload()
  await openPdf(page, id)
  const pdf = (await bytes(page, path)).toString('latin1')
  expect(pdf, 'the saved PDF holds an ink annotation').toMatch(/\/Subtype\s*\/Ink/)
  await shot(page, info, 'pdf-3-reopened')
  await c.dispose()
  expect(a.policy).toEqual([])
  await a.ctx.close()
})

test('Notes: text and ink', async ({ browser }, info) => {
  const a = await person(browser, info, A)
  const { page } = a
  await page.goto('/notes')
  const book = `Golive ${tag(info)}`
  const n = await nav(page, 'Notebooks')
  await n.getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  await d.getByLabel('Name').fill(book)
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'General' })).toBeVisible()
  await page.getByRole('region', { name: 'Pages' }).getByRole('button', { name: 'New page' }).first().click()
  const title = page.getByLabel('Page title')
  await title.fill('Checklist')
  await title.press('Enter')
  await page.keyboard.type('Written in Notes today.')
  const saved = () => expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 20_000 })
  await saved()
  const mdPath = `/Notebooks/${book}/General/Checklist.md`
  expect((await bytes(page, mdPath)).toString()).toContain('Written in Notes today.')
  await shot(page, info, 'notes-1-text')

  await page.getByRole('button', { name: 'Ink (draw with a pen)' }).click()
  const canvas = page.getByRole('img', { name: 'Ink drawing' })
  await expect(canvas).toHaveClass(/tool-/, { timeout: 20_000 })
  await canvas.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const ev = (type: string, x: number, y: number, pressure: number) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: 'pen', pointerId: 7, pressure, clientX: r.left + x, clientY: r.top + y, bubbles: true, cancelable: true, buttons: type === 'pointerup' ? 0 : 1,
    }))
    ev('pointerdown', 30, 40, 0.3)
    for (let i = 1; i <= 30; i++) ev('pointermove', 30 + i * 8, 40 + Math.sin(i / 3) * 25, 0.3 + i / 60)
    ev('pointerup', 270, 60, 0)
  })
  await expect(canvas).toHaveAttribute('data-strokes', '1', { timeout: 20_000 })
  await expect.poll(async () => /\.ink\.svg\)/.test((await bytes(page, mdPath)).toString()), { timeout: 20_000 }).toBe(true)
  // The stroke is in the drawing's file (saved half a second after the
  // pen lifts) before the page is opened again.
  const ink = /\]\((\.\.\/_resources\/[^)]+\.ink\.svg)\)/.exec((await bytes(page, mdPath)).toString())![1]
  const inkPath = `/Notebooks/${book}/${ink.slice(3)}`
  await expect.poll(async () => /"strokes":\[\{/.test((await bytes(page, inkPath)).toString()), { timeout: 20_000 }).toBe(true)
  await shot(page, info, 'notes-2-ink')
  // Opened again: the text and the drawing are there.
  await page.reload()
  await expect(page.getByRole('textbox', { name: 'Page text' })).toContainText('Written in Notes today.')
  // The drawing read back from its file: its stroke is drawn.
  await expect(page.getByRole('img', { name: 'Ink drawing' })).toHaveAttribute('data-strokes', '1', { timeout: 20_000 })
  await shot(page, info, 'notes-3-reopened')
  expect(a.policy).toEqual([])
  await a.ctx.close()
})

// openChat opens (or on the first run starts) the direct chat with the
// other account.
async function openChat(page: Page, login: string, name: RegExp) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
  const row = page.getByRole('listitem').filter({ hasText: name })
  if (await row.count()) {
    await row.first().click()
  } else {
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    const dlg = page.getByRole('dialog', { name: 'New chat' })
    await dlg.getByLabel('Find people').fill(login)
    await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
    await dlg.getByRole('button', { name: 'Start' }).click()
  }
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

async function send(page: Page, info: TestInfo, text: string) {
  const box = page.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()
  await box.fill(text)
  if (isPhone(info)) await page.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).first().click()
  else await box.press('Enter')
}

test('Talk: encrypted messages both ways, a call started and ended', async ({ browser }, info) => {
  await named()
  const a = await person(browser, info, A)
  const b = await person(browser, info, B)
  const nameA = /Golive Ada/, nameB = /Golive Ben/
  // Ben waits in Talk; Ada opens (the first time starts) their chat.
  await b.page.goto('/talk')
  await openChat(a.page, B, nameB)
  const hello = `Hello from the go-live check ${tag(info)} ${Date.now() % 100000}`
  await send(a.page, info, hello)
  await expect(a.page.locator('.talk-msg.mine').filter({ hasText: hello })).not.toHaveClass(/pending/)
  await openChat(b.page, A, nameA)
  await expect(b.page.locator('.talk-msg').filter({ hasText: hello })).toBeVisible({ timeout: 30_000 })
  const back = `Got it ${tag(info)}`
  await send(b.page, info, back)
  await expect(a.page.locator('.talk-msg').filter({ hasText: back })).toBeVisible({ timeout: 30_000 })
  await shot(a.page, info, 'talk-1-chat-a')
  await shot(b.page, info, 'talk-2-chat-b')
  // The server holds only ciphertext: the room's stored messages never
  // carry the words typed.
  const stored = await a.page.evaluate(async () => {
    const r = await fetch('/api/v1/talk/rooms', { credentials: 'same-origin' })
    const rooms = (await r.json()).rooms as { id: number }[]
    let all = ''
    for (const x of rooms) all += await (await fetch(`/api/v1/talk/rooms/${x.id}/messages`, { credentials: 'same-origin' })).text()
    return all
  })
  expect(stored.length, 'messages came back from the server').toBeGreaterThan(0)
  expect(stored, 'no message text in clear on the server').not.toContain(hello)

  // A call: Ada rings, Ben answers, both see it encrypted, Ada leaves and
  // both chats show the call's line.
  // Encrypted calls need the browser's encoded-media transforms (Safari
  // on iOS has them; Playwright's WebKit build on Linux does not). Where
  // they are missing the call must say so, and the rest is unproven here.
  const canEncrypt = await a.page.evaluate(() => 'RTCRtpScriptTransform' in window || ('RTCRtpSender' in window && 'createEncodedStreams' in RTCRtpSender.prototype))
  await a.page.getByRole('button', { name: 'Call', exact: true }).click()
  if (!canEncrypt) {
    await expect(a.page.getByText('This browser cannot make encrypted calls')).toBeVisible()
    await shot(a.page, info, 'talk-3-no-encrypted-calls')
    info.annotations.push({ type: 'not tested', description: 'the call: this browser engine has no encoded-media transforms' })
    console.log(`[${info.project.name}] call not tested: no encoded-media transforms in this engine`)
    await a.ctx.close()
    await b.ctx.close()
    return
  }
  const ring = b.page.getByRole('alertdialog', { name: /^Call from Golive Ada/ })
  await expect(ring).toBeVisible({ timeout: 30_000 })
  await shot(b.page, info, 'talk-3-ringing')
  await ring.getByRole('button', { name: 'Answer' }).click()
  const callA = a.page.getByRole('dialog', { name: /^Call: Golive Ben/ })
  const callB = b.page.getByRole('dialog', { name: /^Call: Golive Ada/ })
  await expect(callA.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  await expect(callB.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  await a.page.waitForTimeout(3000)
  await shot(a.page, info, 'talk-4-in-call')
  // (Earlier runs' calls have lines in this chat too: one more is wanted.)
  const ended = (p: Page) => p.getByRole('note').filter({ hasText: /^Call, \d+ (s|min)/ })
  const before = await ended(b.page).count()
  await callA.getByRole('button', { name: 'Leave' }).click()
  // In a direct chat leaving ends the call for both: Ben's call goes.
  await expect(callA).toHaveCount(0, { timeout: 15_000 })
  await expect(callB).toHaveCount(0, { timeout: 15_000 })
  await expect(ended(a.page)).toHaveCount(before + 1, { timeout: 15_000 })
  await expect(ended(b.page)).toHaveCount(before + 1, { timeout: 15_000 })
  await shot(b.page, info, 'talk-5-call-ended')
  expect(a.policy).toEqual([])
  expect(b.policy).toEqual([])
  await a.ctx.close()
  await b.ctx.close()
})

test('Photos: uploaded and viewed', async ({ browser }, info) => {
  const a = await person(browser, info, A)
  const { page } = a
  const c = await client(A)
  await c.call('POST', '/files/folder', { path: '/Photos' }).catch(() => {})
  await c.dispose()
  // Opened again and its tiles drawn before they are counted: the other
  // project's pictures are there already, and count neither way.
  const tiles = async () => {
    await page.goto('/photos')
    await page.locator('.ph-tile').first().waitFor({ timeout: 15_000 }).catch(() => {})
    return page.locator('.ph-tile').count()
  }
  const before = await tiles()
  const dir = fileURLToPath(new URL('../e2e/fixtures/', import.meta.url))
  // The same pictures under this project's names (a second upload of
  // equal bytes is still a file of its own).
  await page.getByRole('button', { name: 'Upload', exact: true }).first().click()
  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('menuitem', { name: 'Upload to Files › Photos' }).click()
  await (await chooser).setFiles(['sunset.png', 'photo.png', 'bg-light.jpg'].map((f) => ({
    name: `golive-${tag(info).replace(' ', '-')}-${f}`, mimeType: f.endsWith('.png') ? 'image/png' : 'image/jpeg', buffer: readFileSync(dir + f),
  })))
  // The three uploads are done in the Transfers panel.
  await expect(page.getByRole('region', { name: 'Transfers' }).locator('li.done')).toHaveCount(3, { timeout: 60_000 })
  await expect.poll(tiles, { timeout: 90_000, intervals: [3000] }).toBeGreaterThanOrEqual(before + 3)
  await expect.poll(async () => page.locator('.ph-tile img.in').count(), { timeout: 60_000 }).toBeGreaterThanOrEqual(3)
  await shot(page, info, 'photos-1-timeline')
  await page.locator('.ph-tile .ph-open').first().click()
  const viewer = page.getByRole('dialog', { name: 'Photo' })
  await expect(viewer.locator('img.ph-high.in')).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'photos-2-viewer')
  expect(a.policy).toEqual([])
  await a.ctx.close()
})

test('Files: a share from A to B, versions and the trash', async ({ browser }, info) => {
  await named()
  const folder = `Golive share ${tag(info)}`
  const c = await client(A)
  await c.call('POST', '/files/folder', { path: `/${folder}` })
  await upload(A, `/${folder}/plan.txt`, Buffer.from('first draft'))
  // A second save seconds later: the first is kept as a version.
  await new Promise((r) => setTimeout(r, 1500))
  await upload(A, `/${folder}/plan.txt`, Buffer.from('second draft'))
  await c.dispose()

  const a = await person(browser, info, A)
  const { page } = a
  await page.goto('/files')
  await page.getByRole('button', { name: `Actions for ${folder}` }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  const sharing = details.getByRole('region', { name: 'Sharing' })
  await sharing.getByRole('combobox').fill(B)
  await sharing.getByRole('option', { name: new RegExp(B) }).click()
  await expect(sharing.getByRole('listitem').filter({ hasText: 'Golive Ben' })).toBeVisible()
  await shot(page, info, 'files-1-shared')
  await details.getByRole('button', { name: 'Close details' }).click()

  // Versions of the file inside, restored from the details pane.
  await page.goto(`/files/all/${encodeURIComponent(folder)}`)
  await page.getByRole('button', { name: 'Actions for plan.txt' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  await section(details, 'Versions')
  await expect(details.getByRole('button', { name: 'Restore version' }).first()).toBeVisible()
  await shot(page, info, 'files-2-versions')
  await details.getByRole('button', { name: 'Restore version' }).first().click()
  await page.getByRole('dialog', { name: 'Restore' }).getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByText('Version restored')).toBeVisible()
  expect((await bytes(page, `/${folder}/plan.txt`)).toString()).toBe('first draft')
  await details.getByRole('button', { name: 'Close details' }).click()

  // B sees the folder shared with him and opens the file.
  const b = await person(browser, info, B)
  await b.page.goto('/files/shared')
  const withYou = b.page.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: folder })
  await expect(withYou).toBeVisible()
  await shot(b.page, info, 'files-3-shared-with-b')
  const add = withYou.getByRole('button', { name: 'Add to My files' })
  if (await add.count()) await add.click()
  await expect(add).toHaveCount(0)
  await b.page.goto('/files')
  await expect(b.page.locator('.frow', { hasText: folder }).first()).toBeVisible()
  await b.page.goto(`/files/all/${encodeURIComponent(folder)}`)
  await expect(b.page.locator('.frow', { hasText: 'plan.txt' }).first()).toBeVisible()
  await shot(b.page, info, 'files-4-in-b-files')
  expect(b.policy).toEqual([])
  await b.ctx.close()

  // A deletes the file and brings it back from the trash.
  await page.getByRole('button', { name: 'Actions for plan.txt' }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page.locator('.frow', { hasText: 'plan.txt' })).toHaveCount(0)
  await (await nav(page, 'Files')).getByRole('link', { name: 'Trash' }).click()
  // (Only this run's row: earlier runs' plan.txt may be in the trash too.)
  const trashed = page.getByRole('row').filter({ hasText: 'plan.txt' }).filter({ hasText: folder })
  await expect(trashed).toBeVisible()
  await shot(page, info, 'files-5-trash')
  await trashed.getByRole('button', { name: 'Restore plan.txt' }).click()
  await expect(trashed).toHaveCount(0)
  await page.goto(`/files/all/${encodeURIComponent(folder)}`)
  await expect(page.locator('.frow', { hasText: 'plan.txt' }).first()).toBeVisible()
  await shot(page, info, 'files-6-restored')
  expect(a.policy).toEqual([])
  await a.ctx.close()
})
