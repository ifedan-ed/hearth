// Notes: notebooks, sections and pages; typing with formatting saved as
// Markdown in Files; links and backlinks; a pasted picture; stylus ink
// (a real pen's pointer events, with pressure); an Excalidraw sketch;
// live co-editing between two people; search, the dashboard widget and
// the create row; the web clipper's bookmarklet; imports; Dictate when a
// speech model is there. Every step at desktop and phone width, with no
// policy complaints. Screenshots n0-nx. Speed (a page opening, typing)
// is notes-speed.spec.ts's, measured so that load cannot distort it.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, signOut, unique, watchPolicy, watchPopupPolicy, placeShare } from './helpers'
import { loadNotebooks } from './notesgen'

const sample = (name: string) => fileURLToPath(new URL(`../../internal/notes/importer/testdata/${name}`, import.meta.url))

// file reads a file of the person's through the Files API.
async function fileText(page: Page, path: string) {
  return page.evaluate(async (p) => (await fetch('/api/v1/files/content?path=' + encodeURIComponent(p))).text(), path)
}

const editor = (page: Page) => page.getByRole('textbox', { name: 'Page text' })

async function saved(page: Page) {
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 10_000 })
}

// showPage makes sure the page pane is in view (on a phone the list and
// the page take turns).
async function newNotebook(page: Page, info: TestInfo, name: string) {
  const n = await nav(page, 'Notebooks')
  await n.getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  await d.getByLabel('Name').fill(name)
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'General' })).toBeVisible()
  void info
}

async function newPage(page: Page, title: string) {
  await page.getByRole('region', { name: 'Pages' }).getByRole('button', { name: 'New page' }).first().click()
  const t = page.getByLabel('Page title')
  await expect(t).toHaveValue('Untitled page')
  await t.fill(title)
  await t.press('Enter')
  // No waiting: a key straight after Enter goes into the page.
}

