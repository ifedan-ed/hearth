// Notes' file format through the real editor (docs/notes-v2.md, B2 and
// B3; docs/notes-syntax/README.md), at both widths, on generated
// notebooks:
//   - P1 and P2: every page of the pages other tools wrote (CRLF, a
//     byte-order mark, footnotes, raw HTML, Obsidian's and Logseq's
//     syntax...) opened in the editor, a letter typed and taken back:
//     no file is written, every etag stays.
//   - P3: a word typed at the end of one paragraph changes that line of
//     the file and nothing else.
//   - What the editor does not model shows as its source (a Markdown
//     block, a chip) and a [[link]] by name opens its page.
// Screenshots nm1-nm3.
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { loadNotebooks } from './notesgen'

const editor = (page: Page) => page.getByRole('textbox', { name: 'Page text' })

async function saved(page: Page) {
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 10_000 })
}

test('notes model: files kept byte for byte through the editor', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const name = unique(info, 'nmod')
  await makeUser(baseURL!, name, { displayName: 'Mo Model' })
  const loaded = loadNotebooks(baseURL!, name, 'standard')
  const a = await api(baseURL!, name, password)
  const nb = loaded.notebooks['Café & Crème — 日本語 ✓']
  const outside = nb.sections['Outside tools']
  const pages = (await a.call('GET', `/notes/sections/${outside}/pages`)).pages as { id: string; title: string }[]
  expect(pages.length).toBeGreaterThan(10)
  const etags = new Map<string, string>()
  for (const p of pages) etags.set(p.id, (await a.call('GET', `/notes/pages/${p.id}`)).etag)

  await signIn(page, name, password)
  await signedIn(page)

  // P1 and P2: open each, type a letter and take it back.
  for (const p of pages) {
    await page.goto(`/notes/p/${p.id}`)
    await expect(editor(page)).toBeVisible()
    await expect(page.getByLabel('Page title')).toHaveValue(p.title)
    // Typed into the page's first paragraph that has text (a key pressed
    // with a picture selected would replace the picture: a real edit).
    const para = editor(page).locator('p:not(:empty)').first()
    if (await para.count()) {
      await para.click()
      await page.keyboard.press('End')
      await page.keyboard.type('x')
      await page.keyboard.press('Backspace')
    }
    await page.waitForTimeout(2200) // past the save's pause
    await saved(page)
  }
  for (const p of pages) {
    const now = (await a.call('GET', `/notes/pages/${p.id}`)).etag
    expect(now, `${p.title}: opened, typed in and back, its file changed`).toBe(etags.get(p.id))
  }

  // P3: one word added to one paragraph changes that line only.
  const html = pages.find((p) => p.title === 'Raw HTML')!
  const path = '/Notebooks/Café & Crème — 日本語 ✓/Outside tools/Raw HTML.md'
  const before = await (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent(path))).text()
  await page.goto(`/notes/p/${html.id}`)
  await expect(editor(page)).toBeVisible()
  await editor(page).locator('p', { hasText: 'Text with' }).click()
  await page.keyboard.press('End')
  await page.keyboard.type(' Added')
  await saved(page)
  await expect.poll(async () => (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent(path))).text()).not.toBe(before)
  const after = await (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent(path))).text()
  const bl = before.split('\n'), al = after.split('\n')
  expect(al.length).toBe(bl.length)
  const changed = bl.map((l, i) => (l === al[i] ? -1 : i)).filter((i) => i >= 0)
  expect(changed.length, `lines changed:\n${changed.map((i) => `- ${bl[i]}\n+ ${al[i]}`).join('\n')}`).toBe(1)
  expect(al[changed[0]]).toContain('Added')
  // The HTML block above it is kept as its source, shown as such.
  await expect(editor(page).locator('pre.note-md-source', { hasText: '<div class="box">' })).toBeVisible()
  await shot(page, info, 'nm1-html-source')

  // Obsidian's syntax: chips for what is kept as source, a [[link]] that
  // opens its page.
  const obs = pages.find((p) => p.title === 'Obsidian syntax')!
  await page.goto(`/notes/p/${obs.id}`)
  await expect(editor(page).locator('.note-md-chip', { hasText: '^abc123' })).toBeVisible()
  await expect(editor(page).locator('.note-md-chip', { hasText: '[!note]' })).toBeVisible()
  await expect(editor(page).locator('.note-md-chip', { hasText: '![[Embedded page]]' })).toBeVisible()
  await shot(page, info, 'nm2-obsidian')
  await editor(page).getByRole('link', { name: 'Ward round' }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Ward round')
  await shot(page, info, 'nm3-followed')
  await a.dispose()
})

test('notes: pictures in a heading and a table stay when a page is only opened', async ({ page, baseURL }, info) => {
  const name = unique(info, 'npic')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Clinic' })
  const path = '/Notebooks/Clinic/General/Handbook.md'
  const md = '# ![logo](logo.png) Clinic handbook\n\n| Sign | Look |\n| --- | --- |\n| Rash | ![rash](rash.png) |\n\nThe end.\n'
  await a.raw('PUT', `/files/content?path=${encodeURIComponent(path)}`, Buffer.from(md), 'text/markdown')
  const id = (await a.call('GET', `/notes/sections/${nb.sections[0].id}/pages`)).pages[0].id as string
  const file = async () => (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent(path))).text()
  await signIn(page, name, password)
  await signedIn(page)

  // Opened by the first to edit it since it was written outside.
  const begun = page.waitForResponse((r) => r.url().endsWith(`/notes/pages/${id}/ystate`))
  await page.goto(`/notes/p/${id}`)
  expect((await begun).status()).toBe(204)
  await expect(editor(page).locator('h1')).toContainText('Clinic handbook')
  await expect(editor(page).locator('.note-md-chip')).toHaveText(['![logo](logo.png)', '![rash](rash.png)'])
  await page.waitForTimeout(2500) // past a save's pause
  await saved(page)
  expect(await file()).toBe(md)
  await shot(page, info, 'nm4-pictures')

  // Words added elsewhere leave them, and another tab of the browser
  // shows the words as they are typed.
  const tab = await page.context().newPage()
  await tab.goto(`/notes/p/${id}`)
  await expect(editor(tab).locator('h1')).toContainText('Clinic handbook')
  await editor(page).locator('p', { hasText: 'The end.' }).click()
  await page.keyboard.press('End')
  await page.keyboard.type(' Really.')
  await expect(editor(tab).locator('p', { hasText: 'The end. Really.' })).toBeVisible()
  // (The first change gives the page its front matter.)
  await expect.poll(async () => (await file()).replace(/^---\n[^]*?\n---\n\n/, '')).toBe(md.replace('The end.', 'The end. Really.'))
  await tab.close()
  await a.dispose()
})
