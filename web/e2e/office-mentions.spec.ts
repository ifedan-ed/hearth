// Mentions in a document's comments, and a copy saved into another folder,
// against the real engine. Ann comments on a computer and names Bea, who
// is told and opens the document at the comment on this project's screen
// (a phone too: its editor lists the comments' words, and its
// own comments offer no names). What the
// server refuses: internal/httpapi office_mentions_test.go.
import { createHash } from 'node:crypto'
import { expect, test, type Browser, type Frame, type Page } from '@playwright/test'
import { isPhone, makeUser, password, placeShare, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, editor, loaded, session, type, until, withParts, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(300_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations on Hearth\'s pages').toEqual([]))

// open signs someone in on page and opens the document.
async function open(page: Page, who: string, id: number): Promise<Frame> {
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + id)
  await loaded(page)
  const ed = await editor(page)
  await page.waitForTimeout(2000)
  await dismiss(page)
  return ed
}

// computer is a page of its own at a computer's size.
const computer = async (browser: Browser) => (await browser.newContext({ viewport: { width: 1440, height: 900 } })).newPage()

// newComment opens the box for a comment on what is selected.
async function newComment(ed: Frame) {
  await ed.locator('.ribtab', { hasText: /^\s*Insert\s*$/ }).click()
  await ed.locator('.slot-comment button:visible').first().click()
  const box = ed.locator('.review-popover textarea.msg-reply:visible, textarea.msg-reply:visible').last()
  await expect(box).toBeVisible()
  return box
}
const offered = (ed: Frame) => ed.locator('[id^="menu-container-"] a[type="menuitem"]:visible')
// marked says whether a comment's mark is on the screen (the engine's
// orange, in a document and in a cell's corner).
const marked = (f: Frame) => f.evaluate(() => {
  let n = 0
  for (const c of document.querySelectorAll('canvas')) {
    if (c.width * c.height < 10000 || !c.offsetParent) continue
    const d = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data
    for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 200 && d[i] > 240 && d[i + 1] > 120 && d[i + 1] < 175 && d[i + 2] < 80) n++
  }
  return n > 20
})

// atComment checks that the editor opened at the comment, and reads it: its
// words are shown at once on a computer, in the editor's list on a phone.
async function atComment(ed: Frame, kind: string, phone: boolean) {
  const words = ed.locator('.user-message:visible, .comment-text:visible').filter({ hasText: 'Please look' }).first()
  if (phone) {
    // (A long document stops a little before the comment; a slide's mark
    // has another colour.)
    if (kind === 'spreadsheet') await expect.poll(() => marked(ed), { timeout: 30_000 }).toBe(true)
    await ed.locator('#btn-coauth').click()
    // (The editor keeps two of this page, the one on top last.)
    await ed.locator('.coauth__sheet .item-title').getByText('Comments', { exact: true }).last().click()
  }
  await expect(words).toBeVisible({ timeout: 30_000 })
}
const post = (ed: Frame) => ed.locator('#id-comments-change-popover:visible').first().click()

