// The editor's own Paste (right-click menu) against the real engine
// (scripts/office-engines.sh). Maintainer, 2026-12-08, on a Mac: Paste showed
// the browser's small "Paste" confirmation, which closed by itself the
// first time and left the editor's "use Ctrl+V" dialog; a later try
// worked. Hearth Office now reads the clipboard with
// navigator.clipboard.read() inside the menu press itself (sdkjs
// Button_Paste_New), and shows that dialog only when the browser refuses.
//
// Checked here, on the first try in a fresh editor:
// - the read starts while the press still counts as the person's
//   (navigator.userActivation.isActive at the call), in Chromium, Firefox
//   and WebKit;
// - the editor's own copy pastes from the menu without the dialog, in all
//   three (Firefox reads the page's own clipboard content without its
//   prompt; WebKit's "Paste" bubble is answered by the granted
//   clipboard-read, as the person's press would);
// - in Chromium with the clipboard permission granted, text copied outside
//   the editor (on Hearth's own page) pastes the same way;
// - in Chromium with the permission refused, the dialog does show;
// - the menu's Paste gives the same paragraph as Ctrl+V of the same copy
//   (Maintainer, the same day: the menu's paste came in blue, and one Ctrl+Z
//   turned it into plain text), and one Ctrl+Z takes it away whole.
//
// Desktop only: the phone editors have no right-click menu. Screenshots
// office-paste-*.
import { expect, test, type Frame, type Page, type TestInfo } from '@playwright/test'
import { writeFileSync } from 'node:fs'
import { makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { dismiss, docText, editor, loaded, session, until, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engines (scripts/office-engines.sh up)')
test.setTimeout(180_000)

// The person's yes to the browser's clipboard question: Chromium's
// permission, and in WebKit the answer its "Paste" bubble would get
// (Playwright's WebKit grants clipboard-read, nothing for writing).
// Firefox has none to grant and does not ask for the page's own content.
type Use<T> = (v: T) => Promise<void>
test.use({
  permissions: [async ({ browserName }: { browserName: string }, use: Use<string[]>) =>
    use(browserName === 'chromium' ? ['clipboard-read', 'clipboard-write'] : browserName === 'webkit' ? ['clipboard-read'] : []), { scope: 'test' }],
} as never)

declare global {
  interface Window { __reads: Array<boolean | null> }
}

async function newDoc(baseURL: string, info: TestInfo, prefix: string, name: string) {
  const who = unique(info, prefix)
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name })
  return { who, api, doc }
}

// openDoc signs in, opens the document and returns the editor's frame,
// with every clipboard read it makes recorded: whether the press still
// counted as the person's when the read was asked for (null where the
// browser does not say).
async function openDoc(page: Page, who: string, id: number): Promise<Frame> {
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + id)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  await ed.evaluate(() => {
    window.__reads = []
    const read = Clipboard.prototype.read
    Clipboard.prototype.read = function (this: Clipboard, ...args: Parameters<Clipboard['read']>) {
      const ua = (navigator as Navigator & { userActivation?: { isActive: boolean } }).userActivation
      window.__reads.push(ua ? ua.isActive : null)
      return read.apply(this, args)
    }
  })
  return ed
}

// typeLine clicks into the page and types a line at the document's end.
async function typeLine(page: Page, text: string) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.3)
  await page.keyboard.press('Control+End')
  await page.keyboard.type(text, { delay: 15 })
}

// settled waits until the editor has finished a paste (a paste that loads
// fonts is a long action, and keys pressed meanwhile are dropped: an Enter
// right after Ctrl+V was lost in Firefox, and the next paste joined the
// line before).
async function settled(ed: Frame) {
  await expect.poll(() => ed.evaluate(() => {
    const w = window as unknown as { editor?: { isLongAction(): boolean }, AscCommon: { g_clipboardBase: { IsWorking(): boolean, PasteReading: boolean } } }
    const clip = w.AscCommon.g_clipboardBase
    return !!w.editor && !w.editor.isLongAction() && !clip.PasteReading && !clip.IsWorking()
  }), { timeout: 15_000 }).toBe(true)
  await ed.page().waitForTimeout(300)
}

// menuPaste right-clicks the empty page below the text (the caret goes to
// the last, empty line) and presses the menu's Paste.
async function menuPaste(page: Page, ed: Frame, info: TestInfo, name: string) {
  await settled(ed)
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.7, { button: 'right' })
  const paste = ed.locator('li a:visible', { hasText: /^\s*Paste\s*$/ }).first()
  await expect(paste).toBeVisible({ timeout: 15_000 })
  await shot(page, info, name)
  await paste.click()
}

