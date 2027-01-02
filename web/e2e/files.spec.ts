// Files: uploading (files, a folder, resuming a broken chunked upload),
// the viewers, list and grid, move, copy, rename, delete and the trash,
// versions, favourites, tags, comments, recent, search, activity and live
// updates; every screen at desktop and phone width.
import { expect, request, test, type Page } from '@playwright/test'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { chooseView, isPhone, makeUser, nav, openNew, password, shot, section, signIn, signedIn, unique, watchPolicy } from './helpers'

const fx = (name: string) => join(import.meta.dirname, 'fixtures', name)

// asUser is an API client signed in as name (for setting up and for the
// second browser of the live test).
async function asUser(baseURL: string, name: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const r = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const csrf = (await r.json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  return {
    put: async (path: string, body: string | Buffer) => {
      const res = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: body, headers: h })
      expect(res.status(), await res.text()).toBe(200)
    },
    mkdir: (path: string) => ctx.post('/api/v1/files/folder', { data: { path }, headers: h }),
    list: async (path: string) => (await ctx.get(`/api/v1/files/list?path=${encodeURIComponent(path)}`)).json(),
    dispose: () => ctx.dispose(),
  }
}

async function openFiles(page: Page) {
  await page.goto('/files')
  // Attached, not visible: on a phone the navigation waits behind its toggle.
  await expect(page.getByRole('navigation', { name: 'Files', includeHidden: true })).toBeAttached()
}

// Every Files test fails on a Content Security Policy or Trusted Types
// violation (helpers.ts, watchPolicy).
let violations: string[] = []
test.beforeEach(({ page }) => { violations = watchPolicy(page) })
test.afterEach(() => expect(violations, 'policy violations').toEqual([]))

// makeMany creates count small files in a folder, 32 at a time.
async function makeMany(api: Awaited<ReturnType<typeof asUser>>, dir: string, count: number) {
  await api.mkdir(dir)
  let next = 0
  await Promise.all(Array.from({ length: 32 }, async () => {
    while (next < count) {
      const i = next++
      await api.put(`${dir}/file ${String(i).padStart(4, '0')}.txt`, 'x'.repeat(i % 50))
    }
  }))
}

// usable reads the time to a usable screen and what it took.
async function usable(page: Page) {
  await page.waitForFunction(() => performance.getEntriesByName('hearth-usable').length > 0)
  return page.evaluate(() => {
    const res = performance.getEntriesByType('resource') as PerformanceResourceTiming[]
    return {
      usableMs: Math.round(performance.getEntriesByName('hearth-usable')[0].startTime),
      requests: res.length + 1,
      jsBytes: res.filter((r) => r.name.endsWith('.js')).reduce((n, r) => n + r.encodedBodySize, 0),
      listMs: Math.round(res.find((r) => r.name.includes('/files/list'))?.duration ?? -1),
      listBytes: res.find((r) => r.name.includes('/files/list'))?.encodedBodySize ?? -1,
      rowsDrawn: document.querySelectorAll('.flist [role=row][data-sel-index]').length,
    }
  })
}

const row = (page: Page, name: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name, exact: true }) })

// A video larger than the window fits it, its controls with it.
test('a tall video fits the window, and next is a video', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fv')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)
  await page.getByLabel('Choose files').setInputFiles([fx('clip.webm'), fx('doc.pdf'), fx('tall.webm')])
  for (const n of ['clip.webm', 'doc.pdf', 'tall.webm']) await expect(row(page, n)).toBeVisible()
  await page.getByRole('link', { name: 'clip.webm', exact: true }).click()
  await page.getByRole('dialog', { name: 'clip.webm' }).getByRole('button', { name: 'Next' }).click()
  const video = page.getByRole('dialog', { name: 'tall.webm' }).locator('video')
  await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.videoHeight)).toBe(1920)
  await expect(video).toHaveJSProperty('controls', true)
  await expect(video).toBeInViewport({ ratio: 1 })
  await shot(page, info, '62-viewer-video-tall')
  // The arrows wind a player that has the focus, and else move on.
  const back = page.getByRole('dialog', { name: 'clip.webm' })
  await video.focus()
  await page.keyboard.press('ArrowLeft')
  await expect(video).toBeVisible()
  await expect(back).toHaveCount(0)
  await video.evaluate((v: HTMLVideoElement) => v.blur())
  await page.keyboard.press('ArrowLeft')
  await expect(back).toBeVisible()
})

