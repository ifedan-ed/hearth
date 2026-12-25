// Typst documents in Files: a new document from each template (the New
// menu), its pages compiled in the browser,
// edited with errors shown at their line, saved as a version, exported to
// PDF on the server (saved beside it and downloaded); includes, pictures
// and a bibliography from the same folder; a hostile document that reads
// nothing outside its folder and nothing from elsewhere; a public link
// showing the pages read-only; and the agreement between the preview and
// the server's PDF. Desktop and phone width (and the iPhone's WebKit in
// the walkthrough project list, see playwright.config.ts).
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { APP_UA } from './app-mode'
import { adminPassword, isPhone, makeUser, password, shot, signIn, signOut, signedIn, unique } from './helpers'

const photo = readFileSync(join(import.meta.dirname, 'fixtures', 'photo.png'))

// person makes an account and returns an API client signed in as it.
async function person(baseURL: string, info: TestInfo, base: string) {
  const name = unique(info, base)
  const u = await makeUser(baseURL, name)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const r = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const h = { 'X-CSRF-Token': (await r.json()).csrf as string }
  const q = (p: string) => encodeURIComponent(p)
  return {
    name, id: u.id,
    put: async (path: string, body: string | Buffer) => {
      const res = await ctx.put(`/api/v1/files/content?path=${q(path)}`, { data: body, headers: h })
      expect(res.status(), await res.text()).toBe(200)
      return (await res.json()) as { id: number }
    },
    mkdir: (path: string) => ctx.post('/api/v1/files/folder', { data: { path }, headers: h }),
    read: async (path: string) => (await ctx.get(`/api/v1/files/content?path=${q(path)}`)).text(),
    list: async (path: string) => ((await (await ctx.get(`/api/v1/files/list?path=${q(path)}`)).json()).children ?? []).map((c: { name: string }) => c.name).sort() as string[],
    versions: async (path: string) => ((await (await ctx.get(`/api/v1/files/versions?path=${q(path)}`)).json()).versions ?? []) as unknown[],
    pdf: async (id: number) => {
      const res = await ctx.get(`/api/v1/documents/${id}/pdf`)
      expect(res.status(), res.status() === 200 ? '' : await res.text()).toBe(200)
      return res.body()
    },
    share: async (body: Record<string, unknown>) => {
      const res = await ctx.post('/api/v1/shares', { data: body, headers: h })
      expect(res.status(), await res.text()).toBe(201)
      return (await res.json()) as { token: string }
    },
    // api calls the API as the person (JSON in and out).
    api: async (method: string, path: string, data?: unknown) => {
      const res = await ctx.fetch('/api/v1' + path, { method, data, headers: h })
      expect(res.status(), await res.text()).toBeLessThan(300)
      return res.status() === 204 ? null : res.json()
    },
    dispose: () => ctx.dispose(),
  }
}

// Every request for a file's content, by path (the compiler's reads).
function watchReads(page: Page) {
  const out: string[] = []
  page.on('request', (r) => {
    const u = new URL(r.url())
    if (u.pathname.endsWith('/content')) out.push(u.searchParams.get('path') ?? '')
  })
  return out
}

// Policy complaints (CSP, Trusted Types) and page errors fail a test.
// In WebKit, Playwright's own screenshot styles (an inline <style> it
// adds to hide the caret) are refused by the page's policy and reported
// without a source; those are Playwright's, not the page's.
function watchPolicy(page: Page) {
  const bad: string[] = []
  const playwrights = (t: string) => /^Refused to apply a stylesheet because its hash/.test(t) || /^CSP violation: style-src-elem inline\s+:\d+$/.test(t.trim())
  page.on('console', (m) => {
    const t = m.text()
    if (/Content Security Policy|Trusted ?Type|TrustedHTML|TrustedScript|CSP violation|EvalError/i.test(t) && !(page.context().browser()?.browserType().name() === 'webkit' && playwrights(t))) bad.push(t)
  })
  // Safari's engine reports a request cut off by leaving the page as an
  // error, "due to access control checks" (the dashboard's recent files).
  page.on('pageerror', (e) => { if (!e.message.includes('due to access control checks')) bad.push(e.message) })
  return bad
}

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (e) => console.error(`CSP violation: ${e.violatedDirective} ${e.blockedURI} ${e.sample} ${e.sourceFile}:${e.lineNumber}`))
  })
})

async function openFile(page: Page, folder: string, name: string) {
  await page.goto('/files/all/' + folder.split('/').filter(Boolean).map(encodeURIComponent).join('/'))
  await page.getByRole('link', { name, exact: true }).click()
  const dialog = page.getByRole('dialog', { name })
  await pagesDrawn(dialog.page(), 1)
  return dialog
}