test('notes: notebooks, pages, formatting, links, pictures, ink, sketch', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nt')
  await makeUser(baseURL!, name, { displayName: 'Nora Notes' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.evaluate(() => localStorage.clear())
  await openApp(page, 'Notes')
  await expect(page.getByText('No notebooks yet')).toBeVisible()
  await shot(page, info, 'n0-empty')

  await newNotebook(page, info, 'Medicine')
  await newPage(page, 'Ward round')
  // Typing with the toolbar: a heading, bold, a list, a to-do.
  const ed = editor(page)
  await page.getByLabel('Style').selectOption({ label: 'Heading 2' })
  await page.keyboard.type('Bed 4')
  await page.keyboard.press('Enter')
  await page.keyboard.type('Fever settled on ')
  await page.getByRole('button', { name: 'Bold' }).click()
  await page.keyboard.type('amoxicillin')
  await page.getByRole('button', { name: 'Bold' }).click()
  await page.keyboard.type(' day 3.')
  await page.keyboard.press('Enter')
  await page.getByRole('button', { name: 'To-do list' }).click()
  await page.keyboard.type('Repeat FBC')
  await saved(page)
  // Saved: leaving asks nothing.
  expect(await page.evaluate(() => window.dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true)
  const md = await fileText(page, '/Notebooks/Medicine/General/Ward round.md')
  expect(md).toContain('hearth-id: ')
  expect(md).toContain('## Bed 4')
  expect(md).toContain('Fever settled on **amoxicillin** day 3.')
  expect(md).toContain('- [ ] Repeat FBC')
  await shot(page, info, 'n1-page')

  // A pasted picture is stored beside the page.
  await ed.click()
  await page.keyboard.press('Control+End')
  await ed.evaluate((el, png) => {
    const bytes = Uint8Array.from(atob(png), (c) => c.charCodeAt(0))
    const dt = new DataTransfer()
    dt.items.add(new File([bytes], 'rash.png', { type: 'image/png' }))
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  }, readFileSync(fileURLToPath(new URL('fixtures/photo.png', import.meta.url))).toString('base64'))
  await expect(page.locator('.note-image img')).toBeVisible()
  await expect.poll(async () => (await page.locator('.note-image img').evaluate((i: HTMLImageElement) => i.naturalWidth)) > 0).toBe(true)
  await saved(page)
  expect(await fileText(page, '/Notebooks/Medicine/General/Ward round.md')).toMatch(/!\[rash\.png\]\(\.\.\/_resources\/[0-9a-f]{8}-rash\.png\)/)

  // Ink: a pen draws at once, with its pressure, and turns Draw on; a
  // mouse draws in Draw.
  await page.getByRole('button', { name: 'Ink (draw with a pen)' }).click()
  const canvas = page.getByRole('img', { name: 'Ink drawing' })
  // The ink editor in place (the page's editor may make the block's view
  // again first: events sent to the view it replaced reach nothing). A pen
  // before the editor has loaded is notes-ink.spec's.
  await expect(canvas).toHaveClass(/tool-/, { timeout: 15_000 })
  await canvas.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const ev = (type: string, x: number, y: number, pressure: number) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: 'pen', pointerId: 7, pressure, clientX: r.left + x, clientY: r.top + y, bubbles: true, cancelable: true, buttons: type === 'pointerup' ? 0 : 1,
    }))
    ev('pointerdown', 40, 40, 0.3)
    for (let i = 1; i <= 30; i++) ev('pointermove', 40 + i * 8, 40 + Math.sin(i / 3) * 25, 0.3 + i / 60)
    ev('pointerup', 280, 60, 0)
  })
  // The ink editor may still be loading: it takes the stroke over.
  await expect(canvas).toHaveAttribute('data-strokes', '1', { timeout: 20_000 })
  // The pen put the drawing in Draw, so the mouse draws too.
  const ink = page.locator('.note-ink')
  await expect(ink.getByRole('button', { name: 'Draw', exact: true })).toHaveAttribute('aria-pressed', 'true')
  const box = (await canvas.boundingBox())!
  await page.mouse.move(box.x + 60, box.y + 120)
  await page.mouse.down()
  for (let i = 1; i <= 15; i++) await page.mouse.move(box.x + 60 + i * 12, box.y + 120 + (i % 4) * 6)
  await page.mouse.up()
  await expect(canvas).toHaveAttribute('data-strokes', '2')
  await expect.poll(async () => {
    const m = /\]\(\.\.\/_resources\/([0-9a-f]{8}-ink\.ink\.svg)\)/.exec(await fileText(page, '/Notebooks/Medicine/General/Ward round.md'))
    if (!m) return 0
    return ((await fileText(page, '/Notebooks/Medicine/_resources/' + m[1])).match(/<path /g) ?? []).length
  }, { timeout: 15_000 }).toBe(2)
  // The picture is still there: the drawing went in after it.
  await expect(page.locator('.note-image img')).toHaveCount(1)
  await shot(page, info, 'n2-ink')
  await ink.getByRole('button', { name: 'Draw', exact: true }).click()

  // A sketch in Excalidraw: a rectangle, then Done; the page shows it.
  await page.getByRole('button', { name: 'Sketch', exact: true }).click()
  const sketch = page.getByRole('dialog', { name: 'Sketch' })
  await expect(sketch.locator('canvas').first()).toBeVisible({ timeout: 30_000 })
  await sketch.getByTitle(/^Rectangle/).click()
  const area = (await sketch.locator('.sketch-canvas').boundingBox())!
  const from = { x: area.x + area.width / 2 - 120, y: area.y + area.height / 2 - 60 }
  const to = { x: area.x + area.width / 2 + 120, y: area.y + area.height / 2 + 60 }
  // The drag in steps a frame apart, as a hand gives them: eight moves
  // sent in one burst reach Excalidraw in the iPhone's WebKit as the
  // first alone, and the rectangle came out a fraction of its size.
  await page.mouse.move(from.x, from.y)
  await page.mouse.down()
  for (let i = 1; i <= 8; i++) {
    await page.mouse.move(from.x + (to.x - from.x) * i / 8, from.y + (to.y - from.y) * i / 8)
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => r(null))))
  }
  await page.mouse.up()
  await shot(page, info, 'n3-sketch-editor')
  await sketch.getByRole('button', { name: 'Done' }).click()
  await expect(sketch).toBeHidden({ timeout: 15_000 })
  await expect(page.locator('.note-sketch img')).toBeVisible()
  await expect.poll(async () => page.locator('.note-sketch img').evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(100)
  await saved(page)
  expect(await fileText(page, '/Notebooks/Medicine/General/Ward round.md')).toMatch(/!\[Sketch\]\(\.\.\/_resources\/[0-9a-f]{8}-sketch\.excalidraw\.png\)/)
  await shot(page, info, 'n4-sketch')

  // A second page links to the first; following the link shows the
  // backlink.
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
  await newPage(page, 'Discharge plan')
  await page.keyboard.type('Follow up after ')
  await page.getByRole('button', { name: 'Link to a page' }).click()
  const link = page.getByRole('dialog', { name: 'Link to a page' })
  await link.getByLabel('Search pages').fill('ward')
  await link.getByRole('button', { name: /Ward round/ }).click()
  await expect(editor(page).getByRole('link', { name: 'Ward round' })).toBeVisible()
  await saved(page)
  // The file holds the link by name (syntax v2), the shortest that is
  // unique in the notebook.
  expect(await fileText(page, '/Notebooks/Medicine/General/Discharge plan.md')).toContain('[[Ward round]]')
  await editor(page).getByRole('link', { name: 'Ward round' }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Ward round')
  const back = page.getByRole('region', { name: 'Linked from' })
  await expect(back.getByRole('link', { name: 'Discharge plan' })).toBeVisible()
  await back.scrollIntoViewIfNeeded()
  await shot(page, info, 'n5-backlinks')

  // A new section, and the page filed there too.
  const n = await nav(page, 'Notebooks')
  await n.getByRole('button', { name: 'Actions for Medicine' }).click()
  await page.getByRole('menuitem', { name: 'New section' }).click()
  const sd = page.getByRole('dialog', { name: 'New section' })
  await sd.getByLabel('Name').fill('Cardiology')
  await sd.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Cardiology' })).toBeVisible()
  await (await nav(page, 'Notebooks')).getByRole('link', { name: 'General' }).click()
  const list = page.getByRole('region', { name: 'Pages' })
  await list.getByRole('button', { name: 'Actions for Ward round' }).click()
  await page.getByRole('menuitem', { name: 'Also file in…' }).click()
  const pick = page.getByRole('dialog', { name: /File “Ward round”/ })
  await pick.getByRole('option', { name: 'Cardiology' }).click()
  await pick.getByRole('button', { name: 'File it' }).click()
  await (await nav(page, 'Notebooks')).getByRole('link', { name: 'Cardiology' }).click()
  // Wait for Cardiology's list before reading it: right after the click
  // the list can still be General's, where Discharge plan's preview
  // ("Follow up after Ward round") matches /Ward round/ too and the
  // locator's strict mode failed at once (main, 2026-12-01). A row's
  // name is its title then its preview, so match the title at the start.
  await expect(page.getByRole('heading', { level: 1, name: 'Cardiology' })).toBeVisible()
  await expect(list.getByRole('link')).toHaveCount(1)
  await expect(list.getByRole('link', { name: /^Ward round/ })).toBeVisible()
  await shot(page, info, 'n6-filed')

  expect(policy).toEqual([])
})

