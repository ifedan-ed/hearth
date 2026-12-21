// A space's document library in the browser: upload, folders, a column and
// its values, a view, check-out seen by another member, check-in, versions,
// content approval hiding a member's file from a reader until the owner
// approves it, and a hold refusing deletion.
import { readFile } from 'node:fs/promises'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { makePdf } from './pdfgen'
import { api, makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

// A canvas exists before PDF.js paints it. These fixtures contain dark
// text on white paper. Inspect a small copy in the test browser so an
// empty canvas or a loading screen cannot count as a readable document.
async function expectPrintedPage(canvas: Locator, move = true) {
  if (move) await canvas.scrollIntoViewIfNeeded()
  await expect(canvas).toBeInViewport()
  await expect(canvas).toBeVisible()
  await expect.poll(() => canvas.evaluate((el) => {
    if (!(el instanceof HTMLCanvasElement) || el.width === 0 || el.height === 0) return false
    const sample = document.createElement('canvas')
    sample.width = 320
    sample.height = 400
    try {
      const ctx = sample.getContext('2d')!
      ctx.drawImage(el, 0, 0, sample.width, sample.height)
      const d = ctx.getImageData(0, 0, sample.width, sample.height).data
      let paper = 0, ink = 0
      for (let i = 0; i < d.length; i += 4) {
        if (d[i + 3] < 220) continue
        if (d[i] > 235 && d[i + 1] > 235 && d[i + 2] > 235) paper++
        if (d[i] < 180 && d[i + 1] < 180 && d[i + 2] < 180) ink++
        if (paper > 1000 && ink > 6) return true
      }
      return false
    } finally {
      sample.width = sample.height = 0
    }
  }), { message: 'the fixture has visible text and paper' }).toBe(true)
}

async function open(page: Page, url: string) {
  await page.goto(url)
  await expect(page.getByRole('grid', { name: 'Files' }).or(page.getByText('No files'))).toBeVisible()
}

// Properties, versions and approvals belong to the document we just read.
async function openTextDetails(page: Page, name: string) {
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name, exact: true }).click()
  const preview = page.getByRole('dialog', { name, exact: true })
  await expect(preview.getByRole('region', { name: 'Document text' })).toBeVisible()
  await preview.getByRole('button', { name: 'Details' }).click()
  await expect(preview).toBeHidden()
}

test('Rename or move selects the name inside the folder and keeps the extension', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'stem')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Names ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  const base = `/spaces/${space.id}/libraries/${lib}`
  await o.call('POST', base + '/folders', { path: '/Plans.2027' })
  await o.call('PUT', base + '/content?path=' + encodeURIComponent('/Plans.2027/Q1.release.txt'), Buffer.from('Budget'))
  await o.dispose()
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, `/spaces/${space.slug}/libraries/${lib}?path=%2FPlans.2027`)
  await openTextDetails(page, 'Q1.release.txt')
  await page.getByRole('button', { name: 'Rename or move' }).click()
  const move = page.getByRole('dialog', { name: 'Rename or move' })
  const path = move.getByLabel('New path')
  await expect(path).toBeFocused()
  await expect(path).toHaveValue('/Plans.2027/Q1.release.txt')
  await page.keyboard.type('Winter')
  await expect(path).toHaveValue('/Plans.2027/Winter.txt')
  await move.getByRole('button', { name: 'Move', exact: true }).click()
  await openTextDetails(page, 'Winter.txt')
})