// pagesDrawn waits until the preview shows at least n pages and the first
// is drawn for the newest compile.
async function pagesDrawn(page: Page, n: number) {
  const pages = page.getByTestId('typst-pages')
  await expect.poll(async () => Number(await pages.getAttribute('data-pages')), { timeout: 60_000 }).toBeGreaterThanOrEqual(n)
  await expect.poll(async () => {
    const v = await pages.getAttribute('data-version')
    return page.locator('.ty-page').first().getAttribute('data-drawn').then((d) => d === v)
  }, { timeout: 30_000 }).toBe(true)
}

const doc = `#set page(paper: "a5")
#set text(font: "Libertinus Serif")
= A document
#include "parts/intro.typ"
#image("img/photo.png", width: 40%)
As shown by @knuth, typesetting is an art.
#bibliography("refs.bib")
`

test('templates, editing, errors, saving and export', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const a = await person(baseURL!, info, 'ty')
  await a.mkdir('/Work')
  const bad = watchPolicy(page)
  await signIn(page, a.name, password)
  await signedIn(page)

  // Each template from the New menu, opened at once with its pages.
  for (const [label, name, pages] of [['Letter', 'Letter.typ', 1], ['Report', 'Report.typ', 3], ['CV', 'CV.typ', 1]] as const) {
    await page.goto('/files/all/Work?new=typst')
    const dlg = page.getByRole('dialog', { name: 'New Typst document' })
    await dlg.getByRole('radio', { name: label }).click()
    await expect(dlg.getByLabel('Name')).toHaveValue(name.replace('.typ', ''))
    if (label === 'Letter') await shot(page, info, 'typst-01-new')
    await dlg.getByRole('button', { name: 'Create' }).click()
    const v = page.getByRole('dialog', { name })
    await expect(v).toBeVisible()
    await pagesDrawn(page, pages)
    await shot(page, info, `typst-02-${label.toLowerCase()}`)
    await v.getByRole('button', { name: 'Close' }).click()
  }

  // The report: edit, see an error at its line, fix it, save.
  const v = await openFile(page, '/Work', 'Report.typ')
  await v.getByRole('button', { name: 'Edit' }).click()
  const editor = v.getByRole('textbox', { name: 'Typst source' })
  await expect(editor).toBeVisible()
  // The caret to the start of the document by a click there (the chords
  // for it differ between platforms, and how many rows it is up from the
  // middle depends on how the lines wrap on this screen).
  const top = editor.locator('.cm-line').first()
  await expect(top).toContainText('// A report')
  await top.click({ position: { x: 8, y: 8 } })
  await page.keyboard.press('Home')
  await page.keyboard.type('A new first line with #nosuchthing in it.')
  await page.keyboard.press('Enter')
  await expect(v.locator('.ty-problems')).toContainText('unknown variable: nosuchthing')
  await expect(v.locator('.ty-mark-error')).toHaveCount(1)
  await shot(page, info, 'typst-03-error')
  for (let i = 0; i < ' with #nosuchthing in it.'.length; i++) {
    // Backspace runs through the line break first: step back over it.
    if (i === 0) await page.keyboard.press('ArrowLeft')
    await page.keyboard.press('Backspace')
  }
  await expect(v.locator('.ty-problems')).toHaveCount(0)
  // The keys stayed in the editor: the Files list behind it neither moved
  // nor deleted anything (Backspace once reached it from the editor).
  expect(await a.list('/Work')).toEqual(['CV.typ', 'Letter.typ', 'Report.typ'])
  if (isPhone(info)) {
    await v.getByRole('tab', { name: 'Preview' }).click()
    await pagesDrawn(page, 3)
  }
  await shot(page, info, 'typst-04-edit')
  if (isPhone(info)) await v.getByRole('tab', { name: 'Write' }).click()
  // No Save: the server writes the file a moment after typing stops.
  await expect.poll(() => a.read('/Work/Report.typ'), { timeout: 30_000 }).toContain('A new first line\n// A report')
  await expect(v.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible()
  expect((await a.versions('/Work/Report.typ')).length).toBeGreaterThanOrEqual(1)

  // A live edit has advanced the version since the original preview.
  const [source] = await Promise.all([page.waitForEvent('download'), v.getByRole('button', { name: 'Download', exact: true }).click()])
  expect(new URL(source.url()).searchParams.get('expectedFileId')).toMatch(/^[1-9]\d*$/)
  expect(readFileSync((await source.path())!, 'utf8')).toContain('A new first line\n// A report')

  // Export: saved beside it, then downloaded.
  await v.getByRole('button', { name: 'Export' }).click()
  await page.getByRole('menuitem', { name: 'Save PDF beside it' }).click()
  await expect(page.getByText('Saved Report.pdf')).toBeVisible({ timeout: 30_000 })
  await v.getByRole('button', { name: 'Export' }).click()
  const dl = page.waitForEvent('download')
  await page.getByRole('menuitem', { name: 'Download PDF' }).click()
  expect((await dl).suggestedFilename()).toBe('Report.pdf')
  // The other formats typst makes: pictures of the three pages as one
  // .zip, and HTML (marked experimental in the menu).
  await v.getByRole('button', { name: 'Export' }).click()
  await expect(page.getByRole('menuitem', { name: 'Download HTML (experimental)' })).toBeVisible()
  const png = page.waitForEvent('download')
  await page.getByRole('menuitem', { name: 'Download PNG' }).click()
  expect((await png).suggestedFilename()).toBe('Report-png.zip')
  await v.getByRole('button', { name: 'Export' }).click()
  const html = page.waitForEvent('download')
  await page.getByRole('menuitem', { name: 'Download HTML (experimental)' }).click()
  expect((await html).suggestedFilename()).toBe('Report.html')
  await shot(page, info, 'typst-05-exported')
  // The editor's text is never zoomed into on a phone (16 px or more).
  if (isPhone(info)) {
    const size = await editor.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))
    expect(size).toBeGreaterThanOrEqual(16)
  }
  expect(bad).toEqual([])
  await a.dispose()
})

