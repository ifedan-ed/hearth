// What is typed last reaches the file, against the real engine: a cell
// still open for typing when its person leaves, and characters a cell has
// to be given whole (emoji, Japanese).
import { expect, test, type Frame, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { dismiss, docText, editor, loaded, session, until, zip, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(240_000)
test.use({ actionTimeout: 20_000 })
// The tests tagged @engines run in Firefox and Safari's engine too.
test.beforeEach(({}, info) => test.skip(info.project.name !== 'desktop' && !(info.project.name.startsWith('desktop-') && info.tags.includes('@engines')), 'the desktop editor'))

type Api = Awaited<ReturnType<typeof session>>

// begin opens a new file of one kind from Files, ready to type in.
async function begin(page: Page, baseURL: string, who: string, kind = 'spreadsheet') {
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  await api.json('POST', '/office/new', { folder: '/', kind, name: 'Typed' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('link', { name: /^Typed\./ }).first().click()
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  return { api, ed }
}

// words is a workbook's text.
const words = async (api: Api) => {
  const b = await api.bytes('/Typed.xlsx')
  return zipPart(b, 'xl/sharedStrings.xml').replace(/<[^>]+>/g, '|')
}
// typed waits until the workbook has some text, and says it has this.
async function typed(api: Api, text: string) {
  await until(async () => (await words(api)) !== '', 30_000)
  expect(await words(api)).toContain(text)
}
const back = (page: Page) => page.getByRole('button', { name: 'Back to files' }).click()

for (const [i, text] of ['Plain', 'Dreié', 'Einsé😀', 'Vier😀', 'Fünf日本'].entries()) {
  test(`a sheet's only entry, ${text}, typed at once and closed`, async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'oty' + i))
    await page.keyboard.type(text)
    await page.keyboard.press('Enter')
    await back(page)
    await expect(page.locator('.office-stage')).toHaveCount(0)
    await typed(api, text)
    await api.ctx.dispose()
  })
}

test('an emoji is kept as a cell is opened again and added to', async ({ page, baseURL }, info) => {
  const { api } = await begin(page, baseURL!, unique(info, 'otf'))
  await page.keyboard.type('Vier😀')
  // The first emoji's font is fetched, and the editor takes no key meanwhile.
  await page.waitForTimeout(3000)
  await page.keyboard.press('Enter')
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('F2')
  await page.keyboard.type('😀 fünf')
  await page.keyboard.press('Enter')
  await back(page)
  await typed(api, 'Vier😀😀 fünf')
  await api.ctx.dispose()
})

test('an emoji typed in an .ods is in the file', async ({ page, baseURL }, info) => {
  const who = unique(info, 'oto'), TYPE = 'application/vnd.oasis.opendocument.spreadsheet', NS = 'urn:oasis:names:tc:opendocument:xmlns:'
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const doc = await api.put('/Typed.ods', zip([
    { name: 'mimetype', data: Buffer.from(TYPE) },
    { name: 'META-INF/manifest.xml', data: Buffer.from(`<manifest:manifest xmlns:manifest="${NS}manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="${TYPE}"/><manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/></manifest:manifest>`) },
    { name: 'content.xml', data: Buffer.from(`<office:document-content xmlns:office="${NS}office:1.0" xmlns:table="${NS}table:1.0" office:version="1.2"><office:body><office:spreadsheet><table:table table:name="One"><table:table-row><table:table-cell/></table:table-row></table:table></office:spreadsheet></office:body></office:document-content>`) },
  ]))
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await editor(page)
  await dismiss(page)
  await page.keyboard.type('Neu😀')
  await back(page)
  const text = async () => zipPart(await api.bytes('/Typed.ods'), 'content.xml')
  await until(async () => (await text()).includes('Neu'), 30_000)
  expect(await text()).toContain('Neu😀')
  await api.ctx.dispose()
})

// Leaving inside Hearth with the cell still open: the entry is taken.
const inside: Record<string, (page: Page, ed: Awaited<ReturnType<typeof editor>>) => Promise<void>> = {
  'Back': (page) => back(page),
  'the editor\'s X': (_, ed) => ed.locator('#slot-btn-close button').click(),
  'the app menu': async (page) => {
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    await page.getByRole('navigation', { name: 'All apps' }).getByRole('link', { name: 'Files' }).click()
  },
  'the browser\'s Back': async (page) => { await page.evaluate(() => history.back()) },
}
for (const [i, [name, go]] of Object.entries(inside).entries()) {
  test(`a cell still open is kept when leaving by ${name}`, async ({ page, baseURL }, info) => {
    const { api, ed } = await begin(page, baseURL!, unique(info, 'otl' + i))
    await page.keyboard.type('Unfinished')
    await page.waitForTimeout(2500)
    await go(page, ed)
    await expect(page.locator('.office-stage')).toHaveCount(0)
    await typed(api, 'Unfinished')
    await api.ctx.dispose()
  })
}

// Leaving the page itself: the browser asks first, and staying keeps the
// cell as it was. (A test's browser says yes to that question by itself
// unless the test answers it.)
const away: Record<string, (page: Page) => Promise<unknown>> = {
  'loading another page': (page) => page.goto('/files'),
  'loading it again': (page) => page.reload(),
  'closing the tab': (page) => page.close({ runBeforeUnload: true }),
}
for (const [i, [name, go]] of Object.entries(away).entries()) {
  test(`the browser asks before ${name} drops an open cell`, async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'ota' + i))
    await page.keyboard.type('Unfinished')
    await page.waitForTimeout(2500)
    let asked = ''
    page.on('dialog', async (d) => { asked = d.type(); await d.dismiss() })
    // Not waited for: a load the person refused never ends.
    void go(page).catch(() => {})
    await expect.poll(() => asked, { timeout: 10_000 }).toBe('beforeunload')
    await page.waitForTimeout(1500)
    await page.keyboard.type(' business')
    await page.keyboard.press('Enter')
    await back(page)
    await typed(api, 'Unfinished business')
    await api.ctx.dispose()
  })
}