test('upload and view', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fu')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)
  await expect(page.getByText('Empty folder')).toBeVisible()
  await shot(page, info, '60-files-empty')

  await page.getByLabel('Choose files').setInputFiles([fx('photo.png'), fx('clip.webm'), fx('doc.pdf'), fx('notes.txt')])
  for (const n of ['photo.png', 'clip.webm', 'doc.pdf', 'notes.txt']) await expect(row(page, n)).toBeVisible()
  await expect(page.getByRole('region', { name: 'Transfers' })).toContainText('Uploads')
  await page.getByRole('region', { name: 'Transfers' }).getByRole('button', { name: 'Close' }).click()
  await shot(page, info, '61-files-list')

  // The viewers, one after another.
  await page.getByRole('link', { name: 'clip.webm', exact: true }).click()
  const viewer = page.getByRole('dialog', { name: 'clip.webm' })
  await expect(viewer.locator('video')).toBeVisible()
  await expect.poll(() => viewer.locator('video').evaluate((v: HTMLVideoElement) => v.readyState)).toBeGreaterThan(0)
  await shot(page, info, '62-viewer-video')
  // A PDF opens in the PDF workspace (phase 6) where the server has the
  // PDF engine (scripts/build-pdf-engine.sh); its back arrow returns to
  // the folder. Without the engine it opens in the plain viewer, as
  // modules/pdf.ts says, and the run notes the workspace untested.
  const engine = await page.evaluate(() => !!JSON.parse(document.getElementById('boot')!.textContent!).pdf)
  await viewer.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('link', { name: 'doc.pdf', exact: true }).click()
  if (engine) {
    await expect(page).toHaveURL(/\/pdf\/\d+/)
    await expect(page.getByText('Hearth test PDF page 1')).toBeVisible()
    await shot(page, info, '63-viewer-pdf')
    await page.goBack()
  } else {
    test.info().annotations.push({ type: 'untested', description: 'no PDF engine on this server: the PDF opened in the viewer' })
    const plain = page.getByRole('dialog', { name: 'doc.pdf' })
    await expect(plain.getByLabel('Page 1')).toBeVisible()
    await shot(page, info, '63-viewer-pdf')
    await plain.getByRole('button', { name: 'Close' }).click()
  }
  await expect(row(page, 'notes.txt')).toBeVisible()
  await page.getByRole('link', { name: 'notes.txt', exact: true }).click()
  await expect(page.getByRole('dialog', { name: 'notes.txt' }).locator('pre')).toContainText('Shopping list')
  await shot(page, info, '64-viewer-text')
  await page.keyboard.press('ArrowRight') // text ignores arrows
  await page.getByRole('dialog', { name: 'notes.txt' }).getByRole('button', { name: 'Close' }).click()
  await page.getByRole('link', { name: 'photo.png', exact: true }).click()
  const img = page.getByRole('dialog', { name: 'photo.png' }).getByRole('img', { name: 'photo.png' })
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(640)
  await shot(page, info, '65-viewer-image')
  await page.getByRole('button', { name: 'Zoom in' }).click()
  await page.keyboard.press('Escape')

  // Grid: a thumbnail where the server makes previews, else the type's icon.
  await chooseView(page, 'Grid')
  await expect(page.locator('.fcard')).toHaveCount(4)
  const listing = await page.request.get('/api/v1/files/list?path=/')
  const photo = (await listing.json()).children.find((c: { name: string }) => c.name === 'photo.png')
  if (photo.preview) {
    const thumb = page.locator('.fcard', { hasText: 'photo.png' }).locator('img')
    await expect.poll(() => thumb.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  } else {
    test.info().annotations.push({ type: 'untested', description: 'no previewer on this server: grid shows icons' })
  }
  await shot(page, info, '66-files-grid')
  await chooseView(page, 'List')
})