// Citing from the References library (typst v2, step 2): Cite sets up the
// folder's bibliography from the library and a style, adds the
// #bibliography line, then finds a paper in the library and inserts its
// key; the preview reads the file and shows no error; the saved document
// cites it and its PDF exports.
test('citing from the References library', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = await person(baseURL!, info, 'tyc')
  const libs = (await a.api('GET', '/references/libraries')).libraries as { id: number; team?: number }[]
  const lib = libs.find((l) => !l.team)!.id
  for (const [title, family, year] of [['Rheumatic heart disease in Uganda', 'Okello', 2017], ['Penicillin prophylaxis after echocardiography', 'Beaton', 2022]] as const) {
    await a.api('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', title, 'container-title': 'The Lancet', author: [{ family, given: 'A.' }], issued: { 'date-parts': [[year]] } } })
  }
  await a.mkdir('/Paper')
  const { id } = await a.put('/Paper/paper.typ', '= Paper\n\nEchocardiography finds it early.\n')
  const bad = watchPolicy(page)
  // Fonts are fetched only as a document uses them: a Latin paper never
  // asks for the Chinese or emoji fonts.
  const fonts: string[] = []
  page.on('request', (r) => { if (r.url().includes('/typst-fonts-')) fonts.push(r.url().replace(/^.*\//, '')) })
  await signIn(page, a.name, password)
  await signedIn(page)
  const v = await openFile(page, '/Paper', 'paper.typ')
  await v.getByRole('button', { name: 'Edit' }).click()
  const editor = v.getByRole('textbox', { name: 'Typst source' })
  await expect(editor).toBeVisible()
  await editor.click()
  await page.keyboard.press('Control+End')
  await v.getByRole('button', { name: 'Cite' }).click()
  const dlg = page.getByRole('dialog', { name: 'Cite' })
  await dlg.getByLabel('Style').selectOption('vancouver')
  await shot(page, info, 'typst-cite-01-setup')
  await dlg.getByRole('button', { name: 'Use this library' }).click()
  // Set up: the dialog now searches.
  await dlg.getByLabel('Search').fill('Okello')
  await dlg.getByRole('button', { name: /Rheumatic heart disease in Uganda/ }).click()
  await expect(dlg).toBeHidden()
  await expect(editor).toContainText('@okello2017')
  await expect(editor).toContainText('#bibliography("references.bib", style: "vancouver")')
  await expect(v.locator('.ty-problems')).toHaveCount(0)
  if (isPhone(info)) await v.getByRole('tab', { name: 'Preview' }).click()
  await pagesDrawn(page, 1)
  await shot(page, info, 'typst-cite-02-cited')
  await expect.poll(() => a.read('/Paper/paper.typ'), { timeout: 30_000 }).toContain('@okello2017')
  expect(await a.read('/Paper/references.bib')).toContain('Penicillin prophylaxis')
  expect((await a.pdf(id)).subarray(0, 5).toString()).toBe('%PDF-')
  expect(fonts.length).toBeGreaterThan(0)
  expect(fonts.filter((f) => /CJK|Emoji|Arabic|Devanagari|Hebrew/.test(f))).toEqual([])
  expect(bad).toEqual([])
  await a.dispose()
})

// Packages (typst v2, step 3): an import of a Typst Universe package (the
// stand-in registry, scripts/typst-registry) compiles in the preview from
// Hearth's mirror, with the package it imports, and exports on the server;
// the browser asks nothing but Hearth; a visitor of a public link gets the
// mirrored package; a version that does not exist says so at its line;
// the admins see what is mirrored.
test('packages from Typst Universe, through Hearth', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = await person(baseURL!, info, 'typ')
  await a.mkdir('/Pkg')
  const { id } = await a.put('/Pkg/uses.typ', '#import "@preview/greet:0.2.0": greet\n= With a package\n#greet[Hearth]\n')
  await a.put('/Pkg/bad.typ', '#import "@preview/greet:9.9.9": greet\n')
  const elsewhere: string[] = []
  page.on('request', (r) => { if (!r.url().startsWith(baseURL!) && !/^(data|blob):/.test(r.url())) elsewhere.push(r.url()) })
  const bad = watchPolicy(page)
  await signIn(page, a.name, password)
  await signedIn(page)
  const v = await openFile(page, '/Pkg', 'uses.typ')
  await expect(v.locator('.ty-problems')).toHaveCount(0)
  await shot(page, info, 'typst-pkg-01-preview')
  expect((await a.pdf(id)).subarray(0, 5).toString()).toBe('%PDF-')
  await v.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('link', { name: 'bad.typ', exact: true }).click()
  await expect(page.locator('.ty-problems')).toContainText('@preview/greet:9.9.9')
  await shot(page, info, 'typst-pkg-02-missing')
  expect(elsewhere).toEqual([])
  expect(bad).toEqual([])
  // A visitor reads the mirrored package from Hearth too.
  const share = await a.share({ path: '/Pkg', type: 'link', permissions: 1 })
  const visitor = await page.context().browser()!.newContext()
  const vp = await visitor.newPage()
  await vp.goto(`/s/${share.token}`)
  await vp.getByRole('button', { name: /uses\.typ/ }).click()
  await pagesDrawn(vp, 1)
  await expect(vp.locator('.ty-problems')).toHaveCount(0)
  await visitor.close()
  // The admins' list.
  if (!isPhone(info)) {
    await page.getByRole('dialog', { name: 'bad.typ' }).getByRole('button', { name: 'Close' }).click()
    await signOut(page)
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/typst-packages')
    await expect(page.getByRole('list', { name: 'Mirrored packages' })).toContainText('greet')
    await expect(page.getByRole('list', { name: 'Mirrored packages' })).toContainText('hello')
    await shot(page, info, 'typst-pkg-03-admin')
  }
  await a.dispose()
})

// The editor's help (typst v2, step 6): completion of typst's names and
// a function's parameters, the explanation of a name under the pointer,
// the outline, a click in the pages finding its source and the caret's
// line shown on its page, and a picture added to the folder and placed.
test('editor help: completion, hover, outline, pages and source', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'pointer and keyboard help: desktop')
  test.setTimeout(180_000)
  const a = await person(baseURL!, info, 'tyh')
  await a.mkdir('/Help')
  await a.put('/Help/help.typ', '= Introduction\nThe first words of the text.\n\n= Methods\nWe measured everything twice.\n')
  await signIn(page, a.name, password)
  await signedIn(page)
  const v = await openFile(page, '/Help', 'help.typ')
  // A click on the second heading in the pages selects it in the source.
  const second = v.locator('.ty-page-box').first()
  await v.getByRole('button', { name: 'Edit' }).click()
  const editor = v.getByRole('textbox', { name: 'Typst source' })
  await expect(editor).toBeVisible()
  const box = (await second.boundingBox())!
  // "Methods" sits about a fifth of the way down an A4 page's text.
  await page.mouse.click(box.x + box.width * 0.2, box.y + box.height * 0.155)
  // The heading's words are selected in the source (CodeMirror draws its
  // selection itself).
  await expect(v.locator('.cm-selectionBackground').first()).toBeVisible()
  await expect(v.locator('.cm-activeLine')).toContainText(/Methods|measured/)
  // The caret's line is shown on its page.
  await expect(v.locator('.ty-mark')).toHaveCount(1)
  await shot(page, info, 'typst-help-01-jump')
  // Completion: a name after #, then its parameters.
  await editor.click()
  await page.keyboard.press('Control+End')
  // A "#" alone at the end of the text first: typst reports it at a
  // point where the document ends, and the editor must underline it and
  // carry on (an empty underline threw and took the editor away, with the
  // rest of the typing; diagmarks.ts). Wait for that compile's problem.
  await page.keyboard.type('\n#')
  await expect(v.locator('.ty-problems')).toBeVisible()
  await page.keyboard.type('headi')
  const list = v.locator('.cm-tooltip-autocomplete')
  // Enter takes the option only once the list has stood for CodeMirror's
  // interactionDelay (75 ms after it opened); sooner, Enter is a new
  // line, as for a person who has not seen the list yet. The letters are
  // typed at once, so under load the list opened just before the test's
  // Enter, which then broke the line (2 of 3 runs at load 94). Wait for
  // the list of the last letter, then past that delay, which counts from
  // an opening already drawn.
  await expect(list.locator('[aria-selected="true"]')).toContainText(/^heading/)
  await page.waitForTimeout(150)
  await page.keyboard.press('Enter')
  await page.keyboard.type('lev')
  await expect(list).toContainText('level')
  await shot(page, info, 'typst-help-02-complete')
  // Hover: the explanation of "heading".
  const word = v.locator('.cm-line', { hasText: '#heading(lev' })
  const wb = (await word.boundingBox())!
  await page.mouse.move(wb.x + 30, wb.y + wb.height / 2)
  await expect(v.locator('.ty-hint')).toContainText('A section heading.')
  await shot(page, info, 'typst-help-03-hover')
  // The outline lists the headings.
  await v.getByRole('button', { name: 'Outline' }).click()
  await page.getByRole('menuitem', { name: /Methods/ }).click()
  await expect(v.locator('.cm-activeLine')).toContainText('= Methods')
  // A picture added from the editor lands in the folder and is placed.
  const chooser = page.waitForEvent('filechooser')
  await v.getByRole('button', { name: 'Add a file' }).click()
  await (await chooser).setFiles({ name: 'dot.png', mimeType: 'image/png', buffer: photo })
  await expect(editor).toContainText('#image("dot.png")')
  expect(await a.list('/Help')).toContain('dot.png')
  await a.dispose()
})

