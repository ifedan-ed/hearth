// Files and pictures of a chat opened over it (screens/talk/media/open.tsx,
// kind.ts), in an Encrypted and a Standard chat: a picture large, with the
// chat's others beside it, zoom, Download and Save to Files; pictures the
// browser gave no type; text, code, Markdown, a PDF, sound, a page (its
// text, never run) and what cannot be shown; from the details and from a
// thread; files sent with a general type before this. While files are
// opened the browser asks Hearth for the sealed attachments and nothing
// else. At desktop, phone, iPhone, desktop Safari's engine and Firefox.
import { readFileSync } from 'node:fs'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, unique, watchPolicy, wav } from './helpers'
import { audit, type Finding } from './phone-audit'
import { openTalk, person, plus, say } from './talkpair'

const fixture = (name: string) => readFileSync(new URL(`./fixtures/${name}`, import.meta.url))
type Up = { name: string; mimeType: string; buffer: Buffer }

// bmp is a picture of one colour, 24 bits a pixel.
function bmp(w: number, h: number): Buffer {
  const row = Math.ceil((w * 3) / 4) * 4
  const b = Buffer.alloc(54 + row * h, 0x90)
  b.fill(0, 0, 54)
  b.write('BM'); b.writeUInt32LE(b.length, 2); b.writeUInt32LE(54, 10); b.writeUInt32LE(40, 14)
  b.writeInt32LE(w, 18); b.writeInt32LE(h, 22); b.writeUInt16LE(1, 26); b.writeUInt16LE(24, 28); b.writeUInt32LE(row * h, 34)
  return b
}

const PAGE = `<!doctype html><title>Menu</title><script>window.ran = 1; parent.ran = 1; top.ran = 1; fetch('/ran-page'); open('/ran-open')</script><form action="/ran-form"><p>Lentil soup</p></form>`
const SVG = `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80"><rect width="120" height="80" fill="teal"/><script>window.ran = 1; fetch('/ran-svg')</script></svg>`
// The first bytes of an iPhone's picture, and no picture after them.
const HEIC = Buffer.concat([Buffer.from([0, 0, 0, 24]), Buffer.from('ftypheic\0\0\0\0mif1heic'), Buffer.alloc(200)])

// chat is Ada and Ben in a chat of a kind, open on both sides.
async function chat(browser: Browser, info: TestInfo, baseURL: string, kind: 'Encrypted' | 'Standard') {
  const a = unique(info, 'tfa'), b = unique(info, 'tfb')
  await makeUser(baseURL, a, { displayName: `Ada ${a}` })
  await makeUser(baseURL, b, { displayName: `Ben ${b}` })
  const ada = await person(browser, info, a, { acceptDownloads: true })
  const ben = await person(browser, info, b, { acceptDownloads: true })
  await openTalk(ben.page)
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: b }).getByRole('button').click()
  await dlg.getByRole('tab', { name: kind }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.page.getByRole('heading', { name: `Ben ${b}`, level: 1 })).toBeVisible()
  await say(ada.page, info, 'Hi')
  await ben.page.getByRole('listitem').filter({ hasText: a }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  return { a, b, ada, ben, close: () => Promise.all([ada.ctx.close(), ben.ctx.close()]) }
}

async function send(page: Page, ...files: Up[]) {
  const chooser = page.waitForEvent('filechooser')
  await plus(page, 'Upload from device')
  await (await chooser).setFiles(files)
}

const drawn = (page: Page, name: string) =>
  expect.poll(() => page.getByRole('dialog', { name }).locator('.viewer-stage img').evaluate((i: HTMLImageElement) => i.naturalWidth), { timeout: 30_000 }).toBeGreaterThan(0)