for (const [kind, ext, part] of [['document', 'docx', 'word/document.xml'], ['presentation', 'pptx', 'ppt/slides/slide1.xml']]) {
  test(`a ${kind} left straight after typing has the words`, async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'otk' + ext[0]), kind)
    const box = (await page.locator('.office-frame').boundingBox())!
    await page.mouse.dblclick(box.x + box.width * 0.5, box.y + box.height * 0.5)
    await page.keyboard.type('Vier😀日本')
    await back(page)
    const text = async () => { const b = await api.bytes('/Typed.' + ext); return ext === 'docx' ? docText(b) : zipPart(b, part) }
    await until(async () => (await text()).includes('Vier'), 30_000)
    expect(await text()).toContain('Vier😀日本')
    await api.ctx.dispose()
  })
}

// The first emoji in an open file has its font fetched, and what is typed
// meanwhile is put in after it, keys and all. A person types on after 0.1
// to 0.25 s; the slowed font (1.5 s) stands for a weak line. A presentation
// has 😀's font (DejaVu Sans) from its opening, 🎉's (Noto Emoji) not.
const KINDS = {
  document: { ext: 'docx', part: 'word/document.xml', end: /<\/w:p>/, first: '😀' },
  presentation: { ext: 'pptx', part: 'ppt/slides/slide1.xml', end: /<\/a:p>|<a:br\b[^>]*>/, first: '🎉' },
  spreadsheet: { ext: 'xlsx', part: 'xl/sharedStrings.xml', end: /<\/si>/, first: '😀' },
}
type Kind = keyof typeof KINDS
// lines are the saved file's lines, or a workbook's texts.
async function lines(api: Api, kind: Kind) {
  const { ext, part, end } = KINDS[kind]
  const xml = zipPart(await api.bytes('/Typed.' + ext), part)
  return xml.split(end).map((p) => p.replace(/<[^>]+>/g, '').trim()).filter(Boolean)
}
// savedLines leaves the editor and waits for the file with the first word.
async function savedLines(page: Page, api: Api, kind: Kind) {
  await back(page)
  await until(async () => (await lines(api, kind)).some((l) => l.startsWith('Vier')), 30_000)
  const all = await lines(api, kind)
  await api.ctx.dispose()
  return all
}
// slowFonts delays every font asked for from now on, and says how many were.
async function slowFonts(page: Page) {
  const slowed = { count: 0 }
  await page.context().route(/\/fonts\/\d+/, async (route) => {
    slowed.count++
    await new Promise((r) => setTimeout(r, 1500))
    await route.continue()
  })
  return slowed
}
// place puts the caret on the page or in the slide's title, or picks a cell.
async function place(page: Page, kind: Kind) {
  const box = (await page.locator('.office-frame').boundingBox())!
  const at = [box.x + box.width * 0.5, box.y + box.height * 0.5] as const
  await (kind === 'spreadsheet' ? page.mouse.click(...at) : page.mouse.dblclick(...at))
}