test('a document uses its folder and nothing outside it', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = await person(baseURL!, info, 'tyf')
  await a.mkdir('/Paper')
  await a.mkdir('/Paper/parts')
  await a.mkdir('/Paper/img')
  await a.mkdir('/Private')
  await a.put('/Private/secret.txt', 'PRIVATE')
  await a.put('/Paper/parts/intro.typ', 'An introduction, from its own file.')
  await a.put('/Paper/img/photo.png', photo)
  await a.put('/Paper/refs.bib', '@book{knuth, title={The TeXbook}, author={Knuth, Donald}, year={1984}}')
  await a.put('/Paper/paper.typ', doc)
  await a.put('/Paper/evil.typ', '#read("../Private/secret.txt")\n#image("/../../Private/x.png")\n#import "@preview/cetz:0.3.0"\n#image("https://example.org/x.png")\n')
  const reads = watchReads(page)
  const elsewhere: string[] = []
  page.on('request', (r) => { if (!r.url().startsWith(baseURL!) && !/^(data|blob):/.test(r.url())) elsewhere.push(r.url()) })
  const bad = watchPolicy(page)
  await signIn(page, a.name, password)
  await signedIn(page)

  const v = await openFile(page, '/Paper', 'paper.typ')
  await expect(v.locator('.ty-problems')).toHaveCount(0)
  await shot(page, info, 'typst-06-folder')
  await v.getByRole('button', { name: 'Close' }).click()

  await page.goto('/files/all/Paper')
  await page.getByRole('link', { name: 'evil.typ', exact: true }).click()
  const e = page.getByRole('dialog', { name: 'evil.typ' })
  await expect(e.locator('.ty-problems')).toBeVisible({ timeout: 60_000 })
  await shot(page, info, 'typst-07-hostile')
  // Every file the compiler read is inside the folder; nothing went
  // elsewhere; the private file was never asked for.
  for (const p of reads) expect(p.startsWith('/Paper/'), p).toBe(true)
  // (typst.ts pins a climb above the folder at the folder's top, as
  // Typst does for "/": "../Private/secret.txt" is looked for, and not
  // found, as /Paper/Private/secret.txt.)
  expect(reads).not.toContain('/Private/secret.txt')
  expect(elsewhere).toEqual([])
  expect(bad).toEqual([])
  await a.dispose()
})