// Maintainer, 2026-11-25: Files' New menu makes plain text and Markdown files
// too; each is named, made in the open folder and opened in Files' own
// editors (Markdown formatted).
test('New text file and New Markdown file', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ntx')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)

  const menu = await openNew(page)
  await expect(menu.getByRole('menuitem', { name: 'New text file' })).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: 'New Markdown file' })).toBeVisible()
  await shot(page, info, 'files-new-text-menu')
  await menu.getByRole('menuitem', { name: 'New text file' }).click()
  const dlg = page.getByRole('dialog', { name: 'New text file' })
  await dlg.getByLabel('Name').fill('Shopping')
  await expect(dlg.getByText('Shopping.txt')).toBeVisible()
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('dialog', { name: 'Shopping.txt' })).toBeVisible()
  // Nothing in it to read: it opens to be written.
  await expect(page.getByRole('textbox', { name: 'Text', exact: true })).toBeEditable()
  await shot(page, info, 'files-new-text-open')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: 'Shopping.txt' })).toBeHidden()

  await (await openNew(page)).getByRole('menuitem', { name: 'New Markdown file' }).click()
  const md = page.getByRole('dialog', { name: 'New Markdown file' })
  // The extension typed as well is not doubled.
  await md.getByLabel('Name').fill('Plan.md')
  await expect(md.getByText('Plan.md', { exact: true })).toBeVisible()
  await md.getByRole('button', { name: 'Create' }).click()
  const viewer = page.getByRole('dialog', { name: 'Plan.md' })
  await expect(viewer.getByRole('heading', { name: 'Plan', level: 1, exact: true })).toBeVisible()
  await shot(page, info, 'files-new-markdown-open')
  await page.keyboard.press('Escape')

  const a = await asUser(baseURL!, name)
  const names = ((await a.list('/')).children as { name: string }[]).map((x) => x.name)
  await a.dispose()
  expect(names).toEqual(expect.arrayContaining(['Shopping.txt', 'Plan.md']))
})

test('folders and resumable uploads', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)

  // A whole folder, through the folder picker.
  const dir = mkdtempSync(join(tmpdir(), 'hearth-e2e-'))
  mkdirSync(join(dir, 'Trip', 'Day 1'), { recursive: true })
  writeFileSync(join(dir, 'Trip', 'plan.txt'), 'go')
  writeFileSync(join(dir, 'Trip', 'Day 1', 'notes.txt'), 'sunny')
  await page.getByLabel('Choose a folder').setInputFiles(join(dir, 'Trip'))
  await expect(row(page, 'Trip')).toBeVisible()
  await page.getByRole('link', { name: 'Trip', exact: true }).click()
  await expect(row(page, 'Day 1')).toBeVisible()
  await expect(row(page, 'plan.txt')).toBeVisible()

  // A listing of the folder just left that answers late does not replace
  // the folder now open (an upload finishing there once put the top
  // folder's rows under Trip's name). The top folder's answer is held
  // back until Trip's has been drawn.
  let release!: () => void
  const held = new Promise<void>((r) => { release = r })
  const asked = new Promise<void>((r) => {
    void page.route('**/api/v1/files/list?path=%2F', async (route) => {
      r()
      await held
      await route.continue()
    })
  })
  await page.goBack()
  await asked
  await page.goForward()
  await expect(row(page, 'Day 1')).toBeVisible()
  const answered = page.waitForResponse((res) => res.url().endsWith('/api/v1/files/list?path=%2F'))
  release()
  await answered
  // The answer's handling has had its turn (a frame and a little more).
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => setTimeout(r, 100))))
  await expect(row(page, 'Trip')).toHaveCount(0)
  await expect(row(page, 'Day 1')).toBeVisible()
  await page.unroute('**/api/v1/files/list?path=%2F')

  // Files dropped onto the page.
  await page.evaluate(() => {
    const dt = new DataTransfer()
    dt.items.add(new File(['dropped'], 'dropped.txt', { type: 'text/plain' }))
    const target = document.querySelector('.files-main')!
    for (const type of ['dragover', 'drop']) target.dispatchEvent(new DragEvent(type, { dataTransfer: dt, bubbles: true, cancelable: true }))
  })
  await expect(row(page, 'dropped.txt')).toBeVisible()

  // A 21 MB file goes in three chunks; chunk 2 keeps failing until the
  // upload gives up, then Retry resumes without sending chunk 1 again.
  const puts: string[] = []
  let failures = 0
  await page.route('**/api/v1/files/uploads/*/*', async (route) => {
    const n = new URL(route.request().url()).pathname.split('/').pop()!
    if (route.request().method() === 'PUT') {
      puts.push(n)
      if (n === '2' && failures < 5) {
        failures++
        return route.abort('connectionreset')
      }
    }
    return route.continue()
  })
  const big = Buffer.alloc(21 * 1024 * 1024, 7)
  await page.getByLabel('Choose files').setInputFiles({ name: 'big.bin', mimeType: 'application/octet-stream', buffer: big })
  const uploads = page.getByRole('region', { name: 'Transfers' })
  await expect(uploads.getByRole('button', { name: 'Retry big.bin' })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '67-upload-failed')
  const before = puts.filter((n) => n === '1').length
  await uploads.getByRole('button', { name: 'Retry big.bin' }).click()
  await expect(row(page, 'big.bin')).toBeVisible({ timeout: 30_000 })
  expect(puts.filter((n) => n === '1').length).toBe(before) // chunk 1 not sent again
  const st = await page.request.get('/api/v1/files/stat?path=' + encodeURIComponent('/Trip/big.bin'))
  expect((await st.json()).size).toBe(big.length)
  await page.unroute('**/api/v1/files/uploads/*/*')
})