for (const kind of ['Encrypted', 'Standard'] as const) {
  test(`talk files: pictures and files open over the chat (${kind})`, async ({ browser, baseURL }, info) => {
    test.setTimeout(300_000)
    const { ada, ben, close } = await chat(browser, info, baseURL!, kind)
    const page = ben.page
    const bad = watchPolicy(page)
    const findings: Finding[] = []
    const shoot = async (name: string) => {
      if (kind === 'Standard') return
      await shot(page, info, name)
      if (info.project.name === 'phone' || info.project.name === 'iphone') findings.push(...await audit(page, info, name))
    }
    await send(ada.page,
      { name: 'Beach.png', mimeType: 'image/png', buffer: fixture('sunset.png') },
      { name: 'Logo.svg', mimeType: 'application/octet-stream', buffer: Buffer.from(SVG) },
      { name: 'Scan.bmp', mimeType: 'application/octet-stream', buffer: bmp(60, 40) },
      { name: 'camera-0012', mimeType: 'application/octet-stream', buffer: fixture('photo.png') },
      { name: 'Phone.heic', mimeType: 'application/octet-stream', buffer: HEIC },
      { name: 'Notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Bring the blue folder.\n') },
      { name: 'main.go', mimeType: 'application/octet-stream', buffer: Buffer.from('package main // walnut\n') },
      { name: 'Plan.md', mimeType: 'text/markdown', buffer: Buffer.from('# Garden plan\n\n![bed](secret-bed.png) [more](secret-more.md)\n') },
      { name: 'Menu.html', mimeType: 'text/html', buffer: Buffer.from(PAGE) },
      { name: 'Tickets.pdf', mimeType: 'application/pdf', buffer: fixture('doc.pdf') },
      { name: 'Tune.wav', mimeType: 'audio/wav', buffer: wav(2) },
      { name: 'Letter.docx', mimeType: 'application/octet-stream', buffer: Buffer.from('PK not a real one') },
    )
    const room = page.locator('.talk-messages')
    await expect(room.getByRole('button', { name: 'Save Letter.docx' })).toBeVisible({ timeout: 60_000 })
    // Drawn in the message: a picture, whatever type it came with.
    for (const n of ['Beach.png', 'Logo.svg', 'Scan.bmp', 'camera-0012']) {
      const img = room.getByRole('button', { name: `Open ${n}` }).locator('img')
      await img.scrollIntoViewIfNeeded()
      await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth), { timeout: 30_000 }).toBeGreaterThan(0)
    }
    await shoot('120-talk-files-chat')
    // From here on, what this browser asks the server for.
    const asked: string[] = []
    page.on('request', (r) => { if (/^https?:/.test(r.url())) asked.push(new URL(r.url()).pathname + new URL(r.url()).search) })

    // A picture, large; its neighbours; back to the same place.
    const beach = room.getByRole('button', { name: 'Open Beach.png' })
    await beach.scrollIntoViewIfNeeded()
    const scroller = () => room.evaluate((e) => e.scrollTop)
    const was = await scroller()
    await beach.click()
    await drawn(page, 'Beach.png')
    await shoot('121-talk-files-picture')
    const v = (name: string) => page.getByRole('dialog', { name })
    await v('Beach.png').getByRole('button', { name: 'Actual size' }).click()
    await expect(v('Beach.png').locator('img.full')).toBeVisible()
    for (const n of ['Logo.svg', 'Scan.bmp', 'camera-0012']) {
      await page.getByRole('button', { name: 'Next', exact: true }).click()
      await drawn(page, n)
    }
    await page.getByRole('button', { name: 'Previous', exact: true }).click()
    await drawn(page, 'Scan.bmp')
    const [dl] = await Promise.all([page.waitForEvent('download'), v('Scan.bmp').getByRole('button', { name: 'Download' }).click()])
    expect(dl.suggestedFilename()).toBe('Scan.bmp')
    expect(readFileSync((await dl.path())!).equals(bmp(60, 40))).toBe(true)
    if (isPhone(info)) await page.goBack()
    else await page.keyboard.press('Escape')
    await expect(page.locator('.talk-over')).toHaveCount(0)
    await expect(page).toHaveURL(/\/talk\/r\/\d+$/)
    expect(Math.abs(await scroller() - was)).toBeLessThan(2)

    // The files.
    const open = async (name: string) => {
      const b = room.getByRole('button', { name: `Open ${name}` })
      await b.scrollIntoViewIfNeeded()
      await expect(room.getByRole('button', { name: `Download ${name}` })).toBeVisible()
      await b.click()
    }
    const shut = async (name: string) => {
      await v(name).last().getByRole('button', { name: /^(Close|Back)$/ }).first().click()
      await expect(page.locator('.talk-over')).toHaveCount(0)
    }
    await open('Notes.txt')
    await expect(v('Notes.txt').getByText('Bring the blue folder.')).toBeVisible({ timeout: 30_000 })
    await expect(v('Notes.txt').getByRole('button', { name: /Edit|Details/ })).toHaveCount(0)
    await shoot('122-talk-files-text')
    await shut('Notes.txt')
    await open('main.go')
    await expect(v('main.go').getByText('walnut')).toBeVisible({ timeout: 30_000 })
    await shut('main.go')
    await open('Plan.md')
    await expect(v('Plan.md').getByRole('heading', { name: 'Garden plan' })).toBeVisible({ timeout: 30_000 })
    await expect(v('Plan.md').getByRole('button', { name: /Export|Edit/ })).toHaveCount(0)
    await shut('Plan.md')
    // Someone else's page is its text: nothing in it runs.
    await open('Menu.html')
    await expect(v('Menu.html').getByText('Lentil soup')).toBeVisible({ timeout: 30_000 })
    await expect(v('Menu.html').getByText('<script>')).toBeVisible()
    await expect(page.locator('iframe')).toHaveCount(0)
    await shoot('123-talk-files-html')
    await shut('Menu.html')
    await open('Tickets.pdf')
    await expect.poll(() => v('Tickets.pdf').getByLabel('Page 1', { exact: true }).evaluate((c: HTMLCanvasElement) => c.style.aspectRatio !== ''), { timeout: 30_000 }).toBe(true)
    await v('Tickets.pdf').last().getByRole('button', { name: /^(Close|Back)$/ }).first().click()
    await expect(page.locator('.talk-over')).toHaveCount(0)
    // One the browser cannot draw says so and is downloaded.
    await open('Phone.heic')
    await expect(v('Phone.heic').getByText('This browser cannot show HEIC pictures')).toBeVisible({ timeout: 30_000 })
    await expect(v('Phone.heic').getByRole('button', { name: 'Download' }).last()).toBeVisible()
    await shoot('124-talk-files-heic')
    await shut('Phone.heic')
    // Sound plays in the message.
    await room.getByRole('button', { name: 'Play Tune.wav' }).click()
    const audio = room.locator('audio.talk-sound')
    await expect.poll(() => audio.evaluate((m: HTMLAudioElement) => m.readyState), { timeout: 30_000 }).toBeGreaterThanOrEqual(1)
    await expect(room.getByRole('button', { name: 'Download Tune.wav' })).toBeVisible()

    // From the details, and from all media, which is a dialog of its own.
    await page.getByRole('button', { name: 'Chat details' }).click()
    const details = page.getByRole('complementary', { name: 'Chat details' })
    await details.getByRole('button', { name: 'Media' }).click()
    await details.getByRole('button', { name: 'Open Beach.png' }).click()
    await drawn(page, 'Beach.png')
    await v('Beach.png').getByRole('button', { name: 'Close' }).click()
    await expect(details).toBeVisible()

    // Nothing of a file went to the server, nor what was written in one.
    // (The launcher's own list of recent files is not of this.)
    expect(asked.filter((u) => !u.startsWith('/api/v1/files/recent?') && /ran-|secret-|Beach|Logo|Scan|camera|Notes|main\.go|Plan|Menu|Tickets|Phone|Tune|^\/api\/v1\/(files|documents|office)/.test(u))).toEqual([])
    expect(await page.evaluate(() => 'ran' in window)).toBe(false)

    // Save to Files: a copy of one's own, by one's own choice.
    await details.getByRole('button', { name: 'Open Beach.png' }).click()
    await drawn(page, 'Beach.png')
    await v('Beach.png').getByRole('button', { name: 'Save to Files' }).click()
    await page.getByRole('dialog', { name: 'Save to Files' }).getByRole('button', { name: 'Save here' }).click()
    await expect(page.getByText('Saved to /Beach.png')).toBeVisible({ timeout: 30_000 })
    const got = await page.request.get('/api/v1/files/content?path=%2FBeach.png')
    expect((await got.body()).equals(fixture('sunset.png'))).toBe(true)
    await v('Beach.png').getByRole('button', { name: 'Close' }).click()

    expect(findings).toEqual([])
    expect(bad).toEqual([])
    await close()
  })
}