test('a public link shows the pages read-only, compiled by the visitor', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = await person(baseURL!, info, 'typ')
  await a.mkdir('/Shared')
  await a.mkdir('/Shared/parts')
  await a.mkdir('/Shared/img')
  await a.put('/Shared/parts/intro.typ', 'An introduction.')
  await a.put('/Shared/img/photo.png', photo)
  await a.put('/Shared/refs.bib', '@book{knuth, title={The TeXbook}, author={Knuth, Donald}, year={1984}}')
  await a.put('/Shared/paper.typ', doc)
  const s = await a.share({ path: '/Shared', type: 'link', permissions: 1 })
  const calls: string[] = []
  page.on('request', (r) => calls.push(new URL(r.url()).pathname))
  await page.goto(`/s/${s.token}`)
  await page.getByRole('button', { name: /paper\.typ/ }).click()
  await pagesDrawn(page, 1)
  await expect(page.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  // The visible window only (the link's viewer is a fixed layer).
  await page.screenshot({ path: `screenshots/${info.project.name}/typst-08-public.png`, timeout: 20_000 })
  // The server only served files: no compile, no export for a visitor.
  expect(calls.some((c) => c.includes('/documents/'))).toBe(false)
  await a.dispose()
})

// The preview and the server's PDF agree: the same page count, and page
// 1 drawn by each differs in under 1.5 % of its pixels (anti-aliasing of
// two renderers); a document set in another font, as a control, differs
// in far more, so the measure would see a change of fonts or line breaks.
// agreement opens folder/name.typ (already uploaded with other.typ, the
// control) and measures; shot names the pictures kept for the record.
async function agreement(page: Page, a: Awaited<ReturnType<typeof person>>, info: TestInfo, folder: string, id: number, other: number, shot: string) {
  const v = await openFile(page, folder, 'agree.typ')
  const previewPages = Number(await page.getByTestId('typst-pages').getAttribute('data-pages'))
  const canvas = v.locator('.ty-page').first()
  const { png, w } = await canvas.evaluate(async (c: HTMLCanvasElement) => ({ png: c.toDataURL('image/png'), w: c.width }))
  mkdirSync(info.outputDir, { recursive: true })
  const dir = mkdtempSync(join(info.outputDir, 'agree-'))
  const render = async (fileID: number, name: string) => {
    const pdf = await a.pdf(fileID)
    writeFileSync(join(dir, `${name}.pdf`), pdf)
    // At the preview's pixels per point (A4 is 595.28 pt wide).
    execFileSync('pdftoppm', ['-r', String((w / 595.276) * 72), '-f', '1', '-l', '1', '-png', '-singlefile', join(dir, `${name}.pdf`), join(dir, name)], { stdio: ['ignore', 'pipe', 'ignore'] })
    const pages = Number(/Pages:\s+(\d+)/.exec(execFileSync('pdfinfo', [join(dir, `${name}.pdf`)]).toString())![1])
    return { pages, png: 'data:image/png;base64,' + readFileSync(join(dir, `${name}.png`)).toString('base64') }
  }
  const same = await render(id, 'agree')
  const diff = await render(other, 'other')
  expect(same.pages).toBe(previewPages)
  // The pictures, for the record.
  const shots = join(import.meta.dirname, '..', 'screenshots', 'desktop')
  writeFileSync(join(shots, `${shot}-preview.png`), Buffer.from(png.split(',')[1], 'base64'))
  writeFileSync(join(shots, `${shot}-pdf.png`), Buffer.from(same.png.split(',')[1], 'base64'))
  // Both drawn at a third of the size with smoothing (two renderers
  // anti-alias glyph edges differently; a moved line or another font
  // still moves whole words), then the share of pixels whose grey
  // differs by more than a fifth.
  const differ = (x: string, y: string) => page.evaluate(async ([x, y]) => {
    const load = (s: string) => new Promise<HTMLImageElement>((ok) => { const i = new Image(); i.onload = () => ok(i); i.src = s })
    const [a, b] = await Promise.all([load(x), load(y)])
    const W = Math.round(Math.min(a.width, b.width) / 3), H = Math.round(Math.min(a.height, b.height) / 3)
    const px = (i: HTMLImageElement) => {
      const c = new OffscreenCanvas(W, H)
      const g = c.getContext('2d')!
      g.imageSmoothingQuality = 'high'
      g.drawImage(i, 0, 0, W, H)
      return g.getImageData(0, 0, W, H).data
    }
    const p = px(a), q = px(b)
    let n = 0
    for (let i = 0; i < p.length; i += 4) {
      const ga = (p[i] + p[i + 1] + p[i + 2]) / 3, gb = (q[i] + q[i + 1] + q[i + 2]) / 3
      if (Math.abs(ga - gb) > 51) n++
    }
    return n / (W * H)
  }, [x, y] as const)
  const agree = await differ(png, same.png)
  const control = await differ(png, diff.png)
  rmSync(dir, { recursive: true, force: true })
  await v.getByRole('button', { name: 'Close' }).click()
  return { pages: previewPages, agree, control }
}