for (const kind of ['document', 'spreadsheet', 'presentation'] as const) {
  test(`a mention in a ${kind}'s comment is told and opens at the comment`, async ({ page, browser, baseURL }, info) => {
    const a = unique(info, 'oma' + kind[0]), b = unique(info, 'omb' + kind[0]), c = unique(info, 'omc' + kind[0])
    await makeUser(baseURL!, a, { displayName: 'Ann Commenter' })
    const bu = await makeUser(baseURL!, b, { displayName: `Bea ${b}` })
    await makeUser(baseURL!, c, { displayName: `Cleo ${c}` })
    const ann = await session(baseURL!, a), bea = await session(baseURL!, b), cleo = await session(baseURL!, c)
    const file = await ann.json('POST', '/office/new', { folder: '/', kind, name: 'Together' })
    const sh = await ann.json('POST', '/shares', { path: file.path, type: 'user', withId: bu.id, permissions: 3 })
    await placeShare(baseURL!, b, sh.id)

    // Bea has it open too.
    const theirs = await computer(browser)
    await open(theirs, b, file.id)
    const desk = await computer(browser)
    const ed = await open(desk, a, file.id)
    if (kind === 'document') {
      await type(desk, 'The budget')
      await desk.keyboard.press('Control+Home')
      await desk.keyboard.press('Shift+End')
    }

    // Far from where the file opens by itself.
    if (kind === 'spreadsheet') {
      await desk.mouse.click(500, 500)
      for (let i = 0; i < 4; i++) await desk.keyboard.press('PageDown')
    }
    const box = await newComment(ed)
    await box.pressSequentially(`Please look @${b}`, { delay: 40 })
    await expect(offered(ed).filter({ hasText: `Bea ${b}` })).toBeVisible()
    await shot(desk, info, `office-mention-${kind}-1-offered`)
    await offered(ed).filter({ hasText: `Bea ${b}` }).click()
    await expect(box).toHaveValue(new RegExp(`Please look \\+${b}@`))
    await post(ed)

    const told = async () => (await bea.json('GET', '/notifications')).items.filter((n: { kind: string }) => n.kind === 'mention')
    await expect.poll(async () => (await told()).length, { timeout: 15_000 }).toBe(1)
    const [note] = await told()
    expect(note.subject).toBe(`Ann Commenter mentioned you in ${file.name}`)
    expect(note.link).toMatch(new RegExp(`^/office/${file.id}\\?comment=`))

    // Somebody who cannot open it is told nothing; sharing is offered.
    if (kind === 'document') {
      await desk.keyboard.press('Escape')
      await type(desk, 'Next line')
      for (let i = 0; i < 70; i++) await desk.keyboard.press('Enter')
      const again = await newComment(ed)
      await again.pressSequentially(`@${c}`, { delay: 40 })
      await offered(ed).filter({ hasText: 'Cleo' }).click()
      await post(ed)
      const ask = desk.getByRole('dialog', { name: 'Not told of your comment' })
      await expect(ask).toContainText(`Cleo ${c} cannot open this document.`)
      await shot(desk, info, 'office-mention-document-2-no-access')
      await ask.getByRole('button', { name: 'Share' }).click()
      await expect(desk.getByRole('complementary', { name: 'Details' }).getByRole('combobox').first()).toBeVisible()
      await shot(desk, info, 'office-mention-document-3-share')
      expect((await cleo.json('GET', '/notifications')).items).toEqual([])
      expect((await ann.json('GET', '/shares?path=' + encodeURIComponent(file.path))).shares.length).toBe(1)
    }

    // Bea's notification, on this project's screen, opens it at the comment.
    await signIn(page, b, password)
    await signedIn(page)
    await page.getByRole('button', { name: /^Notifications/ }).click()
    await page.getByText(`Ann Commenter mentioned you in ${file.name}`).click()
    await expect(page).toHaveURL(new RegExp(`/office/${file.id}\\?comment=`))
    await loaded(page)
    const at = await editor(page)
    await page.waitForTimeout(isPhone(info) ? 4000 : 0)
    await shot(page, info, `office-mention-${kind}-4-opened`)
    await atComment(at, kind, isPhone(info))
    await shot(page, info, `office-mention-${kind}-5-read`)

    // Both leave; the comment is in the file, and the link still finds it.
    await page.goto('/')
    await theirs.context().close()
    await desk.goto('/')
    await desk.waitForTimeout(12_000)
    await page.goto(note.link)
    await loaded(page)
    const later = await editor(page)
    await atComment(later, kind, isPhone(info))
    await desk.context().close()
    for (const s of [ann, bea, cleo]) await s.ctx.dispose()
  })
}

test('a copy is saved into the folder chosen, in the format chosen', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the phone editor has no Save copy as')
  const who = unique(info, 'omk')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.json('POST', '/files/folder', { path: '/Work' })
  await api.json('POST', '/files/folder', { path: '/Archive' })
  const doc = await api.json('POST', '/office/new', { folder: '/Work', kind: 'document', name: 'Report' })
  await api.put('/Archive/Minutes.pdf', Buffer.from('%PDF-1.4 other'))
  const names = async (path: string) => (await api.json('GET', '/files/list?path=' + encodeURIComponent(path))).children.map((i: { name: string }) => i.name).sort()
  const ed = await open(page, who, doc.id)
  await type(page, 'Words not saved yet')

  const saveCopy = async (format: string, name: string) => {
    await ed.locator('.ribtab', { hasText: /^\s*File\s*$/ }).click()
    await ed.locator('#fm-btn-save-copy').click()
    await ed.locator(`.btn-doc-format[format-ext=".${format}"]:visible`).first().click()
    const ask = ed.locator('.asc-window:visible').last()
    await ask.locator('input[type=text]').first().fill(name)
    await ask.getByRole('button', { name: 'OK' }).click()
  }
  for (const [format, name, saved] of [['pdf', 'Minutes', 'Minutes (2).pdf'], ['docx', 'Report', 'Report.docx'], ['odt', 'Open', 'Open.odt']]) {
    await saveCopy(format, name)
    const chooser = page.getByRole('dialog', { name: `Save ${name}.${format} in` })
    await expect(chooser).toBeVisible({ timeout: 60_000 })
    await chooser.getByRole('navigation', { name: 'Folder' }).getByRole('button', { name: 'Files', exact: true }).click()
    await chooser.getByRole('button', { name: 'Archive' }).click()
    await expect(chooser.getByText('No folders inside')).toBeVisible()
    if (format === 'pdf') await shot(page, info, 'office-copy-1-folder')
    await chooser.getByRole('button', { name: 'Save here' }).click()
    await expect(page.getByText(`${saved} saved in Archive`)).toBeVisible()
    if (format === 'pdf') await shot(page, info, 'office-copy-2-saved')
    expect(await names('/Archive')).toContain(saved)
    expect(await names('/Work')).toEqual(['Report.docx'])
  }
  expect((await api.bytes('/Archive/Minutes (2).pdf')).subarray(0, 5).toString()).toBe('%PDF-')

  // Without another folder it stays beside the document.
  await saveCopy('pdf', 'Beside')
  await page.getByRole('dialog', { name: 'Save Beside.pdf in' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByText('Beside.pdf saved in Work')).toBeVisible()
  expect(await names('/Work')).toEqual(['Beside.pdf', 'Report.docx'])
  await api.ctx.dispose()
})

