// Office end to end, against the real engine (scripts/office-engines.sh:
// Hearth Office from the pinned image): a new document from Files' New
// menu, edited and saved (a version kept), two accounts co-editing, a
// read-only share, public links read only and editable, and the settings
// screens (office-versions.spec: a document's details). Skipped without the engine (E2E_OFFICE_URL).
import { expect, test, type Frame, type Page } from '@playwright/test'
import { adminPassword, makeUser, openNew, password, shot, signIn, signedIn, unique, placeShare, watchPolicy } from './helpers'
import { canvasHash, dismiss, docText, editor, loaded, session, setOffice, type, until } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
// The engines take seconds to draw a document, more with two editors.
test.setTimeout(180_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations on Hearth\'s pages').toEqual([]))

test('a new document from the New menu, edited and saved, keeps a version', async ({ page, baseURL }, info) => {
  const who = unique(info, 'ofn')
  await makeUser(baseURL!, who, { displayName: 'Olive Office' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await expect(page.getByRole('menuitem', { name: 'New document' })).toBeVisible()
  await shot(page, info, 'office-01-new-menu')
  await page.getByRole('menuitem', { name: 'New document' }).click()
  const dlg = page.getByRole('dialog', { name: 'New document' })
  await dlg.getByLabel('Name').fill('Minutes')
  await expect(dlg.getByText('Minutes.docx')).toBeVisible()
  await shot(page, info, 'office-02-new-dialog')
  const t0 = Date.now()
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page).toHaveURL(/\/office\/\d+$/)
  const editorMs = await loaded(page)
  const openMs = Date.now() - t0
  info.annotations.push({ type: 'speed', description: `new document: created and drawn in ${openMs} ms (editor ${editorMs} ms)` })
  console.log(`[${info.project.name}] new document drawn ${openMs} ms after Create (editor ${editorMs} ms)`)
  await expect(page.locator('.office-name')).toHaveText('Minutes.docx')
  const ed = await editor(page)
  await dismiss(page)
  await shot(page, info, 'office-03-editor')
  // The assistant is off by default: the editor shows no Assistant tab.
  if (info.project.name === 'desktop') await expect(ed.locator('.ribtab', { hasText: 'Assistant' })).toHaveCount(0)

  const api = await session(baseURL!, who)
  if (info.project.name === 'desktop') {
    await type(page, 'Hearth Office saves this line')
    await page.keyboard.press('Control+s')
    // Every Save reaches Hearth (forcesave): the text is in the file and
    // what it replaced is a version.
    expect(await until(async () => docText(await api.bytes('/Minutes.docx')).includes('Hearth Office saves this line'))).toBe(true)
    const v = await api.json('GET', '/files/versions?path=' + encodeURIComponent('/Minutes.docx'))
    expect(v.versions.length).toBeGreaterThan(0)
    await shot(page, info, 'office-04-saved')
    // The versions panel opens beside the editor.
    await page.getByRole('button', { name: 'Versions' }).click()
    await expect(page.getByRole('complementary', { name: 'Details' })).toBeVisible()
    await shot(page, info, 'office-05-versions')
  }
  // Back to the folder, where the document is listed.
  await page.getByRole('button', { name: 'Back to files' }).click()
  await expect(page.getByText('Minutes.docx').first()).toBeVisible()
  await api.ctx.dispose()
})

test('Files\' New menu makes a spreadsheet; an existing presentation opens from Files', async ({ page, baseURL }, info) => {
  const who = unique(info, 'ofc')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.json('POST', '/office/new', { folder: '/', kind: 'presentation', name: 'Talk' })
  await signIn(page, who, password)
  await signedIn(page)
  const made = await openNew(page)
  await expect(made.getByRole('menuitem', { name: 'New spreadsheet' })).toBeVisible()
  await shot(page, info, 'office-06-new-menu')
  await made.getByRole('menuitem', { name: 'New spreadsheet' }).click()
  const dlg = page.getByRole('dialog', { name: 'New spreadsheet' })
  await dlg.getByLabel('Name').fill('Budget')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await loaded(page)
  await editor(page)
  await dismiss(page)
  await shot(page, info, 'office-07-spreadsheet')
  await page.getByRole('button', { name: 'Back to files' }).click()
  const t0 = Date.now()
  await page.getByRole('link', { name: 'Talk.pptx' }).first().click()
  const editorMs = await loaded(page)
  console.log(`[${info.project.name}] existing presentation drawn ${Date.now() - t0} ms after the click (editor ${editorMs} ms)`)
  await editor(page)
  await dismiss(page)
  await shot(page, info, 'office-08-presentation')
  await api.ctx.dispose()
})

test('two accounts co-edit one document', async ({ browser, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'co-editing is checked once, at desktop width')
  const a = unique(info, 'ofa'), b = unique(info, 'ofb')
  await makeUser(baseURL!, a, { displayName: 'Ann Author' })
  const bu = await makeUser(baseURL!, b, { displayName: 'Bea Bridge' })
  const api = await session(baseURL!, a)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Together' })
  const sh = await api.json('POST', '/shares', { path: '/Together.docx', type: 'user', withId: bu.id, permissions: 3 })
  await placeShare(baseURL!, b, sh.id)
  const people: { page: Page; frame: Frame; name: string }[] = []
  for (const [who, name] of [[a, 'Ann'], [b, 'Bea']]) {
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
    const page = await ctx.newPage()
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/office/' + doc.id)
    await loaded(page)
    people.push({ page, frame: await editor(page), name })
  }
  await people[0].page.waitForTimeout(3000)
  for (const p of people) await dismiss(p.page)
  const typeAndSee = async (w: typeof people[0], r: typeof people[0], text: string) => {
    const before = await canvasHash(r.frame)
    await type(w.page, text)
    return until(async () => (await canvasHash(r.frame)) !== before, 20_000)
  }
  expect(await typeAndSee(people[0], people[1], 'ANNWASHERE'), "Bea sees Ann's typing").toBe(true)
  await people[0].page.waitForTimeout(1500)
  expect(await typeAndSee(people[1], people[0], 'BEAWASHERE'), "Ann sees Bea's typing").toBe(true)
  await people[1].page.waitForTimeout(1500)
  await shot(people[0].page, info, 'office-09-coedit-ann')
  await shot(people[1].page, info, 'office-10-coedit-bea')
  for (const p of people) await p.page.keyboard.press('Control+s')
  expect(await until(async () => {
    const t = docText(await api.bytes('/Together.docx'))
    return t.includes('ANNWASHERE') && t.includes('BEAWASHERE')
  })).toBe(true)
  for (const p of people) await p.page.context().close()
  await api.ctx.dispose()
})

test('a read-only share opens read only', async ({ page, baseURL }, info) => {
  const a = unique(info, 'ofr'), b = unique(info, 'ofs')
  await makeUser(baseURL!, a)
  const bu = await makeUser(baseURL!, b)
  const api = await session(baseURL!, a)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Policy' })
  const sh = await api.json('POST', '/shares', { path: '/Policy.docx', type: 'user', withId: bu.id, permissions: 1 })
  await placeShare(baseURL!, b, sh.id)
  await signIn(page, b, password)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await expect(page.locator('.office-badge')).toHaveText('Read only')
  await expect(page.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await editor(page)
  await dismiss(page)
  await shot(page, info, 'office-11-read-only-share')
  await api.ctx.dispose()
})

test('public links open read only or editable as the link allows', async ({ page, baseURL }, info) => {
  const a = unique(info, 'ofl')
  await makeUser(baseURL!, a)
  const api = await session(baseURL!, a)
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Flyer' })
  const ro = await api.json('POST', '/shares', { path: '/Flyer.docx', type: 'link', permissions: 1 })
  const rw = await api.json('POST', '/shares', { path: '/Flyer.docx', type: 'link', permissions: 3 })
  await page.goto('/s/' + ro.token)
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  await loaded(page)
  await expect(page.locator('.office-badge')).toHaveText('Read only')
  await editor(page)
  await dismiss(page)
  await shot(page, info, 'office-12-link-read-only')

  await page.goto('/s/' + rw.token)
  await page.getByRole('button', { name: 'Open to edit' }).click()
  await page.getByLabel('Your name').fill('Visiting Vera')
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  await loaded(page)
  await expect(page.locator('.office-badge')).toHaveCount(0)
  await editor(page)
  await dismiss(page)
  if (info.project.name === 'desktop') {
    await type(page, 'Edited through a link')
    await page.keyboard.press('Control+s')
    expect(await until(async () => docText(await api.bytes('/Flyer.docx')).includes('Edited through a link'))).toBe(true)
  }
  await shot(page, info, 'office-13-link-editable')
  await api.ctx.dispose()
})

test('the assistant answers through Hearth and LiteLLM', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the assistant is checked once, at desktop width')
  test.skip(!process.env.E2E_LITELLM_KEY_FILE || !process.env.E2E_OFFICE_ENGINE_KEY, 'needs LiteLLM and the engine key')
  const admin = await session(baseURL!, 'admin', adminPassword())
  const view = await admin.json('GET', '/admin/office')
  const who = unique(info, 'ofi')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    await setOffice(admin, { ...view.settings, ai: { enabled: true, model: 'ds-deepseek-v4.1-flash' } })
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Notes' })
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/office/' + doc.id)
    await loaded(page)
    const ed = await editor(page)
    await dismiss(page)
    await type(page, 'The ward audit found hand hygiene at 62 percent; the target is 90 percent by week six.')
    await ed.locator('.ribtab', { hasText: 'Assistant' }).first().click()
    await ed.locator('.toolbar button.btn-toolbar:visible', { hasText: /Summari[sz]e/ }).first().click()
    let panel: Frame | undefined
    for (let i = 0; i < 60 && !panel; i++) {
      await page.waitForTimeout(250)
      panel = page.frames().find((f) => f.url().includes('/hearth-ai/panel.html'))
    }
    expect(panel, 'the assistant panel opens').toBeTruthy()
    const t0 = Date.now()
    await panel!.locator('#go').click()
    await panel!.locator('#uses:not([hidden]), #problem:not([hidden])').first().waitFor({ timeout: 120_000 })
    expect(await panel!.locator('#problem').isVisible(), 'no problem reported').toBe(false)
    const answer = (await panel!.locator('#answer').innerText()).trim()
    console.log(`[assistant] summary of ${answer.length} characters after ${Date.now() - t0} ms`)
    expect(answer).toMatch(/hygiene|audit|62|90/i)
    await shot(page, info, 'office-17-assistant')
  } finally {
    await setOffice(admin, view.settings)
    await admin.ctx.dispose()
    await api.ctx.dispose()
  }
})