test('Rename selects just the name on each opening and leaves the suffix editable', async ({ page, baseURL }, info) => {
  const name = unique(info, 'stem')
  await makeUser(baseURL!, name)
  const api = await asUser(baseURL!, name)
  await api.put('/Budget.Q1.txt', 'first')
  await api.put('/Readme', 'second')
  await api.mkdir('/Forecast.2028')
  await api.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)
  const rn = page.getByRole('dialog', { name: 'Rename', exact: true })
  const box = rn.getByLabel('Name', { exact: true })
  const start = async (item: string, selected: string) => {
    await page.getByRole('button', { name: 'Actions for ' + item, exact: true }).click()
    await page.getByRole('menuitem', { name: 'Rename', exact: true }).click()
    await expect(box).toBeFocused()
    await expect(box).toHaveValue(item)
    await expect.poll(() => box.evaluate((el: HTMLInputElement) => el.value.substring(el.selectionStart!, el.selectionEnd!))).toBe(selected)
  }
  await start('Budget.Q1.txt', 'Budget.Q1')
  await page.keyboard.type('Winter')
  await expect(box).toHaveValue('Winter.txt')
  await page.keyboard.press('Escape')
  await expect(rn).toBeHidden()
  await start('Readme', 'Readme')
  await page.keyboard.press('Escape')
  await expect(rn).toBeHidden()
  await start('Forecast.2028', 'Forecast.2028')
  await page.keyboard.press('Escape')
  await expect(rn).toBeHidden()
  if (!isPhone(info)) {
    await row(page, 'Budget.Q1.txt').focus()
    await page.keyboard.press('F2')
    await expect(box).toBeFocused()
    await page.keyboard.type('March')
    await expect(box).toHaveValue('March.txt')
    await page.keyboard.press('Escape')
    await expect(rn).toBeHidden()
  }
  await start('Budget.Q1.txt', 'Budget.Q1')
  await page.keyboard.type('April')
  await expect(box).toHaveValue('April.txt')
  await page.keyboard.press('End')
  await page.keyboard.press('Backspace')
  await expect(box).toHaveValue('April.tx')
  await page.keyboard.type('t')
  // A slow request must not show a new name before the server
  // received it. A reload at that moment could cancel the rename.
  let resume!: () => void
  const paused = new Promise<void>((done) => { resume = done })
  const move = '**/api/v1/files/move'
  await page.route(move, async (route) => {
    await paused
    await route.continue()
  }, { times: 1 })
  const sent = page.waitForRequest(move)
  try {
    await rn.getByRole('button', { name: 'Rename' }).click()
    await sent
    await expect(rn).toBeVisible()
    await expect(page.locator('[data-name-link]').filter({ hasText: /^Budget\.Q1\.txt$/ })).toHaveCount(1)
  } finally {
    resume()
  }
  await expect(row(page, 'April.txt')).toBeVisible()
  await page.reload()
  await expect(row(page, 'April.txt')).toBeVisible()
})