// Ask for the file once the editor has sent this change. A one-second
// delay raced its own one-second autosave threshold. Check the actual
// DOCX while it is still open, independently of the editor's status.
async function saved(ed: Frame, api: Awaited<ReturnType<typeof session>>, path: string, ok: (text: string) => boolean) {
  await settled(ed)
  await expect(ed.getByText('All changes saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  await ed.page().keyboard.press('Control+s')
  return until(async () => {
    try {
      return ok(docText(await api.bytes(path)))
    } catch {
      return false
    }
  })
}

const count = (text: string, part: string) => text.split(part).length - 1
const warning = (ed: Frame) => ed.locator('.copy-warning:visible')

test.describe('desktop', () => {
  test.skip(({ isMobile }) => isMobile, 'the phone editors have no right-click menu')

  test('the menu\'s Paste pastes the editor\'s own copy on the first try, without the keyboard dialog', async ({ page, baseURL }, info) => {
    const { who, api, doc } = await newDoc(baseURL!, info, 'opa', 'Own copy')
    const ed = await openDoc(page, who, doc.id)
    const line = 'Pasted on the first try'
    await typeLine(page, line)
    await page.keyboard.press('Shift+Home')
    await page.keyboard.press('Control+c')
    await page.keyboard.press('End')
    await page.keyboard.press('Enter')
    await menuPaste(page, ed, info, 'office-paste-menu')
    expect(await saved(ed, api, '/Own copy.docx', (t) => count(t, line) >= 2)).toBe(true)
    await expect(warning(ed)).toHaveCount(0)
    // One read, asked for inside the press.
    const reads = await ed.evaluate(() => window.__reads)
    expect(reads.length).toBe(1)
    expect(reads[0]).not.toBe(false)
    await shot(page, info, 'office-paste-own')
  })

  test('the menu\'s Paste pastes as Ctrl+V does, and one Ctrl+Z takes it away whole', async ({ page, baseURL }, info) => {
    const { who, api, doc } = await newDoc(baseURL!, info, 'opk', 'Same as keys')
    const ed = await openDoc(page, who, doc.id)
    const line = 'Same as the keyboard'
    await typeLine(page, line)
    await page.keyboard.press('Shift+Home')
    await page.keyboard.press('Control+c')
    await page.keyboard.press('End')
    await page.keyboard.press('Enter')
    await page.keyboard.press('Control+v')
    await settled(ed)
    await page.keyboard.press('Enter')
    await menuPaste(page, ed, info, 'office-paste-keys-menu')
    const file = '/Same as keys.docx'
    const three = await saved(ed, api, file, (t) => count(t, line) === 3)
    // Kept when the count is wrong, so the failure shows what was saved.
    if (!three) writeFileSync(info.outputPath('Same as keys.docx'), await api.bytes(file))
    expect(three).toBe(true)
    // The paragraphs holding the line, without the ids each paragraph and
    // run gets: the keyboard's paste and the menu's are the same. Runs
    // with no text and the paragraph mark's own run properties are left
    // out: they follow where the caret stood and whether Enter was pressed
    // after (two keyboard pastes one after the other differ in them too).
    const paragraphs = (xml: string) => (xml.match(/<w:p[ >][\s\S]*?<\/w:p>/g) ?? [])
      .filter((p) => p.includes(line))
      .map((p) => p.replace(/ w14:(paraId|textId)="[^"]*"| w:rsid\w*="[^"]*"/g, '')
        .replace(/<w:r>(<w:rPr>(?:(?!<\/w:rPr>)[\s\S])*<\/w:rPr>)?<\/w:r>|<w:r\/>/g, '')
        .replace(/(<w:pPr>(?:(?!<\/w:pPr>)[\s\S])*?)<w:rPr>(?:(?!<\/w:rPr>)[\s\S])*<\/w:rPr>(<\/w:pPr>)/, '$1$2'))
    const ps = paragraphs(zipPart(await api.bytes(file), 'word/document.xml'))
    expect(ps.length).toBe(3)
    expect(ps[2]).toBe(ps[1])
    // One Ctrl+Z: the menu's paste is gone, not merely restyled.
    await page.keyboard.press('Control+z')
    expect(await saved(ed, api, file, (t) => count(t, line) === 2)).toBe(true)
    await expect(warning(ed)).toHaveCount(0)
  })

  test('the menu\'s Paste pastes text copied outside the editor (Chromium, permission granted)', async ({ page, baseURL, browserName }, info) => {
    test.skip(browserName !== 'chromium', 'only Chromium lets a test grant the clipboard permission; Firefox and WebKit ask the person')
    const { who, api, doc } = await newDoc(baseURL!, info, 'opo', 'Outside')
    const ed = await openDoc(page, who, doc.id)
    const line = 'Copied on another page'
    // Hearth's own page (another origin than the editor's) puts it on the
    // system clipboard, as a copy in another tab or application would.
    await page.evaluate(async (text) => {
      await navigator.clipboard.write([new ClipboardItem({
        'text/html': new Blob([`<p><b>${text}</b></p>`], { type: 'text/html' }),
        'text/plain': new Blob([text], { type: 'text/plain' }),
      })])
    }, line)
    await typeLine(page, 'Before')
    await page.keyboard.press('Enter')
    await menuPaste(page, ed, info, 'office-paste-outside-menu')
    expect(await saved(ed, api, '/Outside.docx', (t) => t.includes(line))).toBe(true)
    await expect(warning(ed)).toHaveCount(0)
    expect(await ed.evaluate(() => window.__reads)).toEqual([true])
  })

  test('the keyboard dialog shows when the browser refuses the read (Chromium, permission refused)', async ({ page, context, baseURL, browserName }, info) => {
    test.skip(browserName !== 'chromium', 'Chromium refuses at once without the permission; Firefox and WebKit would wait on their prompt')
    const { who, doc } = await newDoc(baseURL!, info, 'opr', 'Refused')
    const ed = await openDoc(page, who, doc.id)
    await context.clearPermissions()
    await typeLine(page, 'Nothing to paste here')
    await page.keyboard.press('Enter')
    await menuPaste(page, ed, info, 'office-paste-refused-menu')
    await expect(warning(ed)).toBeVisible({ timeout: 10_000 })
    await shot(page, info, 'office-paste-refused')
    expect(await ed.evaluate(() => window.__reads)).toEqual([true])
  })
})