// A notebook shared with someone: the bell's notice opens it in Notes.
// A share is in one's files at once by default (decisions.md,
// 2026-12-04, "Received shares go into one's files at once"), so the
// notice opens the notebook straight away. Someone who adds shares by
// hand (Files settings) is asked to add it to their notes first; once
// added, the same notice opens it straight away too.
test('notes: a shared notebook opens in Notes from its notice', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const owner = unique(info, 'nsa')
  const guest = unique(info, 'nsb')
  const manual = unique(info, 'nsc')
  const g = await makeUser(baseURL!, guest, { displayName: 'Gil Guest' })
  const m = await makeUser(baseURL!, manual, { displayName: 'Mo Manual' })
  await makeUser(baseURL!, owner, { displayName: 'Ola Owner' })
  const c = await api(baseURL!, manual, password)
  await c.call('PUT', '/me/share-settings', { addManually: true })
  await c.dispose()
  const a = await api(baseURL!, owner, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Plans' })
  await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Spring list' })
  await a.call('POST', '/shares', { path: '/Notebooks/Plans', type: 'user', withId: g.id, permissions: 1 })
  await a.call('POST', '/shares', { path: '/Notebooks/Plans', type: 'user', withId: m.id, permissions: 1 })
  await a.dispose()
  const noticeOf = async (user: string) => {
    const b = await api(baseURL!, user, password)
    const n = ((await b.call('GET', '/notifications')).items as { subject: string; link: string }[]).find((x) => x.subject.includes('Plans'))!
    await b.dispose()
    expect(n.link).toMatch(/^\/notes\/shared\/\d+$/)
    return n.link
  }
  const opened = async () => {
    await expect(page).toHaveURL(new RegExp(`/notes/s/${nb.sections[0].id}$`))
    await expect(page.getByRole('link', { name: /Spring list/ })).toBeVisible()
    await expect(page.getByRole('dialog', { name: 'Add to my notes' })).toHaveCount(0)
  }

  // By default: already in the guest's files, so it opens at once.
  const link = await noticeOf(guest)
  await signIn(page, guest, password)
  await signedIn(page)
  await page.goto(link)
  await opened()
  await shot(page, info, 'notes-shared-open')
  await signOut(page)

  // Adding by hand: asked first, then open; the notice then opens it at once.
  const manualLink = await noticeOf(manual)
  await signIn(page, manual, password)
  await signedIn(page)
  await page.goto(manualLink)
  const d = page.getByRole('dialog', { name: 'Add to my notes' })
  await expect(d).toContainText('Plans')
  await shot(page, info, 'notes-shared-add')
  await d.getByRole('button', { name: 'Add to my notes' }).click()
  await opened()
  await page.goto(manualLink)
  await opened()
  expect(policy).toEqual([])
})