test('the Office settings screens', async ({ page, baseURL }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/office')
  await expect(page.locator('.office-status')).toContainText('Connected · requests signed')
  await expect(page.getByRole('checkbox', { name: 'Office', exact: true })).toBeChecked()
  await expect(page.getByText('Collabora')).toHaveCount(0)
  await expect(page.getByRole('checkbox', { name: 'Prepare the editor in the background' })).toBeChecked()
  await shot(page, info, 'office-15-admin')
  await page.goto('/settings/office')
  await expect(page.locator('.office-settings select').first()).toHaveValue('tabbed')
  await expect(page.getByLabel('Zotero API key')).toBeVisible()
  await shot(page, info, 'office-16-personal')
  void baseURL
})

test('Files prepares the editor when affordable, and the document opens either way', async ({ page, baseURL, browserName, isMobile }, info) => {
  const who = unique(info, 'ofp')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Primed' })
  await signIn(page, who, password)
  await signedIn(page)
  // On iPhone, Safari gives no connection information. A background
  // download could spend mobile data. Observe the listing's idle check
  // before opening the file, so a quick click cannot hide a request.
  const unknownCost = isMobile && browserName === 'webkit'
  const background: string[] = []
  if (unknownCost) {
    await page.addInitScript(() => {
      if (window !== window.top || location.pathname !== '/files') return
      Object.defineProperty(navigator, 'connection', {
        get() { performance.mark('office-cost-checked'); return undefined },
      })
    })
    page.on('request', (r) => {
      const path = new URL(r.url()).pathname
      if (/\/(?:hearth-(?:prime|standby)\.html|office\/standby)$/.test(path)) background.push(path)
    })
  }
  const t0 = Date.now()
  await page.goto('/files')
  if (unknownCost) {
    await page.waitForFunction(() => performance.getEntriesByName('office-cost-checked').length > 0)
  } else {
    // The engine reports how many assets it cached. See docs/bench/office-speed
    // for the number of files served over the network on the following open.
    await page.waitForFunction(() => performance.getEntriesByName('hearth-office-primed').length > 0, null, { timeout: 120_000 })
    const detail = await page.evaluate(() => (performance.getEntriesByName('hearth-office-primed')[0] as PerformanceMark).detail)
    console.log(`[${info.project.name}] editor prepared ${Date.now() - t0} ms after Files was opened: ${JSON.stringify(detail)}`)
    expect(detail.failed).toBe(0)
    expect(detail.cached).toBeGreaterThan(30)
  }
  await expect(page.locator('iframe[src*="hearth-prime.html"]')).toHaveCount(0)
  await page.getByRole('link', { name: 'Primed.docx' }).first().click()
  await loaded(page)
  await editor(page)
  if (unknownCost) expect(background).toEqual([])
  await shot(page, info, unknownCost ? 'office-unprimed-open' : 'office-primed-open')
  await api.ctx.dispose()
})