for (const slow of [false, true]) {
  test.describe(slow ? 'a slowed font' : 'a font at its own speed', () => {
    // A font the service worker fetches cannot be slowed here.
    if (slow) test.use({ serviceWorkers: 'block' })
    for (const kind of Object.keys(KINDS) as Kind[]) {
      for (const gap of [0, 100, 250]) {
        test(`a ${kind}: typing on ${gap} ms after the first ${KINDS[kind].first}`, async ({ page, baseURL }, info) => {
          const { api } = await begin(page, baseURL!, unique(info, `otg${+slow}${kind[0]}${gap}`), kind)
          await place(page, kind)
          const slowed = slow && await slowFonts(page)
          await page.keyboard.type('Vier' + KINDS[kind].first)
          await page.waitForTimeout(gap)
          await page.keyboard.type('drei, zwei', { delay: gap ? 30 : 0 })
          await page.keyboard.press('Enter')
          expect(await savedLines(page, api, kind)).toEqual([`Vier${KINDS[kind].first}drei, zwei`])
          if (slowed) expect(slowed.count).toBeGreaterThan(0)
        })
      }
    }
  })
}

test.describe('keys while the font is fetched', () => {
  test.use({ serviceWorkers: 'block' })

  for (const kind of Object.keys(KINDS) as Kind[]) {
    test(`a ${kind} takes Backspace, Enter and arrows in their order`, async ({ page, baseURL }, info) => {
      const { api } = await begin(page, baseURL!, unique(info, 'otb' + kind[0]), kind)
      await place(page, kind)
      const slowed = await slowFonts(page)
      await page.keyboard.type('Vier😀dX')
      await page.keyboard.press('Backspace')
      await page.keyboard.type('rei 日本')
      await page.keyboard.press('Enter')
      if (kind === 'spreadsheet') {
        await page.keyboard.type('Links')
        await page.keyboard.press('ArrowRight')
        await page.keyboard.type('Rechts')
        await page.keyboard.press('Enter')
      } else {
        await page.keyboard.type('inks')
        for (let i = 0; i < 4; i++) await page.keyboard.press('ArrowLeft')
        await page.keyboard.type('L')
      }
      const want = kind === 'spreadsheet' ? ['Vier😀drei 日本', 'Links', 'Rechts'] : ['Vier😀drei 日本', 'Links']
      expect((await savedLines(page, api, kind)).sort()).toEqual(want.sort())
      expect(slowed.count).toBeGreaterThan(0)
    })
  }

  test('undo takes back the same as after ordinary typing', async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'otu'), 'document')
    await place(page, 'document')
    await slowFonts(page)
    // The first time the font is fetched meanwhile, the second time it is there.
    for (let i = 0; i < 2; i++) {
      await page.keyboard.type('Vier😀drei')
      await page.keyboard.press('Enter')
      await page.keyboard.type('zwei eins')
      await page.keyboard.press('Control+z')
      await page.waitForTimeout(3000)
      await page.keyboard.press('Control+End')
      await page.keyboard.press('Enter')
    }
    const all = await savedLines(page, api, 'document')
    const second = all.lastIndexOf('Vier😀drei')
    expect(second).toBeGreaterThan(0)
    expect(all.slice(0, second)).toEqual(all.slice(second))
    expect(all.join(' ')).not.toContain('zwei eins')
  })

  test('Japanese put together by an input method, then Enter and a word', async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'oti'), 'document')
    await place(page, 'document')
    const slowed = await slowFonts(page)
    const cdp = await page.context().newCDPSession(page)
    await page.keyboard.type('Vier')
    for (const text of ['に', 'にほ', '日本']) await cdp.send('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length })
    await cdp.send('Input.insertText', { text: '日本' })
    await page.keyboard.press('Enter')
    await page.keyboard.type('Drei')
    expect(await savedLines(page, api, 'document')).toEqual(['Vier日本', 'Drei'])
    expect(slowed.count).toBeGreaterThan(0)
  })
})