// A long page scrolls the document (the frame grows with it, at every
// width) while the header stays at the top: the formatting toolbar sticks
// just below the header, whole and clickable, however far down the page
// is read. It stuck at the very top before, under the header.
test('notes: the formatting toolbar stays below the header on a long page', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const who = unique(info, 'ntb')
  await makeUser(baseURL!, who, { displayName: 'Tia Toolbar' })
  const loaded = loadNotebooks(baseURL!, who, 'long', ['-long', '300'])
  const a = await api(baseURL!, who, password)
  const sec = loaded.notebooks['Long pages'].sections.General
  const { pages } = await a.call('GET', `/notes/sections/${sec}/pages`) as { pages: { id: string; title: string }[] }
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/notes/p/${pages.find((p) => p.title === 'Long 300 blocks')!.id}`)
  await expect(page.getByLabel('Page title')).toHaveValue('Long 300 blocks')
  const bar = page.getByRole('toolbar', { name: 'Formatting' })
  await expect(bar).toBeVisible()
  // Far down the page (the document scrolls; a wheel is not there on
  // Safari's phone engine).
  await page.evaluate(() => scrollBy(0, 4000))
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(3000)
  const at = await page.evaluate(() => {
    const head = document.querySelector('.topbar')!.getBoundingClientRect()
    const tb = document.querySelector('.note-toolbar')!.getBoundingClientRect()
    // What is drawn at the toolbar's middle: the toolbar, not the header.
    const hit = document.elementFromPoint(tb.left + tb.width / 2, tb.top + tb.height / 2)
    return { headBottom: head.bottom, top: tb.top, covered: !hit?.closest('.note-toolbar') }
  })
  expect(at.top, 'the toolbar sticks at the header\'s foot').toBeGreaterThanOrEqual(at.headBottom - 1)
  expect(at.top).toBeLessThan(at.headBottom + 2)
  expect(at.covered, 'something covers the toolbar').toBe(false)
  // On a computer the section's page list and the notebooks stay in view
  // beside the page however far it is read: they stick at the header's
  // foot as the navigation does (the list scrolled away with the page
  // before, leaving an empty column). On a phone the list and the page
  // take turns, so the list is not beside it.
  if (!isPhone(info)) {
    const side = await page.evaluate(() => {
      const head = document.querySelector('.topbar')!.getBoundingClientRect().bottom
      const box = (s: string) => {
        const r = document.querySelector(s)!.getBoundingClientRect()
        // Seen: on screen below the header, and what is drawn at its
        // middle is itself.
        const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
        return { top: r.top, seen: r.top >= head - 1 && r.bottom <= innerHeight + 1 && !!hit?.closest(s) }
      }
      return { head, list: box('.notes-list'), row: box('.notes-pages li.active'), nav: box('.app-navigation') }
    })
    expect(side.list.top, 'the page list sticks at the header\'s foot').toBeGreaterThanOrEqual(side.head - 1)
    expect(side.list.top).toBeLessThan(side.head + 2)
    expect(side.row.seen, 'the open page\'s row in the list is in view').toBe(true)
    expect(side.nav.seen, 'the notebooks are in view').toBe(true)
  }
  // The screen as the person sees it, scrolled (a full-page picture of
  // the long page is not what this shows); then the toolbar takes a press.
  await page.screenshot({ path: `screenshots/${info.project.name}/notes-long-toolbar.png` })
  await bar.getByRole('button', { name: 'Bold' }).click()
  expect(policy).toEqual([])
})

// Two loads of the open page overlap when another page is clicked while
// the open one is being loaded again (co-editing asks for a reload when
// the server has folded its updates into a newer state, collab.ts; a long
// page's answer takes a while): the page clicked last stays, whichever
// answer lands last. Before the fix the earlier page's late answer put it
// back on screen under the later page's address, where typing edits it
// (notes-speed's 5,000-block page in WebKit, 2026-12-05).
test('notes: a page clicked while the open one reloads stays open', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = unique(info, 'nlt')
  await makeUser(baseURL!, who, { displayName: 'Lou Late' })
  const a = await api(baseURL!, who, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Rounds' })
  const sec = nb.sections[0].id as number
  const slow = await a.call('POST', `/notes/sections/${sec}/pages`, { title: 'Slow page' })
  const next = await a.call('POST', `/notes/sections/${sec}/pages`, { title: 'Quick page' })
  await a.dispose()

  // The slow page's first load passes; co-editing's first catch-up is
  // answered 409 (as when the state was folded meanwhile), so the page
  // is loaded again, and that second load is held back until the quick
  // page is open.
  let release = () => {}
  const held = new Promise<void>((ok) => { release = ok })
  let loads = 0
  await page.route(`**/api/v1/notes/pages/${slow.id}`, async (r) => {
    if (r.request().method() !== 'GET' || ++loads === 1) return r.continue()
    await held
    await r.continue().catch(() => {})
  })
  await page.route(new RegExp(`/api/v1/notes/pages/${slow.id}/updates\\?after=`), (r) => r.fulfill({
    status: 409, contentType: 'application/problem+json', body: JSON.stringify({ status: 409, title: 'Conflict' }),
  }), { times: 1 })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/notes/p/${slow.id}`)
  await expect(page.getByLabel('Page title')).toHaveValue('Slow page')
  await expect.poll(() => loads).toBe(2)
  // On a phone the list and the page take turns: back to the list.
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('link', { name: /Quick page/ }).click()
  await expect(page).toHaveURL(new RegExp(`/notes/p/${next.id}$`))
  await expect(page.getByLabel('Page title')).toHaveValue('Quick page')
  const landed = page.waitForResponse((r) => r.url().endsWith(`/api/v1/notes/pages/${slow.id}`) && r.request().method() === 'GET')
  release()
  // The slow answer has landed and, two frames on, changed nothing.
  await landed
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
  await expect(page.getByLabel('Page title')).toHaveValue('Quick page')
  await expect(page).toHaveURL(new RegExp(`/notes/p/${next.id}$`))
  await shot(page, info, 'notes-late-load')
  expect(policy).toEqual([])
})