// The spreadsheet editor stopped with an error as Hearth's window closed,
// and what was typed after it was lost.
for (const [kind, ext, part] of [['spreadsheet', 'xlsx', 'xl/sharedStrings.xml'], ['presentation', 'pptx', 'ppt/slides/slide1.xml']]) {
  test(`a ${kind} goes on after a copy of it was saved`, async ({ page, baseURL }, info) => {
    test.skip(isPhone(info), 'the phone editor has no Save copy as')
    const who = unique(info, 'omg')
    await makeUser(baseURL!, who)
    const api = await session(baseURL!, who)
    const doc = await api.json('POST', '/office/new', { folder: '/', kind, name: 'Budget' })
    const ed = await open(page, who, doc.id)
    await ed.locator('.ribtab', { hasText: /^\s*File\s*$/ }).click()
    await ed.locator('#fm-btn-save-copy').click()
    await ed.locator(`.btn-doc-format[format-ext=".${ext}"]:visible`).first().click()
    const ask = ed.locator('.asc-window:visible').last()
    await ask.locator('input[type=text]').first().fill('Second')
    await ask.getByRole('button', { name: 'OK' }).click()
    await page.getByRole('dialog', { name: `Save Second.${ext} in` }).getByRole('button', { name: 'Cancel' }).click({ timeout: 60_000 })
    await expect(page.getByText(`Second.${ext} saved in`)).toBeVisible()
    await page.waitForTimeout(1500)
    await type(page, 'Written after')
    await page.keyboard.press('Enter')
    await page.waitForTimeout(1500)
    await page.getByRole('button', { name: 'Back to files' }).click()
    expect(await until(async () => zipPart(await api.bytes(`/Budget.${ext}`), part).includes('Written after')), 'the words typed after the copy are in the file').toBe(true)
    await api.ctx.dispose()
  })
}

// A copy goes to the engine 5 MB at a time, each part under the key that
// the first one was given.
test('a copy of a big spreadsheet, sent in parts, has its first and last row', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const who = unique(info, 'omb')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const rows = 60_000
  const words = (n: number) => `Row ${n} ` + createHash('sha256').update(String(n)).digest('hex')
  const cells = Array.from({ length: rows }, (_, i) => `<row r="${i + 1}"><c r="A${i + 1}" t="inlineStr"><is><t>${words(i + 1)}</t></is></c></row>`).join('')
  const blank = await api.json('POST', '/office/new', { folder: '/', kind: 'spreadsheet', name: 'Blank' })
  const big = await api.put('/Big.xlsx', withParts(await api.bytes('/' + blank.name), {
    'xl/worksheets/sheet1.xml': (x) => x.replace(/<sheetData\s*\/>|<sheetData>[\s\S]*<\/sheetData>/, `<sheetData>${cells}</sheetData>`),
  }))
  const parts: string[] = []
  page.on('request', (r) => {
    if (!r.url().includes('/downloadas/')) return
    const cmd = JSON.parse(new URL(r.url()).searchParams.get('cmd') ?? '{}')
    parts.push(`${cmd.savetype}${cmd.savekey ? ' with key' : ''}`)
  })
  const ed = await open(page, who, big.id)
  await ed.locator('.ribtab', { hasText: /^\s*File\s*$/ }).click()
  await ed.locator('#fm-btn-save-copy').click()
  await ed.locator('.btn-doc-format[format-ext=".xlsx"]:visible').first().click()
  const ask = ed.locator('.asc-window:visible').last()
  await ask.locator('input[type=text]').first().fill('Copy')
  await ask.getByRole('button', { name: 'OK' }).click()
  await page.getByRole('dialog', { name: 'Save Copy.xlsx in' }).getByRole('button', { name: 'Cancel' }).click({ timeout: 120_000 })
  await expect(page.getByText('Copy.xlsx saved in')).toBeVisible()
  console.log('[Office copy in parts]', parts)
  expect(parts.length, 'sent in several parts').toBeGreaterThan(1)
  expect(parts[0]).toBe('0')
  expect(parts.slice(1).every((p) => p.endsWith('with key'))).toBe(true)
  const strings = zipPart(await api.bytes('/Copy.xlsx'), 'xl/sharedStrings.xml')
  expect(strings).toContain(words(1))
  expect(strings).toContain(words(rows))
  await api.ctx.dispose()
})