// A font chosen for a cell is fetched first, and the sheet takes no key
// meanwhile: what is typed is put in after it, in that font. Each round
// takes a font the file has not used.
const FONTS = ['AR PL UKai TW', 'Abyssinica SIL', 'Padauk', 'Tibetan Machine Uni', 'NanumGothic', 'TakaoGothic', 'Ubuntu', 'FreeSerif', 'Khmer OS', 'KacstOne']
const box = (ed: Frame) => ed.locator('#slot-field-fontname input')
// fromList picks a font in the list with the mouse. Its rows are pictures.
async function fromList(ed: Frame, font: string) {
  const row = await ed.evaluate((name) => {
    type Store = { findWhere(q: object): { get(k: string): string } }
    const w = window as unknown as { SSE: { getController(n: string): { getView(n: string): { cmbFontName: { store: Store } } } } }
    return w.SSE.getController('Toolbar').getView('Toolbar').cmbFontName.store.findWhere({ name }).get('id')
  }, font)
  await ed.locator('#slot-field-fontname button').click()
  await ed.locator(`#${row} a`).click()
}
// byName types a font's name in the box.
async function byName(page: Page, ed: Frame, font: string) {
  await box(ed).click()
  await page.keyboard.press('Control+a')
  await page.keyboard.type(font, { delay: 30 })
  await page.keyboard.press('Enter')
}
// cells is a sheet's first column: each cell's text and font.
async function cells(api: Api) {
  const b = await api.bytes('/Typed.xlsx')
  const all = (xml: string, tag: string) => [...xml.matchAll(new RegExp(`<${tag}\\b([^>]*?)(?:/>|>([\\s\\S]*?)</${tag}>)`, 'g'))]
  const texts = all(zipPart(b, 'xl/sharedStrings.xml'), 'si').map((m) => (m[2] ?? '').replace(/<[^>]+>/g, ''))
  const styles = zipPart(b, 'xl/styles.xml')
  const fonts = all(all(styles, 'fonts')[0]?.[2] ?? '', 'font').map((m) => /<name val="([^"]*)"/.exec(m[2] ?? '')?.[1] ?? '')
  const xfs = all(all(styles, 'cellXfs')[0]?.[2] ?? '', 'xf').map((m) => fonts[Number(/fontId="(\d+)"/.exec(m[1])?.[1] ?? 0)])
  return all(zipPart(b, 'xl/worksheets/sheet1.xml'), 'c').filter((m) => m[2]?.includes('<v>')).map((m) =>
    `${texts[Number(/<v>(\d+)<\/v>/.exec(m[2])![1])]} in ${xfs[Number(/ s="(\d+)"/.exec(m[1])?.[1] ?? 0)]}`)
}