// An editor kept ready (screens/office/standby.ts, the engine's
// hearth-standby.html): Files keeps one for the type listed most, the
// document opens in it, it is placed over the stage, the typing is saved,
// and back in Files a new one is kept ready for the next open. The open
// asks Hearth for the engine's page at the click (internal/office page.go)
// and the browser posts nothing to the engine itself. Computers only: a
// phone keeps none.
test('Files keeps an editor ready, and a document opens and saves in it', async ({ page, baseURL }, info) => {
  test.skip(/phone|iphone/.test(info.project.name), 'phones keep no editor ready')
  const who = unique(info, 'ofs')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Ready' })
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Next' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.waitForFunction(() => performance.getEntriesByName('hearth-office-standby').length > 0, null, { timeout: 120_000 })
  await expect(page.locator('iframe[src*="hearth-standby.html"]')).toHaveCount(1)
  await shot(page, info, 'office-standby-files')
  const opens: string[] = [], enginePosts: string[] = []
  page.on('request', (q) => {
    if (q.url().includes('/api/v1/office/open')) opens.push(q.postData() ?? '')
    if (q.method() === 'POST' && q.url().includes('/hosting/wopi/')) enginePosts.push(q.url())
  })
  const t0 = Date.now()
  await page.getByRole('link', { name: 'Ready.docx' }).first().click()
  const editorMs = await loaded(page)
  expect(opens.map((b) => JSON.parse(b).page)).toEqual([true])
  expect(enginePosts).toEqual([])
  console.log(`[${info.project.name}] kept-ready open drawn ${Date.now() - t0} ms after the click (editor ${editorMs} ms)`)
  await expect(page.locator('.office-stage[data-standby]')).toHaveCount(1)
  // The frame kept ready is over the stage, exactly.
  const stage = (await page.locator('.office-stage').boundingBox())!
  const frame = (await page.locator('iframe[src*="hearth-standby.html"]').boundingBox())!
  for (const k of ['x', 'y', 'width', 'height'] as const) expect(Math.abs(stage[k] - frame[k])).toBeLessThan(1.5)
  await editor(page)
  await dismiss(page)
  await shot(page, info, 'office-standby-open')
  await type(page, 'Kept ready and saved')
  await page.keyboard.press('Control+s')
  expect(await until(async () => docText(await api.bytes('/Ready.docx')).includes('Kept ready and saved'))).toBe(true)
  // Type after that confirmed save and leave immediately. The standby
  // frame must also drain the last change, without another Save click.
  // type() starts a new paragraph at the beginning of the file.
  // Word can capitalise the first word automatically.
  await type(page, 'Before leaving')
  // Back in Files: the used frame is gone and a new one is kept ready.
  await page.getByRole('button', { name: 'Back to files' }).click()
  await expect(page.locator('.office-stage')).toHaveCount(0, { timeout: 20_000 })
  expect(await until(async () => {
    const saved = docText(await api.bytes('/Ready.docx'))
    return saved.includes('Kept ready and saved') && saved.split('Before leaving').length === 2
  }, 90_000)).toBe(true)
  await page.waitForFunction(() => performance.getEntriesByName('hearth-office-standby').length > 1, null, { timeout: 120_000 })
  await expect(page.locator('iframe[src*="hearth-standby.html"]')).toHaveCount(1)
  await page.getByRole('link', { name: 'Next.docx' }).first().click()
  await loaded(page)
  await expect(page.locator('.office-stage[data-standby]')).toHaveCount(1)
  await editor(page)
  await api.ctx.dispose()
})