test('a library PDF opens in place and keeps Details and Download separate', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'view')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Read ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  await o.dispose()
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, `/spaces/${space.slug}/libraries/${lib}`)
  const name = 'R&D + 50%.PDF'
  const buffer = makePdf(['First', 'Second'].map((line) => ({ w: 360, h: 420, lines: [line] })))
  await page.getByLabel('Files to upload').setInputFiles({ name, mimeType: 'application/pdf', buffer })
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name }).click()
  const dialog = page.getByRole('dialog', { name })
  const second = dialog.locator('canvas[data-page="2"]')
  const number = dialog.getByRole('textbox', { name: 'Page number' })
  await expect(number).toHaveValue('1')
  await expectPrintedPage(dialog.locator('canvas[data-page="1"]'))
  await dialog.getByRole('button', { name: 'Next page' }).click()
  await expect(number).toHaveValue('2')
  await expectPrintedPage(second, false)
  await expect.poll(() => second.evaluate((el) => el.getBoundingClientRect().top - el.parentElement!.getBoundingClientRect().top)).toBeGreaterThan(-2)
  await shotThemes(page, info, 'spaces-library-pdf-page-two')
  const zoom = dialog.getByRole('combobox', { name: 'Page zoom' })
  const width = () => second.evaluate((el) => el.getBoundingClientRect().width)
  const before = await width()
  const viewport = page.viewportSize()!
  expect(before).toBeGreaterThan(Math.min(900, viewport.width - 100))
  await zoom.selectOption({ label: '200%' })
  await expect.poll(width).toBeGreaterThan(before * 1.95)
  await expectPrintedPage(second)
  await expect.poll(() => dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThan(2)
  await zoom.selectOption({ label: 'Fit width' })
  await expect.poll(width).toBeCloseTo(before, 0)
  await expectPrintedPage(second)
  await number.fill('1')
  await number.press('Enter')
  await expect(number).toHaveValue('1')
  await expect(dialog.getByRole('button', { name: 'Previous page' })).toBeDisabled()
  await expect.poll(() => second.evaluate((el) => el.parentElement!.scrollTop)).toBe(0)
  await expect(dialog.getByRole('link', { name: 'Download' })).toHaveAttribute('href', /download=1/)
  await dialog.getByRole('button', { name: 'Details' }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('button', { name: 'Check out', exact: true })).toBeVisible()
})

test('a library link waits for its folder and a stale selection cannot open a replacement', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'link')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Read ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  const base = `/spaces/${space.id}/libraries/${lib}`
  const url = `/spaces/${space.slug}/libraries/${lib}`
  const put = (path: string, lines: string[]) => o.call('PUT', base + '/content?path=' + encodeURIComponent(path),
    makePdf(lines.map((line) => ({ w: 360, h: 420, lines: [line] }))))
  await put('/Review.pdf', ['Root'])
  await o.call('POST', base + '/folders', { path: '/Reports' })
  const path = '/Reports/Review.pdf'
  const selected = await put(path, ['Reports', 'Second'])
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, url)
  const reads: URL[] = []
  page.on('request', (r) => {
    const u = new URL(r.url())
    if (u.pathname === '/api/v1' + base + '/content') reads.push(u)
  })

  // Follow an older path-only link while the same library is mounted.
  // Hold the listing back so the same name in the root cannot win.
  const folder = (u: URL) => u.pathname === '/api/v1' + base && u.searchParams.get('path') === '/Reports'
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  await page.route(folder, async (r) => { await gate; await r.continue() }, { times: 1 })
  const pending = page.waitForRequest((r) => folder(new URL(r.url())))
  const link = url + '?path=%2FReports&file=Review.pdf'
  const dialog = page.getByRole('dialog', { name: 'Review.pdf' })
  try {
    await page.evaluate((p) => { history.pushState(null, '', p); dispatchEvent(new PopStateEvent('popstate')) }, link)
    await pending
    await expect(page.getByRole('grid', { name: 'Files' })).toHaveCount(0)
    await expect(dialog).toBeHidden()
  } finally {
    release()
  }
  await expect(dialog.locator('canvas[data-page="2"]')).toBeAttached()
  expect(reads.length).toBeGreaterThan(0)
  for (const u of reads) {
    expect(u.searchParams.get('path')).toBe(path)
    expect(u.searchParams.get('expectedFileId')).toBe(String(selected.id))
  }
  const download = new URL((await dialog.getByRole('link', { name: 'Download' }).getAttribute('href'))!, page.url())
  expect(download.searchParams.get('path')).toBe(path)
  expect(download.searchParams.get('expectedFileId')).toBe(String(selected.id))
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(page).toHaveURL(url + '?path=%2FReports')

  // Replace the file outside the tab, then follow its old row.
  await o.call('POST', base + '/move', { from: path, to: '/Reports/Original.pdf' })
  const replacement = await put(path, ['Replacement'])
  expect(replacement.id).not.toBe(selected.id)
  await o.dispose()
  const response = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1' + base + '/content')
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name: 'Review.pdf' }).click()
  expect((await response).status()).toBe(404)
  await expect(dialog.getByRole('status')).toHaveText('Cannot show this PDF')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()

  // A fresh listing must also reject the old id in a shared link.
  const count = reads.length
  await page.goto(link + '&expectedFileId=' + selected.id)
  await expect(page.getByText('Document unavailable', { exact: true })).toBeVisible()
  await expect(dialog).toBeHidden()
  expect(reads).toHaveLength(count)
  await expect(page).toHaveURL(url + '?path=%2FReports')
})