const ways: Record<string, { wait: number, choose: (page: Page, ed: Frame, font: string) => Promise<void> }> = {
  'picked from the list, typing on after 0.1 s': { wait: 100, choose: (_, ed, font) => fromList(ed, font) },
  'named in the box, typing on after 0.1 s': { wait: 100, choose: byName },
  'named in the box, typing on after 2.5 s': { wait: 2500, choose: byName },
}
for (const slow of [false, true]) {
  test.describe(slow ? 'a cell\'s font on a slow line' : 'a cell\'s font at its own speed', { tag: '@engines' }, () => {
    if (slow) test.use({ serviceWorkers: 'block' })
    for (const [i, [name, { wait, choose }]] of Object.entries(ways).entries()) {
      test(name, async ({ page, baseURL }, info) => {
        const { api, ed } = await begin(page, baseURL!, unique(info, `otc${+slow}${i}`))
        await place(page, 'spreadsheet')
        const slowed = slow && await slowFonts(page)
        for (const [n, font] of FONTS.entries()) {
          await choose(page, ed, font)
          await page.waitForTimeout(wait)
          await page.keyboard.type(`${n}abcdefgh`, { delay: 100 })
          await page.keyboard.press('Enter')
          await page.waitForTimeout(slow ? 3500 : 1500)
        }
        await back(page)
        await until(async () => (await words(api)) !== '', 30_000)
        const got = await cells(api), want = FONTS.map((font, n) => `${n}abcdefgh in ${font}`)
        console.log(`${info.project.name}, ${info.titlePath.slice(-2).join(', ')}: ${want.filter((w) => got.includes(w)).length} of ${want.length}`, got.filter((g) => !want.includes(g)))
        expect(got).toEqual(want)
        if (slowed) expect(slowed.count).toBeGreaterThan(0)
        await api.ctx.dispose()
      })
    }
  })
}

test('after a font named in the box, an emoji does not stop the keys', { tag: '@engines' }, async ({ page, baseURL }, info) => {
  const { api, ed } = await begin(page, baseURL!, unique(info, 'otn'))
  await place(page, 'spreadsheet')
  await byName(page, ed, 'Padauk')
  await page.waitForTimeout(2500)
  await page.keyboard.type('Vier😀')
  await page.waitForTimeout(2500)
  await page.keyboard.type('drei', { delay: 100 })
  await page.keyboard.press('Enter')
  await back(page)
  await typed(api, 'Vier😀drei')
  await api.ctx.dispose()
})