test('the preview agrees with the exported PDF', async ({ page, baseURL, browserName }, info) => {
  test.skip(isPhone(info) || browserName !== 'chromium', 'once, on the desktop')
  test.setTimeout(240_000)
  const a = await person(baseURL!, info, 'tya')
  await a.mkdir('/Agree')
  await a.mkdir('/Features')
  // A line in the other scripts' faces (Noto: Arabic, Hebrew, Devanagari,
  // CJK, colour emoji), which the browser fetches only when a page uses
  // them.
  const text = '#set page(paper: "a4")\n#set text(font: "Libertinus Serif", size: 11pt)\n= Agreement\n' +
    '张伟 김민준 أحمد بن علي שלום देवनागरी 🙂\n\n' +
    Array.from({ length: 6 }, (_, i) => `== Part ${i + 1}\n#lorem(160)\n$ sum_(k=1)^n k = (n(n+1))/2 $\n`).join('')
  const { id } = await a.put('/Agree/agree.typ', text)
  const { id: other } = await a.put('/Agree/other.typ', text.replace('Libertinus Serif', 'Inter'))
  // What typst v2 step 1 added: a weight between two faces (500, with
  // Libertinus Serif's 400 and 600: the tie typst breaks by the fonts'
  // order, so the preview must follow the server's), New Computer Modern,
  // colour emoji, a program listing read from any kind of file.
  const features = '#set page(paper: "a4")\n#set text(font: "Libertinus Serif", size: 12pt)\n' +
    '#text(weight: "medium")[Medium weight between two faces.]\n\n#text(font: "New Computer Modern")[New Computer Modern text, and IBM Plex: ' +
    '#text(font: "IBM Plex Sans", weight: 600)[six hundred.]]\n\nEmoji in colour: 🎉🍌🌍🚗\n\n#raw(read("code/main.py"), lang: "python", block: true)\n' +
    '#table(columns: 3, [*a*], [*b*], [*c*], [1], [2], [3])\n#lorem(120)\n'
  await a.mkdir('/Features/code')
  await a.put('/Features/code/main.py', 'def greet(name):\n    return f"Hello, {name}!"\n\nprint(greet("Hearth"))\n')
  const f1 = await a.put('/Features/agree.typ', features)
  const f2 = await a.put('/Features/other.typ', features.replace('size: 12pt', 'size: 13pt'))
  await signIn(page, a.name, password)
  await signedIn(page)
  for (const [folder, ids, shot] of [['/Agree', [id, other], 'typst-agree'], ['/Features', [f1.id, f2.id], 'typst-features']] as const) {
    const r = await agreement(page, a, info, folder, ids[0], ids[1], shot)
    console.log(`typst agreement ${folder}: ${r.pages} pages both; page 1 differs in ${(r.agree * 100).toFixed(2)} % of pixels (control: ${(r.control * 100).toFixed(2)} %)`)
    expect(r.agree).toBeLessThan(0.015)
    expect(r.control).toBeGreaterThan(r.agree * 3)
  }
  await a.dispose()
})