test('notes: co-editing, sharing, search, widget, create row', async ({ browser, page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const owner = unique(info, 'na')
  const guest = unique(info, 'nb')
  const u2 = await makeUser(baseURL!, guest, { displayName: 'Bea Beside' })
  await makeUser(baseURL!, owner, { displayName: 'Ann Author' })
  const a = await api(baseURL!, owner, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Team' })
  const p = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Minutes' })
  const sh = await a.call('POST', '/shares', { path: '/Notebooks/Team', type: 'user', withId: u2.id, permissions: 31 })
  await placeShare(baseURL!, guest, sh.id)
  await a.dispose()

  await signIn(page, owner, password)
  await signedIn(page)
  // The dashboard's widget, then a new page at Notes' own address.
  await expect(page.getByRole('link', { name: /Minutes/ }).first()).toBeVisible()
  await page.goto('/notes/new')
  await expect(page.getByLabel('Page title')).toHaveValue('Untitled page')
  await page.goto(`/notes/p/${p.id}`)
  await expect(editor(page)).toBeVisible()

  const other = await browser.newContext({ viewport: page.viewportSize()!, isMobile: isPhone(info), hasTouch: isPhone(info) })
  const bp = await other.newPage()
  const policyB = watchPolicy(bp)
  await signIn(bp, guest, password)
  await signedIn(bp)
  await bp.goto(`/notes/p/${p.id}`)
  await expect(editor(bp)).toBeVisible()
  // Each sees the other there.
  await expect(page.locator('.note-viewers [title="Bea Beside"]')).toBeVisible()
  await expect(bp.locator('.note-viewers [title="Ann Author"]')).toBeVisible()

  await editor(page).click()
  await page.keyboard.type('Agreed: weekly ward meeting.')
  await expect(editor(bp)).toContainText('Agreed: weekly ward meeting.', { timeout: 10_000 })
  await editor(bp).click()
  await bp.keyboard.press('Control+End')
  await bp.keyboard.press('Enter')
  await bp.keyboard.type('Bea will book the room.')
  await expect(editor(page)).toContainText('Bea will book the room.', { timeout: 10_000 })
  await saved(page)
  await saved(bp)
  await shot(bp, info, 'n7-coediting')
  await expect.poll(async () => fileText(page, '/Notebooks/Team/General/Minutes.md'), { timeout: 10_000 }).toContain('Bea will book the room.')
  const md = await fileText(page, '/Notebooks/Team/General/Minutes.md')
  expect(md).toContain('Agreed: weekly ward meeting.')
  expect(md.match(/Agreed/g)?.length).toBe(1)

  // The shared notebook in Bea's list, marked with its owner.
  await bp.goto('/notes')
  await expect((await nav(bp, 'Notebooks')).getByText('Team')).toBeVisible()

  // Search from the header.
  await page.goto('/notes')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('weekly ward')
  const hit = page.getByRole('listbox', { name: 'Search results' }).getByRole('option', { name: /^Minutes(?!\.md)/ })
  await expect(hit).toBeVisible({ timeout: 10_000 })
  await shot(page, info, 'n8-search')
  await hit.click()
  await expect(page.getByLabel('Page title')).toHaveValue('Minutes')

  await other.close()
  expect(policy).toEqual([])
  expect(policyB).toEqual([])
})

test('notes: web clipper and imports', async ({ page, context, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nc')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/notes/notebooks', { name: 'Web' })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)

  // Settings, Notes: the clipper's bookmark.
  await page.goto('/settings/notes')
  const mark = page.getByRole('link', { name: 'Clip to Hearth' })
  await expect(mark).toHaveAttribute('href', /^javascript:/)
  await shot(page, info, 'n9-settings')
  const code = decodeURIComponent((await mark.getAttribute('href'))!.slice('javascript:'.length))

  // The bookmarklet on another page: a selection is clipped.
  const space = await context.newPage()
  await space.setContent('<html><head><title>Bread recipe</title></head><body><article><h1>Bread</h1><p id="p">Knead <b>well</b> for ten minutes.</p><p>Not this.</p></article></body></html>')
  await space.evaluate(() => {
    const r = document.createRange()
    r.selectNodeContents(document.getElementById('p')!)
    getSelection()!.addRange(r)
  })
  const clipPolicy = await watchPopupPolicy(context)
  const popup = context.waitForEvent('page')
  await space.evaluate(code)
  const clip = await popup
  await expect(clip.getByRole('heading', { name: 'Clip to Notes' })).toBeVisible()
  await expect(clip.getByLabel('Title')).toHaveValue('Bread recipe')
  await shot(clip, info, 'n10-clip')
  await clip.getByRole('button', { name: 'Save to Notes' }).click()
  await expect(clip.getByLabel('Page title')).toHaveValue('Bread recipe')
  await expect(editor(clip)).toContainText('Knead well for ten minutes.')
  await expect(editor(clip)).not.toContainText('Not this.')
  await clip.close()
  await space.close()

  // Imports: a Joplin export and an Evernote one.
  await page.goto('/notes')
  const n = await nav(page, 'Notebooks')
  await n.getByRole('button', { name: 'Import notes' }).click()
  const d = page.getByRole('dialog', { name: 'Import notes' })
  // The kinds by what they are: Markdown in a zip, or a notes folder in Files.
  await expect(d.getByLabel('From').locator('option')).toContainText(['Markdown notes (.zip)', 'Notes folder in Files'])
  await d.getByLabel('From').selectOption('joplin')
  await d.getByLabel('Export file').setInputFiles(sample('joplin.jex'))
  await shot(page, info, 'n11-import')
  await d.getByRole('button', { name: 'Import' }).click()
  await expect(d.getByRole('status')).toHaveText('Imported 3 pages in 2 sections')
  await d.getByRole('button', { name: 'Done' }).click()
  const books = await nav(page, 'Notebooks')
  await expect(books.getByText('Recipes')).toBeVisible()
  await books.getByRole('link', { name: 'Cardiology' }).click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('link', { name: /Murmurs/ }).click()
  await expect(editor(page)).toContainText('Systolic murmurs first')

  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Import notes' }).click()
  await d.getByLabel('From').selectOption('evernote')
  await d.getByLabel('Export file').setInputFiles(sample('evernote-export.enex'))
  await d.getByLabel('Notebook name').fill('Evernote')
  await d.getByRole('button', { name: 'Import' }).click()
  await expect(d.getByRole('status')).toHaveText('Imported 1 page in 1 section')
  await d.getByRole('button', { name: 'Done' }).click()
  await (await nav(page, 'Notebooks')).getByText('Evernote').click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('link', { name: /Sample note/ }).click()
  await expect(page.locator('.note-image img')).toBeVisible()
  await shot(page, info, 'n12-imported')

  expect(policy).toEqual([])
  expect(clipPolicy).toEqual([])
})