test('Files in the top bar finds a misspelled name when no literal match exists', async ({ page, baseURL }, info) => {
  const name = unique(info, 'typo')
  await makeUser(baseURL!, name)
  const api = await asUser(baseURL!, name)
  await api.put('/Quarterly notes.txt', 'Ready')
  await api.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('quatrerly')
  const hit = page.getByRole('listbox', { name: 'Search results' }).getByRole('option', { name: /Quarterly notes\.txt/ })
  await expect(hit).toBeVisible()
  await hit.click()
  await expect(page.getByRole('dialog', { name: 'Quarterly notes.txt' })).toBeVisible()
})

test('manage files', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fm')
  await makeUser(baseURL!, name)
  const api = await asUser(baseURL!, name)
  await api.mkdir('/Archive')
  await api.put('/report.txt', 'first draft')
  await api.put('/report.txt', 'second draft')
  await api.put('/budget.txt', 'numbers')
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)

  // Row menu, rename. A file can be sent to a chat (talk-send-file.spec),
  // a folder cannot.
  await page.getByRole('button', { name: 'Actions for Archive' }).click()
  await expect(page.getByRole('menuitem', { name: 'Details' })).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Send to a chat' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Actions for budget.txt' }).click()
  await expect(page.getByRole('menuitem', { name: 'Send to a chat' })).toBeVisible()
  await shot(page, info, '68-row-menu')
  await page.getByRole('menuitem', { name: 'Rename' }).click()
  const rn = page.getByRole('dialog', { name: 'Rename' })
  await expect(rn.getByLabel('Name')).toBeFocused()
  await page.keyboard.type('budget 2027')
  await expect(rn.getByLabel('Name')).toHaveValue('budget 2027.txt')
  await shot(page, info, '69-rename')
  await rn.getByRole('button', { name: 'Rename' }).click()
  await expect(row(page, 'budget 2027.txt')).toBeVisible()

  // Copy, then move, through the folder picker.
  // The box, activated as a screen reader does (selection.spec.ts has
  // the hover, the hold and the keys).
  await row(page, 'budget 2027.txt').getByRole('checkbox').dispatchEvent('click')
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Copy' }).click()
  const picker = page.getByRole('dialog', { name: 'Copy to' })
  await picker.getByRole('listitem').filter({ hasText: 'Archive' }).click()
  await shot(page, info, '70-folder-picker')
  await picker.getByRole('button', { name: 'Copy here' }).click()
  await expect(page.getByText('budget 2027.txt copied')).toBeVisible()
  await page.getByRole('button', { name: 'Actions for budget 2027.txt' }).click()
  await page.getByRole('menuitem', { name: 'Move' }).click()
  await page.getByRole('dialog', { name: 'Move to' }).getByRole('listitem').filter({ hasText: 'Archive' }).click()
  await page.getByRole('dialog', { name: 'Move to' }).getByRole('button', { name: 'Move here' }).click()
  // The name was taken there by the copy: the move is refused, not merged.
  await expect(page.getByRole('dialog', { name: 'Move to' }).getByRole('alert')).toBeVisible()
  await page.getByRole('dialog', { name: 'Move to' }).getByRole('button', { name: 'Close' }).click()

  // Favourite, details with tags, comments, versions.
  await page.getByRole('button', { name: 'Actions for report.txt' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  await section(details, 'Tags')
  await details.getByLabel('Add a tag').fill('Work')
  await details.getByRole('button', { name: 'Add tag' }).click()
  await expect(details.getByText('Work', { exact: true })).toBeVisible()
  await shot(page, info, '71-details')
  await section(details, 'Comments')
  await details.getByLabel('New comment').fill('Ready for review')
  await details.getByRole('button', { name: 'Post' }).click()
  await expect(details.getByText('Ready for review')).toBeVisible()
  await shot(page, info, '72-comments')
  await section(details, 'Versions')
  await expect(details.getByRole('button', { name: 'Restore version' })).toHaveCount(1)
  await shot(page, info, '73-versions')
  await details.getByRole('button', { name: 'Restore version' }).click()
  // A question that destroys nothing opens on its action: Enter does it.
  await expect(page.getByRole('dialog', { name: 'Restore' }).getByRole('button', { name: 'Restore' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByText('Version restored')).toBeVisible()
  expect(await (await page.request.get('/api/v1/files/content?path=/report.txt')).text()).toBe('first draft')
  const activity = await section(details, 'Activity')
  await expect(activity.locator('.feed li').first()).toBeVisible()
  await details.getByRole('button', { name: 'Close details' }).click()

  // Delete, then restore from the trash. The row leaves at once and the
  // delete finishes after; the trash opened before it finishes is empty
  // and then shows the file when it does, without being opened again
  // (the delete is held back here until the trash is drawn).
  let release!: () => void
  const held = new Promise<void>((r) => { release = r })
  await page.route('**/api/v1/files?path=*', async (route) => {
    if (route.request().method() === 'DELETE') await held
    await route.continue()
  })
  await page.getByRole('button', { name: 'Actions for report.txt' }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  // A question that destroys opens on Cancel: Enter never deletes.
  await expect(page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Cancel' })).toBeFocused()
  await shot(page, info, '73b-delete-question')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: 'Delete' })).toHaveCount(0)
  await expect(row(page, 'report.txt')).toHaveCount(1)
  await page.getByRole('button', { name: 'Actions for report.txt' }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(row(page, 'report.txt')).toHaveCount(0)
  await (await nav(page, 'Files')).getByRole('link', { name: 'Trash' }).click()
  await expect(page.getByText('The trash is empty')).toBeVisible()
  release()
  await expect(page.getByRole('row').filter({ hasText: 'report.txt' })).toBeVisible()
  await page.unroute('**/api/v1/files?path=*')
  await shot(page, info, '74-trash')
  await page.getByRole('button', { name: 'Restore report.txt' }).click()
  await expect(page.getByText('The trash is empty')).toBeVisible()

  // Favourite it (after the restore: see docs/progress.md, a restored file
  // comes back as a new file for now).
  await (await nav(page, 'Files')).getByRole('link', { name: 'All files' }).click()
  if (isPhone(info)) {
    // At phone width the star column is hidden: favourites are in the menu.
    await page.getByRole('button', { name: 'Actions for report.txt' }).click()
    await page.getByRole('menuitem', { name: 'Add to favourites' }).click()
  } else {
    await page.getByRole('button', { name: 'Favourite report.txt' }).click()
  }
  await expect.poll(async () => (await (await page.request.get('/api/v1/files/favourites')).json()).items.map((i: { name: string }) => i.name)).toContain('report.txt')

  // The other views (the tag goes on a file that was not deleted: see the
  // note on restored files above).
  await page.request.put('/api/v1/files/tags', { data: { path: '/budget 2027.txt', tag: 'Work', on: true },
    headers: { 'X-CSRF-Token': await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).csrf), Origin: baseURL! } })
  await (await nav(page, 'Files')).getByRole('link', { name: 'Recent' }).click()
  await expect(page.getByRole('link', { name: 'report.txt' })).toBeVisible()
  await shot(page, info, '75-recent')
  await (await nav(page, 'Files')).getByRole('link', { name: 'Favourites' }).click()
  await expect(page.getByRole('link', { name: 'report.txt' })).toBeVisible()
  await shot(page, info, '76-favourites')
  await (await nav(page, 'Files')).getByRole('link', { name: 'Tags' }).click()
  await page.getByRole('link', { name: /^Work/ }).click()
  await expect(page.getByRole('link', { name: 'budget 2027.txt' })).toBeVisible()
  await shot(page, info, '77-tags')
  await (await nav(page, 'Files')).getByRole('link', { name: 'Activity' }).click()
  await expect(page.locator('.feed li').first()).toBeVisible()
  await shot(page, info, '78-activity')

  // The top bar's search finds files; choosing one opens it.
  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('budget')
  await expect(page.getByRole('option', { name: /budget 2027\.txt/ }).first()).toBeVisible()
  await shot(page, info, '79-search')
  await page.getByRole('option', { name: /budget 2027\.txt/ }).first().click()
  await expect(page.getByRole('dialog', { name: 'budget 2027.txt' })).toBeVisible()
  await api.dispose()
})

