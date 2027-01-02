// Co-editing a Typst document (docs/typst-v2.md, step 4): two and three
// editors typing at once in different places and at the same place, each
// seeing the others' carets; an editor offline for a while whose text
// merges when it is back; an editor offline while the session ended
// (everyone else left and the file was written) whose text is merged into
// the file as text. Every editor ends with the same text, and so does
// the file, which the server writes. The time a keystroke takes to reach
// the other editor is measured.
import { expect, request, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

async function owner(baseURL: string, info: TestInfo) {
  const name = unique(info, 'tyl')
  await makeUser(baseURL, name)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const r = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const h = { 'X-CSRF-Token': (await r.json()).csrf as string }
  const q = encodeURIComponent
  return {
    name,
    put: async (p: string, body: string) => {
      const saved = await ctx.put(`/api/v1/files/content?path=${q(p)}`, { data: body, headers: h })
      expect(saved.status()).toBe(200)
      return await saved.json() as { id: number }
    },
    mkdir: (p: string) => ctx.post('/api/v1/files/folder', { data: { path: p }, headers: h }),
    read: async (p: string) => (await ctx.get(`/api/v1/files/content?path=${q(p)}`)).text(),
    dispose: () => ctx.dispose(),
  }
}

// editor opens the file in a new browser context, signed in, editing.
async function editor(browser: Browser, info: TestInfo, baseURL: string, user: string, folder: string, file: string, joiningId?: number) {
  const ctx = await browser.newContext({ ...(info.project.use as object), baseURL })
  const page = await ctx.newPage()
  await signIn(page, user, password)
  await signedIn(page)
  return openEditor(page, folder, file, joiningId)
}

const contentOf = (url: URL, path: string) => url.pathname === '/api/v1/files/content' && url.searchParams.get('path') === path

// An existing editor's autosave can land between the folder listing and
// the selected read. A later join accepts that change just once, by
// choosing Reload on the same document.
async function openEditor(page: Page, folder: string, file: string, joiningId?: number) {
  await page.goto('/files/all/' + encodeURIComponent(folder))
  const link = page.getByRole('link', { name: file, exact: true })
  const v = page.getByRole('dialog', { name: file })
  const edit = v.getByRole('button', { name: 'Edit', exact: true })
  let reloaded = false
  if (joiningId === undefined) {
    await link.click()
  } else {
    const read = () => page.waitForResponse((r) =>
      r.request().method() === 'GET' && contentOf(new URL(r.url()), `${folder}/${file}`), { timeout: 45_000 })
    const [opened] = await Promise.all([read(), link.click()])
    const selected = new URL(opened.url()).searchParams
    expect(selected.get('expectedFileId')).toBe(String(joiningId))
    expect(selected.get('expectedEtag')).toBeTruthy()
    if (opened.status() === 412) {
      const alert = v.getByRole('alert').filter({ hasText: 'The file changed. Reload to see the latest version.' })
      await expect(alert).toBeVisible()
      await expect(edit).toHaveCount(0)
      const [latest] = await Promise.all([read(), alert.getByRole('button', { name: 'Reload', exact: true }).click()])
      expect(latest.status()).toBe(200)
      const query = new URL(latest.url()).searchParams
      expect(query.get('expectedFileId')).toBe(String(joiningId))
      expect(query.has('expectedEtag')).toBe(false)
      reloaded = true
    } else {
      expect(opened.status()).toBe(200)
    }
    await expect(edit).toBeVisible({ timeout: 30_000 })
  }
  await edit.click()
  const cm = v.getByRole('textbox', { name: 'Typst source' })
  await expect(cm).toBeVisible()
  await expect(v.getByRole('status').filter({ hasText: /Saved|Saving/ })).toBeVisible()
  return { ctx: page.context(), page, v, cm, reloaded }
}

type Ed = Awaited<ReturnType<typeof editor>>
// text is the editor's text, without the others' caret labels drawn in it.
const text = (e: Ed) => e.cm.evaluate((el) => Array.from(el.querySelectorAll('.cm-line')).map((l) => {
  const c = l.cloneNode(true) as HTMLElement
  c.querySelectorAll('.ty-live-caret').forEach((x) => x.remove())
  return c.textContent
}).join('\n'))

// at puts the caret at the start of line n (1-based) or at the end of the
// document.
async function at(e: Ed, line: number | 'end') {
  await e.cm.click()
  const mod = process.platform === 'darwin' ? 'Meta' : 'Control'
  await e.page.keyboard.press(`${mod}+Home`)
  if (line === 'end') return e.page.keyboard.press(`${mod}+End`)
  for (let i = 1; i < line; i++) await e.page.keyboard.press('ArrowDown')
  await e.page.keyboard.press('Home')
}

async function same(eds: Ed[], must: string[]) {
  await expect.poll(async () => {
    const ts = await Promise.all(eds.map(text))
    return ts.every((t) => t === ts[0]) && must.every((m) => ts[0].includes(m))
  }, { timeout: 30_000 }).toBe(true)
  return text(eds[0])
}

const start = '= Shared\n\nFirst line.\n\nSecond line.\n\nThird line.\n'

test('two and three people edit one document at once', async ({ browser, baseURL }, info) => {
  test.skip(isPhone(info), 'carets and three windows: desktop; phones are in the next test')
  // Three windows typing at once: WebKit needs longer on a busy server.
  test.setTimeout(600_000)
  const o = await owner(baseURL!, info)
  await o.mkdir('/Live')
  const { id } = await o.put('/Live/doc.typ', start)
  const a = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ')
  const b = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ')

  // A keystroke to the other editor.
  await at(a, 3)
  const t0 = Date.now()
  await a.page.keyboard.type('Q')
  await expect.poll(() => text(b), { timeout: 10_000, intervals: [20] }).toContain('QFirst line.')
  const remote = Date.now() - t0
  console.log(`typst live: a keystroke reached the other editor in ${remote} ms`)

  // Both type at once, in different places and then at the same place.
  await at(b, 'end')
  await Promise.all([a.page.keyboard.type(' alpha beta gamma', { delay: 30 }), b.page.keyboard.type('Bob wrote this.', { delay: 30 })])
  await at(a, 5)
  await at(b, 5)
  await Promise.all([a.page.keyboard.type('[A]', { delay: 40 }), b.page.keyboard.type('[B]', { delay: 40 })])
  let t = await same([a, b], ['alpha beta gamma', 'Bob wrote this.'])
  // Typed at one place at once, the two may interleave letter by letter
  // ("[[AB]]"): every letter of both is there, once.
  await expect.poll(async () => [...(await text(a)).split('\n')[4].replace('Second line.', '')].sort().join('')).toBe('AB[[]]')

  // Each sees the other's caret, with a name.
  await expect(a.v.locator('.ty-live-caret')).toHaveCount(1)
  await expect(b.v.locator('.ty-live-caret .ty-live-name')).toHaveText(new RegExp(o.name, 'i'))
  await shot(a.page, info, 'typst-live-01-two')

  // A third joins and all three type together.
  const c = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ', id)
  await same([a, b, c], ['Bob wrote this.'])
  await at(c, 1)
  await at(a, 7)
  await at(b, 'end')
  await Promise.all([
    a.page.keyboard.type(' from A', { delay: 25 }), b.page.keyboard.type(' and B', { delay: 25 }), c.page.keyboard.type('// C was here\n', { delay: 25 }),
  ])
  t = await same([a, b, c], ['from A', 'and B', '// C was here'])
  await expect(a.v.locator('.ty-live-caret')).toHaveCount(2)
  await shot(a.page, info, 'typst-live-02-three')

  // B goes offline and types; A types meanwhile; B comes back: merged.
  await b.ctx.setOffline(true)
  await at(b, 3)
  await b.page.keyboard.type('Offline words. ')
  await at(a, 'end')
  await a.page.keyboard.type('Online words.')
  await expect(b.v.getByRole('status').filter({ hasText: 'Offline' })).toBeVisible({ timeout: 15_000 })
  await b.ctx.setOffline(false)
  t = await same([a, b, c], ['Offline words.', 'Online words.'])

  // The server writes the file, as everyone sees it.
  await expect.poll(async () => (await o.read('/Live/doc.typ')).trimEnd(), { timeout: 30_000 }).toBe(t.trimEnd())

  // C goes offline; A and B leave (the session ends and the file is
  // written); C types and comes back: its text is merged into the file.
  await c.ctx.setOffline(true)
  await a.v.getByRole('button', { name: 'View' }).click()
  await b.v.getByRole('button', { name: 'View' }).click()
  await at(c, 1)
  await c.page.keyboard.type('// Written offline after the others left\n')
  await new Promise((r) => setTimeout(r, 5000))
  await c.ctx.setOffline(false)
  await expect.poll(() => text(c), { timeout: 30_000 }).toContain('Written offline after the others left')
  await expect.poll(() => o.read('/Live/doc.typ'), { timeout: 30_000 }).toContain('Written offline after the others left')
  const file = await o.read('/Live/doc.typ')
  for (const m of ['Offline words.', 'Online words.', 'from A', 'and B']) expect(file).toContain(m)
  await shot(c.page, info, 'typst-live-03-rejoined')
  for (const e of [a, b, c]) await e.ctx.close()
  await o.dispose()
})

test('a later editor reloads the same document when an autosave wins the first read', async ({ browser, page, baseURL }, info) => {
  test.skip(isPhone(info), 'the desktop join after an autosave')
  test.setTimeout(180_000)
  const o = await owner(baseURL!, info)
  await o.mkdir('/Live')
  const { id } = await o.put('/Live/doc.typ', start)
  const a = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ')
  try {
    await signIn(page, o.name, password)
    await signedIn(page)
    // Hold only the selected read until the live service writes A's
    // change. The server itself must refuse the now stale revision.
    await page.route((url) => contentOf(url, '/Live/doc.typ'), async (route) => {
      await at(a, 'end')
      await a.page.keyboard.type('Before joining.')
      await expect.poll(() => o.read('/Live/doc.typ'), { timeout: 30_000 }).toContain('Before joining.')
      await route.continue()
    }, { times: 1 })
    const b = await openEditor(page, '/Live', 'doc.typ', id)
    expect(b.reloaded).toBe(true)
    await same([a, b], ['Before joining.'])
    await at(b, 'end')
    await b.page.keyboard.type(' After joining.')
    await same([a, b], ['Before joining. After joining.'])
  } finally {
    await a.ctx.close()
    await o.dispose()
  }
})

test('leaving the editor with typing the server does not have asks first', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const o = await owner(baseURL!, info)
  await o.mkdir('/Live')
  await o.put('/Live/doc.typ', start)
  const a = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ')
  try {
    await at(a, 'end')
    await a.ctx.setOffline(true)
    await a.page.keyboard.type('Typed offline.')
    for (const name of ['View', 'Close']) {
      await a.v.getByRole('button', { name, exact: true }).click()
      const q = a.page.getByRole('dialog', { name: 'Discard' })
      await expect(q).toBeVisible()
      await q.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(q).toBeHidden()
      expect(await text(a)).toContain('Typed offline.')
    }
    await a.ctx.setOffline(false)
    // Typed and left at once: it goes with no question.
    await at(a, 'end')
    await a.page.keyboard.type(' And back.')
    await a.v.getByRole('button', { name: 'View', exact: true }).click()
    await expect(a.cm).toHaveCount(0)
    await expect.poll(() => o.read('/Live/doc.typ'), { timeout: 30_000 }).toContain('Typed offline. And back.')
  } finally {
    await a.ctx.close()
    await o.dispose()
  }
})

test('co-editing on a phone', async ({ browser, baseURL }, info) => {
  test.skip(!isPhone(info), 'the phone layout')
  test.setTimeout(180_000)
  const o = await owner(baseURL!, info)
  await o.mkdir('/Live')
  await o.put('/Live/doc.typ', start)
  const a = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ')
  const b = await editor(browser, info, baseURL!, o.name, '/Live', 'doc.typ')
  await at(a, 3)
  await a.page.keyboard.type('Phone A. ')
  await at(b, 'end')
  await b.page.keyboard.type('Phone B.')
  await same([a, b], ['Phone A.', 'Phone B.'])
  await expect(a.v.locator('.ty-live-caret')).toHaveCount(1)
  await shot(a.page, info, 'typst-live-phone')
  await expect.poll(() => o.read('/Live/doc.typ'), { timeout: 30_000 }).toContain('Phone B.')
  for (const e of [a, b]) await e.ctx.close()
  await o.dispose()
})