// Files sent before this came with a general type and no size: what they
// are is read from the name, or from the first bytes. Written as such into
// a Standard chat, whose messages this test can change on their way.
test('talk files: one sent earlier without its type still opens', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const { ada, ben, close } = await chat(browser, info, baseURL!, 'Standard')
  await ada.page.route(/\/talk\/rooms\/\d+\/messages$/, async (route) => {
    const r = route.request()
    if (r.method() !== 'POST') return route.continue()
    const sent = r.postDataJSON() as { body: string }
    const b = Buffer.from(sent.body, 'base64')
    const p = JSON.parse(b.subarray(54).toString()) as { pic?: object; file?: object }
    const { w: _w, h: _h, ...f } = (p.pic ?? p.file ?? {}) as Record<string, unknown>
    const old = { v: 1, text: '', file: { size: 1000, ...f, mime: 'application/octet-stream' } }
    await route.continue({ postData: JSON.stringify({ ...sent, media: 'file', body: Buffer.concat([b.subarray(0, 54), Buffer.from(JSON.stringify(old))]).toString('base64') }) })
  })
  await send(ada.page,
    { name: 'Old.png', mimeType: 'image/png', buffer: fixture('sunset.png') },
    { name: 'old-photo', mimeType: 'image/png', buffer: fixture('photo.png') },
    { name: 'Old.html', mimeType: 'text/html', buffer: Buffer.from(PAGE) },
    { name: 'old-data', mimeType: 'application/octet-stream', buffer: Buffer.from([1, 2, 3, 4]) })
  const room = ben.page.locator('.talk-messages')
  // All of them there first: one still coming moves the others under the press.
  await expect(room.getByRole('button', { name: 'Open old-data' })).toBeVisible({ timeout: 60_000 })
  for (const n of ['Old.png', 'old-photo']) {
    await room.getByRole('button', { name: `Open ${n}` }).click({ timeout: 60_000 })
    await drawn(ben.page, n)
    await ben.page.getByRole('dialog', { name: n }).getByRole('button', { name: 'Close' }).click()
  }
  await room.getByRole('button', { name: 'Open Old.html' }).click()
  await expect(ben.page.getByRole('dialog', { name: 'Old.html' }).getByText('Lentil soup')).toBeVisible({ timeout: 30_000 })
  await ben.page.getByRole('dialog', { name: 'Old.html' }).getByRole('button', { name: 'Close' }).click()
  // Nothing says what this is: it is saved.
  const [dl] = await Promise.all([ben.page.waitForEvent('download'), room.getByRole('button', { name: 'Open old-data' }).click()])
  expect(dl.suggestedFilename()).toBe('old-data')
  await expect(ben.page.locator('.talk-over')).toHaveCount(0)
  await close()
})