// Markdown export moved to Typst: before (what a person had: printing the
// formatted file from the browser) and after (Export PDF through Typst),
// page 1 of each as a picture and the time each took. Desktop only; the
// pictures go to screenshots/desktop for the record (docs/performance.md).
test('Markdown export: before and after', async ({ page, baseURL, browserName }, info) => {
  test.skip(isPhone(info) || browserName !== 'chromium', 'once, on the desktop')
  test.setTimeout(120_000)
  const a = await person(baseURL!, info, 'tym')
  await a.mkdir('/Notes')
  await a.mkdir('/Notes/img')
  await a.put('/Notes/img/photo.png', photo)
  const md = '# Field guide\n\nA short guide with **bold**, *emphasis*, `code` and a [link](https://example.org).\n\n' +
    '## Kit\n\n| Item | Weight | Notes |\n|:--|--:|:--|\n| Tent | 2.1 kg | Two-person |\n| Stove | 0.4 kg | Needs gas |\n\n' +
    '- [x] Pack the tent\n- [ ] Buy water\n\n```sh\ncurl -fsS https://example.org/forecast.json | jq .\n```\n\n> Leave no trace.\n\n![The camp](img/photo.png)\n\n' +
    Array.from({ length: 4 }, (_, i) => `## Day ${i + 1}\n\nWalk along the ridge, then down to the lake, where the path follows the shore for a while before it climbs again through the forest to the hut.\n`).join('\n')
  const { id } = await a.put('/Notes/guide.md', md)
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto('/files/all/Notes')
  await page.getByRole('link', { name: 'guide.md', exact: true }).click()
  await expect(page.locator('.md[data-state="done"]')).toBeVisible()
  mkdirSync(info.outputDir, { recursive: true })
  const dir = mkdtempSync(join(info.outputDir, 'md-'))
  let t0 = Date.now()
  writeFileSync(join(dir, 'before.pdf'), await page.pdf({ format: 'A4', printBackground: true }))
  const before = Date.now() - t0
  t0 = Date.now()
  writeFileSync(join(dir, 'after.pdf'), await a.pdf(id))
  const after = Date.now() - t0
  const shots = join(import.meta.dirname, '..', 'screenshots', 'desktop')
  for (const n of ['before', 'after']) {
    execFileSync('pdftoppm', ['-r', '60', '-f', '1', '-l', '1', '-png', '-singlefile', join(dir, `${n}.pdf`), join(shots, `typst-md-${n}`)])
  }
  console.log(`markdown to PDF: before (browser print) ${before} ms, after (Typst on the server, request included) ${after} ms`)
  rmSync(dir, { recursive: true, force: true })
  await a.dispose()
})