// Rename many: a numbered pattern over three files and a folder, the
// new names shown first, a clash refused before anything moves.
test('rename many', async ({ page, baseURL }, info) => {
  const name = unique(info, 'rm')
  await makeUser(baseURL!, name)
  const api = await asUser(baseURL!, name)
  for (const f of ['IMG_0007.jpg', 'IMG_0008.jpg', 'notes.txt']) await api.put('/' + f, 'x')
  await api.put('/Holiday 04.txt', 'taken')
  await api.mkdir('/Trip')
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)
  for (const n of ['IMG_0007.jpg', 'IMG_0008.jpg', 'notes.txt', 'Trip']) await row(page, n).getByRole('checkbox').dispatchEvent('click')
  // With pictures selected, a phone puts Rename in the bar's More actions.
  const bar = page.getByRole('toolbar', { name: 'Selection' })
  if (await bar.getByRole('button', { name: 'Rename' }).isVisible()) await bar.getByRole('button', { name: 'Rename' }).click()
  else { await bar.getByRole('button', { name: 'More actions' }).click(); await page.getByRole('menuitem', { name: 'Rename' }).click() }
  const dlg = page.getByRole('dialog', { name: 'Rename 4 items' })
  await dlg.getByRole('textbox', { name: /^New name/ }).fill('Holiday {n}')
  // In the list's order (the folder first) notes.txt would become
  // "Holiday 04.txt", which is taken.
  const names = dlg.getByRole('list', { name: 'New names' })
  await expect(names).toContainText('Already in the folder')
  await expect(dlg.getByRole('button', { name: 'Rename' })).toBeDisabled()
  await dlg.getByLabel('Start').fill('10')
  await expect(names).toContainText('Holiday 10')
  await expect(names).not.toContainText('Already in the folder')
  await shot(page, info, 'image-tools-10-rename-many')
  await dlg.getByRole('button', { name: 'Rename' }).click()
  await expect(dlg.getByTestId('rename-count')).toHaveText('4 renamed')
  await dlg.locator('.actions').getByRole('button', { name: 'Close' }).click()
  const listed = ((await api.list('/')).children as { name: string }[]).map((c) => c.name).sort()
  expect(listed).toEqual(['Holiday 04.txt', 'Holiday 10', 'Holiday 11.jpg', 'Holiday 12.jpg', 'Holiday 13.txt'].sort())
  await api.dispose()
})