// A file of an end-to-end folder is sent as a sealed copy, offered to
// Encrypted chats alone; and a chat deleted takes the pictures this tab had
// opened of it (their addresses open nothing any more).
test('talk files: from an encrypted folder into a chat, and gone with a deleted chat', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { a, b, ada, ben, close } = await chat(browser, info, baseURL!, 'Encrypted')
  const page = ada.page
  const owner = await api(baseURL!, a, password)
  await owner.call('POST', '/files/folder', { path: '/Vault', e2ee: true })
  await owner.call('POST', '/talk/rooms', { kind: 'group', name: 'Picnic', members: [], standard: true })
  await owner.dispose()

  const passphrase = 'correct horse battery staple'
  await page.goto('/settings/encryption')
  await page.getByLabel('Passphrase', { exact: true }).fill(passphrase)
  await page.getByLabel('Passphrase again').fill(passphrase)
  await page.getByRole('button', { name: 'Set up keys' }).click()
  await expect(page.getByTestId('recovery-key')).not.toBeEmpty({ timeout: 30_000 })
  await page.getByLabel('I have kept my recovery key').check()
  await page.getByRole('button', { name: 'Done' }).click()
  await page.evaluate(() => { history.pushState(null, '', '/files/all/Vault'); dispatchEvent(new PopStateEvent('popstate')) })
  await page.getByRole('button', { name: 'Turn on end-to-end encryption' }).click()
  await expect(page.getByText('Empty encrypted folder')).toBeVisible({ timeout: 30_000 })
  const told: string[] = []
  page.on('request', (r) => { if (((r.postDataBuffer() ?? Buffer.alloc(0)).toString('latin1') + r.url()).match(/walnut ledger|Ledger\.txt/)) told.push(r.url()) })
  await page.getByLabel('Choose files to encrypt and upload').setInputFiles({ name: 'Ledger.txt', mimeType: 'text/plain', buffer: Buffer.from('the walnut ledger') })
  await expect(page.getByRole('button', { name: 'Ledger.txt', exact: true })).toBeVisible({ timeout: 30_000 })
  await page.getByRole('button', { name: 'Actions for Ledger.txt' }).click()
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'Send to a chat' })
  await expect(dlg.getByRole('button', { name: `Ben ${b}`, exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(dlg.getByText('Picnic')).toHaveCount(0)
  await shot(page, info, '125-talk-files-from-vault')
  await dlg.getByRole('button', { name: `Ben ${b}`, exact: true }).click()
  await expect(dlg).toHaveCount(0, { timeout: 30_000 })
  const room = ben.page.locator('.talk-messages')
  await room.getByRole('button', { name: 'Open Ledger.txt' }).click({ timeout: 30_000 })
  await expect(ben.page.getByRole('dialog', { name: 'Ledger.txt' }).getByText('the walnut ledger')).toBeVisible({ timeout: 30_000 })
  await ben.page.getByRole('dialog', { name: 'Ledger.txt' }).getByRole('button', { name: 'Close' }).click()
  expect(told).toEqual([])

  // A picture opened in the chat, then the chat deleted.
  await send(ben.page, { name: 'Beach.png', mimeType: 'image/png', buffer: fixture('sunset.png') })
  const img = room.getByRole('button', { name: 'Open Beach.png' }).locator('img')
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth), { timeout: 30_000 }).toBeGreaterThan(0)
  const src = (await img.getAttribute('src'))!
  // (Another fragment each time: Firefox answers one it has drawn from its
  // own memory.)
  const opens = () => ben.page.evaluate((u) => new Promise<boolean>((r) => { const i = new Image(); i.onload = () => r(true); i.onerror = () => r(false); i.src = u + '#' + Math.random() }), src)
  expect(await opens()).toBe(true)
  await ben.page.getByRole('button', { name: 'Chat details' }).click()
  await ben.page.getByRole('complementary', { name: 'Chat details' }).getByRole('button', { name: 'Delete chat' }).click()
  await ben.page.getByRole('dialog').getByRole('button', { name: 'Delete chat' }).click()
  await expect(ben.page).toHaveURL(/\/talk$/, { timeout: 20_000 })
  await expect.poll(opens, { timeout: 20_000 }).toBe(false)
  await close()
})