// The editor on the source pane's surfaces, light and dark, at both
// widths: the bar's buttons in the pane's text colour (the viewer's light
// grey for its dark bar made them look disabled), and the gutter and the
// caret's line from Hearth's tokens (CodeMirror's own light theme kept
// the gutter light grey in dark mode).
test('the editor takes the pane\'s colours, light and dark', async ({ page, baseURL }, info) => {
  const a = await person(baseURL!, info, 'tyc')
  await a.mkdir('/Look')
  await a.put('/Look/look.typ', '= Look\nSome text.\n')
  await signIn(page, a.name, password)
  await signedIn(page)
  const v = await openFile(page, '/Look', 'look.typ')
  await v.getByRole('button', { name: 'Edit' }).click()
  await expect(v.getByRole('textbox', { name: 'Typst source' })).toBeVisible()
  const outline = v.getByRole('button', { name: 'Outline' })
  await expect(outline).toBeVisible()
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    // Colours change over 150 ms.
    await expect.poll(() => outline.evaluate((el) => getComputedStyle(el).color === getComputedStyle(el.closest('.ty-source')!).color), { message: `${scheme}: the bar's buttons` }).toBe(true)
    await expect.poll(() => v.locator('.cm-gutters').evaluate((el) => {
      const pane = ((el.getRootNode() as ShadowRoot).host as HTMLElement).closest('.ty-source')!
      return getComputedStyle(el).backgroundColor === getComputedStyle(pane).backgroundColor
    }), { message: `${scheme}: the gutter on the pane's surface` }).toBe(true)
    await shot(page, info, `typst-editor-colours-${scheme}`)
  }
  await page.emulateMedia({ colorScheme: 'light' })
  await a.dispose()
})

// A document at its own address (/typst/<id>, Route.tsx), as the native
// apps open one: ?edit=1 starts in the editor; in a browser Close leads
// to its folder.
test('a document at its own address, straight into the editor', async ({ page, baseURL }, info) => {
  const a = await person(baseURL!, info, 'tyr')
  await a.mkdir('/Own')
  const { id } = await a.put('/Own/own.typ', '= Own\nSome text.\n')
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto(`/typst/${id}?edit=1`)
  const v = page.getByRole('dialog', { name: 'own.typ' })
  await expect(v.getByRole('textbox', { name: 'Typst source' })).toBeVisible({ timeout: 30_000 })
  await expect(page).toHaveTitle('own.typ - Hearth Suite')
  await shot(page, info, 'typst-route-edit')
  await v.getByRole('button', { name: 'View' }).click()
  await pagesDrawn(page, 1)
  await v.getByRole('button', { name: 'Close' }).click()
  await expect(page).toHaveURL(/\/files\/all\/Own$/)
  await page.goto(`/typst/${id}`)
  await pagesDrawn(page, 1)
  await v.getByRole('button', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  const open = details.getByRole('button', { name: 'Open', exact: true })
  await expect(details).toContainText('own.typ')
  await expect(v).toHaveCount(0)
  await open.click()
  await pagesDrawn(page, 1)
  if (isPhone(info)) await page.goBack()
  else await page.keyboard.press('Escape')
  await expect(v).toHaveCount(0)
  await expect(open).toBeFocused()
  await a.dispose()
})

test.describe("in the app's web view", () => {
  test.use({ userAgent: APP_UA })

  // The app's bar has the way back and the name: this bar keeps Edit,
  // View, Cite and Export, at its end.
  test('the bar has no second name, close, details or download', async ({ page, baseURL }, info) => {
    test.skip(!/phone|iphone/.test(info.project.name), 'the apps open Typst in a web view on phones')
    const a = await person(baseURL!, info, 'tya')
    await a.mkdir('/App')
    const { id } = await a.put('/App/app.typ', '= In the app\nSome text.\n')
    await signIn(page, a.name, password)
    await signedIn(page)
    await page.goto(`/typst/${id}`)
    const v = page.getByRole('dialog', { name: 'app.typ' })
    await pagesDrawn(page, 1)
    const bar = v.locator('.viewer-bar')
    await expect(bar.getByRole('button', { name: 'Edit' })).toBeVisible()
    for (const name of ['Close', 'Details', 'Download']) await expect(bar.getByRole('button', { name })).toHaveCount(0)
    await expect(bar.getByText('app.typ')).toHaveCount(0)
    await shot(page, info, 'typst-route-app')
    await bar.getByRole('button', { name: 'Edit' }).click()
    await expect(v.getByRole('textbox', { name: 'Typst source' })).toBeVisible()
    await shot(page, info, 'typst-route-app-edit')
    await a.dispose()
  })
})