// A paste while a font is fetched is put in where it was asked for, with
// its formatting, and what is typed after it follows it.
test.describe('a paste while a font is fetched', { tag: '@engines' }, () => {
  test.use({ serviceWorkers: 'block' })

  for (const kind of Object.keys(KINDS) as Kind[]) {
    test(`a ${kind}: copied words pasted after the first emoji`, async ({ page, baseURL }, info) => {
      const { api } = await begin(page, baseURL!, unique(info, 'otp' + kind[0]), kind)
      await place(page, kind)
      await page.keyboard.type('Kopie')
      if (kind === 'spreadsheet') {
        await page.keyboard.press('Enter')
        await page.keyboard.press('ArrowUp')
      } else {
        await page.keyboard.press('Shift+Home')
        await page.keyboard.press('Control+b')
      }
      await page.keyboard.press('Control+c')
      await page.waitForTimeout(500)
      if (kind === 'spreadsheet') await page.keyboard.press('ArrowDown')
      else {
        await page.keyboard.press('End')
        await page.keyboard.press('Control+b')
        await page.keyboard.press('Enter')
      }
      const slowed = await slowFonts(page)
      await page.keyboard.type('Vier' + KINDS[kind].first)
      await page.keyboard.press('Control+v')
      await page.keyboard.type('drei', { delay: 50 })
      await page.keyboard.press('Control+v')
      await page.keyboard.press('Enter')
      await page.keyboard.type('Ende')
      await page.keyboard.press('Enter')
      await page.waitForTimeout(5000)
      await back(page)
      await until(async () => (await lines(api, kind)).some((l) => l.startsWith('Vier')), 30_000)
      expect(await lines(api, kind)).toEqual(['Kopie', `Vier${KINDS[kind].first}KopiedreiKopie`, 'Ende'])
      // The words copied were bold, and are so three times.
      const xml = zipPart(await api.bytes('/Typed.' + KINDS[kind].ext), KINDS[kind].part)
      const bold = (xml.match(kind === 'document' ? /<w:r\b(?:(?!<\/w:r>).)*<w:b\/>(?:(?!<\/w:r>).)*Kopie/gs : /<a:rPr\b[^>]* b="1"(?:(?!<\/a:r>).)*Kopie/gs) ?? []).length
      if (kind !== 'spreadsheet') expect(bold).toBe(3)
      await api.ctx.dispose()
      expect(slowed.count).toBeGreaterThan(0)
    })
  }

  test('a cell copied and pasted while the font picked for another is fetched', async ({ page, baseURL }, info) => {
    const { api, ed } = await begin(page, baseURL!, unique(info, 'otq'))
    await place(page, 'spreadsheet')
    await page.keyboard.type('Kopie')
    await page.keyboard.press('Enter')
    await page.keyboard.press('ArrowUp')
    await page.keyboard.press('Control+c')
    await page.waitForTimeout(500)
    await page.keyboard.press('ArrowDown')
    const slowed = await slowFonts(page)
    await fromList(ed, 'Padauk')
    await page.waitForTimeout(100)
    await page.keyboard.press('Control+v')
    await page.keyboard.press('ArrowDown')
    await page.keyboard.type('Ende', { delay: 50 })
    await page.keyboard.press('Enter')
    await page.waitForTimeout(4000)
    await back(page)
    await until(async () => (await words(api)) !== '', 30_000)
    expect((await cells(api)).map((c) => c.split(' in ')[0])).toEqual(['Kopie', 'Kopie', 'Ende'])
    expect(slowed.count).toBeGreaterThan(0)
    await api.ctx.dispose()
  })

  // Only Chromium lets a test put words with their font on the clipboard.
  for (const kind of Object.keys(KINDS) as Kind[]) {
    test(`a ${kind}: typing on while a paste's own font is fetched`, async ({ page, baseURL, context, browserName }, info) => {
      test.skip(browserName !== 'chromium', 'the clipboard is written by the test')
      await context.grantPermissions(['clipboard-read', 'clipboard-write'])
      const { api } = await begin(page, baseURL!, unique(info, 'otr' + kind[0]), kind)
      await page.evaluate(() => navigator.clipboard.write([new ClipboardItem({
        'text/html': new Blob(['<p><b style="font-family: Padauk">Vier</b></p>'], { type: 'text/html' }),
        'text/plain': new Blob(['Vier'], { type: 'text/plain' }),
      })]))
      await place(page, kind)
      if (kind === 'spreadsheet') await page.keyboard.press('Escape')
      const slowed = await slowFonts(page)
      await page.keyboard.press('Control+v')
      if (kind === 'spreadsheet') await page.keyboard.press('ArrowDown')
      else await page.keyboard.press('Enter')
      await page.keyboard.type('Ende', { delay: 50 })
      await page.keyboard.press('Enter')
      await page.waitForTimeout(4000)
      const all = await savedLines(page, api, kind)
      expect(all.join(' ')).toMatch(/^Vier *Ende$/)
      expect(slowed.count).toBeGreaterThan(0)
    })
  }
})