test('live updates from another browser', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fl')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openFiles(page)
  await expect(page.getByText('Empty folder')).toBeVisible()
  const other = await asUser(baseURL!, name)
  await other.put('/from elsewhere.txt', 'hi')
  await expect(row(page, 'from elsewhere.txt')).toBeVisible()
  await other.dispose()
})

for (const count of [200, 5000]) {
  test(`a folder of ${count} files: time to a usable screen, its pages`, async ({ page, baseURL }, info) => {
    test.setTimeout(count > 1000 ? 300_000 : 60_000)
    const name = unique(info, 'fs')
    await makeUser(baseURL!, name)
    const api = await asUser(baseURL!, name)
    await makeMany(api, '/Big', count)
    await signIn(page, name, password)
    await signedIn(page)
    await page.goto('/files/all/Big', { waitUntil: 'load' })
    const m = await usable(page)
    console.log(`[${info.project.name}] files ${count}: ${JSON.stringify(m)}`)
    // A page of the folder is drawn.
    expect(m.rowsDrawn).toBeLessThan(60)
    // The screen as it is (a whole-page picture of 5000 rows is too tall).
    await page.screenshot({ path: `screenshots/${info.project.name}/${count > 1000 ? '81-folder-5000' : '80-folder-200'}.png` })
    // The rest is behind Next, and any of it is found by its name.
    await expect(page.getByText(`1-50 of ${count.toLocaleString('en-US')}`)).toBeVisible()
    await page.getByRole('button', { name: 'Next', exact: true }).click()
    await expect(row(page, 'file 0050.txt')).toBeVisible()
    await expect(page).toHaveURL(/page=2/)
    const last = `file ${String(count - 1).padStart(4, '0')}.txt`
    await page.getByRole('searchbox', { name: 'Search this folder' }).fill(last)
    await expect(row(page, last)).toBeVisible()
    expect(m.usableMs).toBeLessThan(count > 1000 ? 4000 : 2500)
    await api.dispose()
  })
}