test('a PDF under review cannot switch revisions while the folder refreshes', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'review')
  const member = unique(info, 'writer')
  await makeUser(baseURL!, owner)
  const writer = await makeUser(baseURL!, member)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Review ') })
  await o.call('PUT', `/teams/${team.team.id}/members/${writer.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = await o.call('POST', `/spaces/${space.id}/libraries`, { title: 'Review', contentApproval: true })
  await o.dispose()
  const base = `/spaces/${space.id}/libraries/${lib.id}`
  const apiPath = '/api/v1' + base
  const m = await api(baseURL!, member, password)
  const write = (lines: string[]) => m.call('PUT', base + '/content?path=/review.pdf',
    makePdf(lines.map((line) => ({ w: 360, h: 420, lines: [line] }))))
  const first = await write(['One', 'Two'])
  expect(first.reviewEtag).toBeTruthy()
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, `/spaces/${space.slug}/libraries/${lib.id}`)
  const row = page.getByRole('grid', { name: 'Files' }).getByRole('button', { name: 'review.pdf' })
  const dialog = page.getByRole('dialog', { name: 'review.pdf' })
  const read = () => page.waitForResponse((r) => r.request().method() === 'GET' && new URL(r.url()).pathname === apiPath + '/content')

  // Uploading another file starts a folder refresh. Let it reach the
  // server only once the reviewer is looking at the old two-page PDF.
  const folder = (u: URL) => u.pathname === apiPath && u.searchParams.get('path') === '/'
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  await page.route(folder, async (r) => { await gate; await r.continue() }, { times: 1 })
  let nextTag = ''
  try {
    const pending = page.waitForRequest((r) => folder(new URL(r.url())))
    await page.getByLabel('Files to upload').setInputFiles('e2e/fixtures/notes.txt')
    await pending
    const opened = read()
    await row.click()
    expect(new URL((await opened).url()).searchParams.get('expectedEtag')).toBe(first.reviewEtag)
    await expect(dialog.locator('canvas[data-page="2"]')).toBeAttached()
    const url = new URL((await dialog.getByRole('link', { name: 'Download' }).getAttribute('href'))!, page.url())
    expect(url.searchParams.get('expectedFileId')).toBe(String(first.id))
    expect(url.searchParams.get('expectedEtag')).toBe(first.reviewEtag)
    const next = await write(['Replacement'])
    expect(next.id).toBe(first.id)
    expect(next.reviewEtag).toBeTruthy()
    expect(next.reviewEtag).not.toBe(first.reviewEtag)
    nextTag = next.reviewEtag
    expect((await page.request.get(url.href)).status()).toBe(404)
  } finally {
    release()
    await m.dispose()
  }
  await expect(dialog).toBeHidden()
  await expect(page.getByText('The document changed. Open it again to review the new version.')).toBeVisible()
  const reopened = read()
  await row.click()
  expect(new URL((await reopened).url()).searchParams.get('expectedEtag')).toBe(nextTag)
  await expect(dialog.locator('canvas')).toHaveCount(1)
  await expectPrintedPage(dialog.locator('canvas[data-page="1"]'))
  await shot(page, info, 'spaces-library-review')
  await dialog.getByRole('button', { name: 'Details' }).click()
  const vote = page.waitForResponse((r) => new URL(r.url()).pathname === apiPath + '/approve')
  await page.getByRole('complementary', { name: 'File details' }).getByRole('button', { name: 'Approve', exact: true }).click()
  const decision = await vote
  expect(decision.status()).toBe(200)
  expect(decision.request().postDataJSON()).toMatchObject({ expectedFileId: first.id, expectedEtag: nextTag })
})

test('a sign-off request keeps the revision selected in an ordinary library', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'sign')
  const member = unique(info, 'signer')
  await makeUser(baseURL!, owner)
  const signer = await makeUser(baseURL!, member)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Sign ') })
  await o.call('PUT', `/teams/${team.team.id}/members/${signer.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  const url = `/spaces/${space.slug}/libraries/${lib}`
  const write = (value: string) => o.call('PUT', `/spaces/${space.id}/libraries/${lib}/content?path=/lease.txt`, Buffer.from(value))
  const first = await write('First')
  expect(first.reviewEtag).toBeTruthy()
  await signIn(page, owner, password)
  await signedIn(page)
  const side = page.getByRole('complementary', { name: 'File details' })
  const dialog = page.getByRole('dialog', { name: 'Request sign-off' })
  const choose = async () => {
    await open(page, url)
    await openTextDetails(page, 'lease.txt')
    await side.getByRole('tab', { name: 'Approvals' }).click()
    await side.getByRole('button', { name: 'Request sign-off' }).click()
    await dialog.getByLabel('Approvers').fill(member)
    await dialog.getByRole('list', { name: 'People found' }).getByRole('button', { name: new RegExp(member) }).click()
  }
  const send = async (expectedEtag: string, status: number) => {
    const sent = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/spaces/${space.id}/signoffs`)
    await dialog.getByRole('button', { name: 'Send' }).click()
    const response = await sent
    expect(response.request().postDataJSON()).toMatchObject({
      path: '/lease.txt', expectedFileId: first.id, expectedEtag, approvers: [signer.id],
    })
    expect(response.status()).toBe(status)
  }
  await choose()
  const next = await write('Replacement')
  await o.dispose()
  expect(next.id).toBe(first.id)
  expect(next.reviewEtag).toBeTruthy()
  expect(next.reviewEtag).not.toBe(first.reviewEtag)
  await send(first.reviewEtag, 409)
  await expect(dialog.getByText(/The document changed/)).toBeVisible()
  await choose()
  await send(next.reviewEtag, 201)
  await expect(dialog).toBeHidden()
  await expect(side.getByRole('list', { name: 'Approvals' }).getByText('Waiting')).toBeVisible()
  await shot(page, info, 'spaces-library-sign-off')
})

for (const [type, name] of [
  ['DOCX', 'word-sample.docx'], ['XLSX', 'excel-sample.xlsx'], ['PPTX', 'powerpoint-sample.pptx'],
  ['ODT', 'libreoffice-document.odt'], ['ODS', 'libreoffice-sheet.ods'], ['ODP', 'libreoffice-slides.odp'],
]) test(`a library ${type} renders through Office without saving a PDF`, async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
  test.setTimeout(120_000)
  const owner = unique(info, 'docview')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Office ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = await o.call('POST', `/spaces/${space.id}/libraries`, { title: 'Review', showInFiles: false })
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, `/spaces/${space.slug}/libraries/${lib.id}`)
  const fixture = '../internal/officerepair/testdata/originals/' + name
  await page.getByLabel('Files to upload').setInputFiles(fixture)
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name }).click()
  const reader = page.getByRole('dialog', { name })
  const first = reader.locator('canvas[data-page="1"]')
  await expect(first).toBeVisible({ timeout: 60_000 })
  await expectPrintedPage(first)
  await shot(page, info, 'spaces-library-' + type.toLowerCase() + '-page-one')
  if (type === 'XLSX') {
    const zoom = reader.getByRole('combobox', { name: 'Page zoom' })
    await zoom.selectOption({ label: '200%' })
    await expectPrintedPage(first)
    const area = first.locator('..')
    await area.evaluate((el) => { el.scrollLeft = 0 })
    await expect.poll(() => area.evaluate((el) => el.scrollWidth / el.clientWidth)).toBeGreaterThan(1.8)
    await shot(page, info, 'spaces-library-xlsx-zoom')
  }
  const download = await reader.getByRole('link', { name: 'Download' }).getAttribute('href')
  const original = await page.request.get(new URL(download!, page.url()).href)
  expect(original.status()).toBe(200)
  expect(original.headers()['content-disposition']).toContain('attachment')
  expect((await original.body()).equals(await readFile(fixture))).toBe(true)
  const folder = await o.call('GET', `/spaces/${space.id}/libraries/${lib.id}?path=/`)
  expect(folder.items).toHaveLength(1)
  expect(folder.items[0].name).toBe(name)
  await o.dispose()
})

test('a space library: columns, views, check-out, versions, approval, holds', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const owner = unique(info, 'lo')
  const member = unique(info, 'lm')
  const reader = unique(info, 'lr')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const m = await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  const r = await makeUser(baseURL!, reader, { displayName: 'Rita Reader' })

  // A team (so its space and Documents library exist), the member in it,
  // the reader given read on the space.
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Docs ') })
  await o.call('PUT', `/teams/${team.team.id}/members/${m.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const perms = await o.call('GET', `/spaces/${space.id}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `/spaces/${space.id}/permissions`, { object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: r.id, level: 'read' }] })
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  const url = `/spaces/${space.slug}/libraries/${lib}`
  const apiPath = `/api/v1/spaces/${space.id}/libraries/${lib}`

  const policy = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, url)
  await shot(page, info, 'spaces-library-empty')

  // Upload two files and make a folder.
  await page.getByLabel('Files to upload').setInputFiles(['e2e/fixtures/notes.txt', 'e2e/fixtures/photo.png'])
  const files = page.getByRole('grid', { name: 'Files' })
  await expect(files.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeVisible()
  const photo = await o.call('GET', `/spaces/${space.id}/libraries/${lib}/doc?path=%2Fphoto.png`)
  await o.dispose()
  await page.getByRole('button', { name: 'New folder' }).click()
  const nf = page.getByRole('dialog', { name: 'New folder' })
  await nf.getByLabel('Name').fill('Reports')
  await nf.getByRole('button', { name: 'Create' }).click()
  await files.getByRole('button', { name: 'Reports' }).click()
  const crumbs = page.getByRole('navigation', { name: 'Folder' })
  await expect(crumbs.getByRole('button', { name: 'Reports' })).toBeVisible()
  await expect(page.getByText('No files')).toBeVisible()
  await shot(page, info, 'spaces-library-folder')
  await crumbs.getByRole('button', { name: 'Documents' }).click()
  await expect(files.getByRole('button', { name: 'Reports' })).toBeVisible()

  // A Choice column, and its value on a file.
  await page.getByRole('button', { name: 'Add column' }).click()
  const cd = page.getByRole('dialog', { name: 'Add column' })
  await cd.getByLabel('Name').fill('Status')
  await cd.getByLabel('Type').selectOption('choice')
  await cd.getByLabel('Choices, one per line').fill('Draft\nFinal')
  await shot(page, info, 'spaces-library-add-column')
  await cd.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(cd).toBeHidden()
  await openTextDetails(page, 'notes.txt')
  const side = page.getByRole('complementary', { name: 'File details' })
  await side.getByLabel('Status').selectOption('Final')
  await side.getByRole('button', { name: 'Save properties' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  // On a phone the table shows names only.
  if (info.project.name === 'desktop') await expect(files.getByRole('gridcell', { name: 'Final' })).toBeVisible()
  await shot(page, info, 'spaces-library-details')
  await side.getByRole('button', { name: 'Close details' }).click()

  // A view of the final files.
  await page.getByRole('button', { name: 'Create view' }).click()
  const vd = page.getByRole('dialog', { name: 'Create view' })
  await vd.getByLabel('View name').fill('Final')
  await vd.getByRole('button', { name: 'Add a condition' }).click()
  await vd.getByLabel('Column').selectOption('status')
  await vd.getByLabel('Value').fill('Final')
  await shot(page, info, 'spaces-library-view-dialog')
  await vd.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('combobox', { name: 'View', exact: true })).toHaveValue(/\d+/)
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeHidden()
  await expect(files.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await shot(page, info, 'spaces-library-view')
  // A link may point to a document outside this view's filter. Resolve
  // it by its id and retain the view when the details close.
  const metadata = page.waitForRequest((r) => new URL(r.url()).pathname === apiPath + '/doc')
  await page.evaluate((p) => { history.pushState(null, '', p); dispatchEvent(new PopStateEvent('popstate')) },
    url + '?file=photo.png&expectedFileId=' + photo.id)
  expect(new URL((await metadata).url()).searchParams.get('expectedFileId')).toBe(String(photo.id))
  const identity = new RegExp(`expectedFileId=${photo.id}(&|$)`)
  await expect(side.locator('img.lib-preview')).toHaveAttribute('src', identity)
  await expect(side.getByRole('link', { name: 'Download' })).toHaveAttribute('href', identity)
  await side.getByRole('button', { name: 'Close details' }).click()
  await expect(page).toHaveURL(url)
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeHidden()
  await page.getByRole('combobox', { name: 'View', exact: true }).selectOption({ label: 'All documents' })
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeVisible()

  // Check out: the member sees who has it and cannot upload over it.
  await openTextDetails(page, 'notes.txt')
  await side.getByRole('button', { name: 'Check out' }).click()
  await expect(files.getByRole('img', { name: 'Checked out by Olive Owner' })).toBeVisible()
  const mctx = await browser.newContext()
  const mp = await mctx.newPage()
  await signIn(mp, member, password)
  await signedIn(mp)
  await open(mp, url)
  await expect(mp.getByRole('img', { name: 'Checked out by Olive Owner' })).toBeVisible()
  await mp.getByLabel('Files to upload').setInputFiles('e2e/fixtures/notes.txt')
  await expect(mp.getByText('Someone else has this file checked out')).toBeVisible()
  await shot(mp, info, 'spaces-library-checked-out')

  // Check in with a comment; a new upload makes a version; restore it.
  await side.getByRole('button', { name: 'Check in' }).click()
  const ci = page.getByRole('dialog', { name: 'Check in' })
  await ci.getByLabel('Comment').fill('Edited')
  await ci.getByRole('button', { name: 'Check in' }).click()
  await expect(side.getByText('Check-in comment: Edited')).toBeVisible()
  await page.getByLabel('Files to upload').setInputFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('second version') })
  await expect(page.getByText('notes.txt uploaded')).toBeVisible()
  await expect(side).toBeHidden()
  await openTextDetails(page, 'notes.txt')
  await side.getByRole('tab', { name: 'Versions' }).click()
  const versions = side.getByRole('list', { name: 'Versions' })
  await expect(versions.getByRole('listitem')).not.toHaveCount(0)
  await shot(page, info, 'spaces-library-versions')
  await versions.getByRole('button', { name: /^Restore version/ }).first().click()
  await expect(page.getByText('Version restored')).toBeVisible()
  await expect(side).toBeHidden()

  // Content approval: a member's upload waits; the reader does not see it.
  await page.getByRole('button', { name: 'Library settings' }).click()
  const ls = page.getByRole('dialog', { name: 'Library settings' })
  await ls.getByLabel('Content approval').check()
  await shot(page, info, 'spaces-library-settings')
  await ls.getByRole('button', { name: 'Save' }).click()
  await expect(ls).toBeHidden()
  await mp.reload()
  await mp.getByLabel('Files to upload').setInputFiles({ name: 'member.txt', mimeType: 'text/plain', buffer: Buffer.from('from milo') })
  await expect(mp.getByRole('grid', { name: 'Files' }).getByText('Pending')).toBeVisible()
  const rctx = await browser.newContext()
  const rp = await rctx.newPage()
  await signIn(rp, reader, password)
  await signedIn(rp)
  await open(rp, url)
  await expect(rp.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await expect(rp.getByRole('button', { name: 'member.txt' })).toBeHidden()
  await expect(rp.getByRole('button', { name: 'Upload' })).toBeHidden()
  await shot(rp, info, 'spaces-library-reader')
  const review = async () => {
    const listing = page.waitForResponse((r) => new URL(r.url()).pathname === apiPath)
    await page.reload()
    const docs = (await (await listing).json()).items
    const memberFile = docs.find((d: { name: string }) => d.name === 'member.txt')
    expect(memberFile.reviewEtag).toBeTruthy()
    await openTextDetails(page, 'member.txt')
    return memberFile
  }
  const decide = async (on: boolean, doc: { id: number; reviewEtag: string }, status = 200) => {
    const response = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === apiPath + '/approve')
    await side.getByRole('button', { name: on ? 'Approve' : 'Reject', exact: true }).click()
    const result = await response
    expect(result.request().postDataJSON()).toMatchObject({
      path: '/member.txt', on, expectedFileId: doc.id, expectedEtag: doc.reviewEtag,
    })
    expect(result.status()).toBe(status)
  }
  // The same file changes while its older revision is open for review.
  const stale = await review()
  const write = mp.waitForResponse((r) => r.request().method() === 'PUT' && new URL(r.url()).pathname === apiPath + '/content')
  await mp.getByLabel('Files to upload').setInputFiles({ name: 'member.txt', mimeType: 'text/plain', buffer: Buffer.from('revised by milo') })
  expect((await write).ok()).toBe(true)
  await mctx.close()
  await decide(true, stale, 409)
  await expect(side.getByText(/The document changed/)).toBeVisible()
  await rp.reload()
  await expect(rp.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await expect(rp.getByRole('button', { name: 'member.txt' })).toBeHidden()
  const current = await review()
  expect(current.id).toBe(stale.id)
  expect(current.reviewEtag).not.toBe(stale.reviewEtag)
  await decide(false, current)
  await expect(side.getByText('Rejected', { exact: true })).toBeVisible()
  await decide(true, current)
  await expect(page.getByText('Approved', { exact: true })).toBeVisible()
  await side.getByRole('button', { name: 'Close details' }).click()
  await rp.reload()
  await expect(rp.getByRole('button', { name: 'member.txt' })).toBeVisible()
  await rctx.close()

  // A hold keeps a file from deletion.
  await files.getByRole('button', { name: 'photo.png' }).click()
  await side.getByRole('button', { name: 'Hold', exact: true }).click()
  await expect(files.getByRole('img', { name: 'On hold' })).toBeVisible()
  await side.getByRole('button', { name: 'Delete' }).click()
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(side.getByText('This is on hold and cannot be deleted or moved')).toBeVisible()
  await shot(page, info, 'spaces-library-held')
  expect(policy).toEqual([])
})
