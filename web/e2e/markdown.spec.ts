// Markdown files in Files: opened formatted (tables, code, task lists,
// footnotes, a picture beside the file), edited as text with a preview,
// saved as a version, a change made meanwhile kept; read-only shares and
// public links shown formatted without Edit; a hostile file that runs
// nothing and fetches nothing from elsewhere; a 1 MB file drawn without
// freezing the page. Desktop and phone width, light and dark.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, placeShare, watchPolicy } from './helpers'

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
    },
    mkdir: (path: string) => ctx.post('/api/v1/files/folder', { data: { path }, headers: h }),
    read: async (path: string) => (await ctx.get(`/api/v1/files/content?path=${q(path)}`)).text(),
    versions: async (path: string) => ((await (await ctx.get(`/api/v1/files/versions?path=${q(path)}`)).json()).versions ?? []) as unknown[],
    list: async (path: string) => ((await (await ctx.get(`/api/v1/files/list?path=${q(path)}`)).json()).children ?? []) as { name: string; path: string }[],
    share: async (body: Record<string, unknown>) => {
      const res = await ctx.post('/api/v1/shares', { data: body, headers: h })
      expect(res.status(), await res.text()).toBe(201)
      return (await res.json()) as { id: number; token: string }
    },
    dispose: () => ctx.dispose(),
  }
}

// The sample: everything a README has, and one line too long for a phone.
const sample = `# Field guide

A short guide with **bold**, *emphasis*, \`code\` and a [link to the notes](notes.md).

## Checklist

- [x] Pack the tent
- [ ] Buy water
- [ ] Check the forecast

## Kit

| Item | Weight | Notes on the item that make this column wide |
|:-----|-------:|----------------------------------------------|
| Tent | 2.1 kg | Two-person, with the long poles from the old one |
| Stove | 0.4 kg | Needs a gas canister |

| Day | From | To | Distance | Climb | Water | Camp | Weather |
|-----|------|----|----------|-------|-------|------|---------|
| 1 | Trailhead | Lakeside | 14 km | 600 m | Lake | Lakeside_North_Campground | Sunny |

\`\`\`sh
curl -fsS https://example.org/forecast/a/very/long/path/that/does/not/fit/on/a/phone/screen/at/all.json | jq .
\`\`\`

> Leave no trace.[^1]

![The camp](img/photo.png)

![Tracker](https://tracker.example/pixel.gif)

[^1]: The seven principles.
`

// Every request a page makes to anywhere but Hearth.
function watchElsewhere(page: Page, baseURL: string) {
  const out: string[] = []
  page.on('request', (r) => {
    const u = r.url()
    if (!u.startsWith(baseURL) && !u.startsWith('data:') && !u.startsWith('blob:')) out.push(u)
  })
  return out
}

// watchPage is the shared policy watch (helpers' watchPolicy: every
// Content-Security-Policy or Trusted Types complaint, except Playwright's
// own screenshot stylesheet in Safari's engine, left out by its mark) plus
// what a Markdown file must never cause either: a page error of any kind
// and a script dialog. A watch of its own here once counted that
// screenshot stylesheet as Hearth's, so every screenshot failed the test
// on WebKit (2026-12-05).
function watchPage(page: Page) {
  const bad = watchPolicy(page)
  // Policy errors are in the list already (watchPolicy); every other one too.
  page.on('pageerror', (e) => { if (!/Trusted|Content Security/i.test(e.message)) bad.push(e.message) })
  page.on('dialog', (d) => { bad.push('dialog: ' + d.message()); void d.dismiss() })
  return bad
}

async function openFile(page: Page, folder: string, name: string) {
  await page.goto('/files/all/' + folder.split('/').filter(Boolean).map(encodeURIComponent).join('/'))
  await page.getByRole('button', { name, exact: true }).click()
  const dialog = page.getByRole('dialog', { name })
  await expect(dialog.locator('.md[data-state="done"]')).toBeVisible()
  return dialog
}

// noPageScroll: the page itself never scrolls sideways; wide tables and
// code scroll inside their own frames.
async function noPageScroll(page: Page) {
  const w = await page.evaluate(() => ({ doc: document.documentElement.scrollWidth, win: document.documentElement.clientWidth }))
  expect(w.doc).toBeLessThanOrEqual(w.win)
  const paper = await page.locator('.md-paper').first().evaluate((e) => e.getBoundingClientRect().right)
  expect(paper).toBeLessThanOrEqual(w.win + 1)
}

test('a Markdown file opens formatted, is edited, saved and versioned', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = await person(baseURL!, info, 'md')
  await a.mkdir('/Trip')
  await a.mkdir('/Trip/img')
  await a.put('/Trip/img/photo.png', photo)
  await a.put('/Trip/guide.md', sample)
  await a.put('/Trip/notes.md', '# Notes\n\nBring a map.')
  const elsewhere = watchElsewhere(page, baseURL!)
  const bad = watchPage(page)
  await signIn(page, a.name, password)
  await signedIn(page)

  const v = await openFile(page, '/Trip', 'guide.md')
  await expect(v.getByRole('heading', { level: 1, name: 'Field guide' })).toBeVisible()
  await expect(v.getByRole('table').first()).toContainText('Two-person')
  await expect(v.getByRole('checkbox')).toHaveCount(3)
  await expect(v.getByRole('checkbox').first()).toBeChecked()
  await expect(v.locator('pre code')).toContainText('curl -fsS')
  await expect(v.locator('.md-footnotes')).toContainText('The seven principles.')
  // The picture beside the file, through Files with the person's rights.
  const pic = v.getByRole('img', { name: 'The camp' })
  await pic.scrollIntoViewIfNeeded()
  await expect.poll(() => pic.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(640)
  // The remote one is a link, never loaded.
  await expect(v.locator('a.md-remote')).toContainText('tracker.example')
  await noPageScroll(page)
  if (isPhone(info)) {
    // On a phone the wide table and the code scroll inside themselves.
    expect(await v.locator('.md-table').last().evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(true)
    expect(await v.locator('pre').evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(true)
  }
  await v.locator('.md-stage').evaluate((e) => e.scrollTo(0, 0))
  await shot(page, info, 'md-01-view')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'md-02-view-dark')
  // The wide table scrolled sideways inside its frame.
  await v.locator('.md-table').last().evaluate((e) => { e.scrollIntoView(); e.scrollLeft = 400 })
  await shot(page, info, 'md-03-view-dark-table')
  await page.emulateMedia({ colorScheme: 'light' })

  // Edit: the text itself, unchanged until typed in.
  await v.getByRole('button', { name: 'Edit' }).click()
  const source = v.getByRole('textbox', { name: 'Markdown' })
  await expect(source).toHaveValue(sample)
  await expect(v.getByRole('button', { name: 'Save' })).toBeDisabled()
  await source.fill(sample.replace('- [ ] Buy water', '- [x] Buy water').replace('Leave no trace.', 'Leave no trace, ever.'))
  if (isPhone(info)) {
    await v.getByRole('tab', { name: 'Preview' }).click()
  }
  await expect(v.getByRole('article', { name: 'Preview' })).toContainText('Leave no trace, ever.')
  await shot(page, info, 'md-04-edit')
  if (isPhone(info)) await v.getByRole('tab', { name: 'Write' }).click()
  const saved = page.waitForResponse((r) => r.url().includes('/api/v1/files/content') && r.request().method() === 'PUT')
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+s' : 'Control+s')
  expect((await saved).status()).toBe(200)
  await expect(v.getByRole('button', { name: 'Save' })).toBeDisabled()
  await v.getByRole('button', { name: 'View' }).click()
  await expect(v.locator('blockquote')).toContainText('Leave no trace, ever.')
  await expect(v.getByRole('checkbox').nth(1)).toBeChecked()
  // Only what was typed changed; the old text is a version.
  expect(await a.read('/Trip/guide.md')).toBe(sample.replace('- [ ] Buy water', '- [x] Buy water').replace('Leave no trace.', 'Leave no trace, ever.'))
  expect((await a.versions('/Trip/guide.md')).length).toBeGreaterThanOrEqual(1)

  // A link to a file beside it opens that file here.
  await v.getByRole('link', { name: 'link to the notes' }).click()
  await expect(page.getByRole('dialog', { name: 'notes.md' }).getByRole('heading', { name: 'Notes' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Unsaved changes are asked about before they are dropped.
  await openFile(page, '/Trip', 'guide.md')
  await page.getByRole('button', { name: 'Edit' }).click()
  await page.getByRole('textbox', { name: 'Markdown' }).fill('changed')
  await page.getByRole('dialog', { name: 'guide.md' }).getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('dialog', { name: 'Discard changes' })).toBeVisible()
  await page.getByRole('dialog', { name: 'Discard changes' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByRole('textbox', { name: 'Markdown' })).toHaveValue('changed')

  expect(elsewhere).toEqual([])
  expect(bad).toEqual([])
  await a.dispose()
})

test('a change made meanwhile is never lost', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = await person(baseURL!, info, 'mdc')
  await a.put('/plan.md', '# Plan\n\nDay one.\n')
  await signIn(page, a.name, password)
  await signedIn(page)
  const conflictOnce = async (mine = '# Plan\n\nMine.\n') => {
    const v = await openFile(page, '/', 'plan.md')
    await v.getByRole('button', { name: 'Edit' }).click()
    await v.getByRole('textbox', { name: 'Markdown' }).fill(mine)
    // Someone else saves first.
    await a.put('/plan.md', '# Plan\n\nTheirs.\n')
    await v.getByRole('button', { name: 'Save' }).click()
    await expect(v.getByRole('alert')).toContainText('The file changed meanwhile')
    return v
  }

  // Keep both: mine goes beside it, theirs stays.
  let v = await conflictOnce()
  await shot(page, info, 'md-05-conflict')
  await v.getByRole('button', { name: 'Keep both' }).click()
  await expect(page.getByRole('dialog', { name: 'plan (2).md' })).toBeVisible()
  expect(await a.read('/plan.md')).toBe('# Plan\n\nTheirs.\n')
  expect(await a.read('/plan (2).md')).toBe('# Plan\n\nMine.\n')
  await page.keyboard.press('Escape')

  // Replace: mine wins, theirs is a version.
  v = await conflictOnce()
  await v.getByRole('button', { name: 'Replace' }).click()
  await expect(v.getByRole('alert')).toHaveCount(0)
  expect(await a.read('/plan.md')).toBe('# Plan\n\nMine.\n')

  // Discard mine: theirs comes into the editor.
  v = await conflictOnce('# Plan\n\nMine again.\n')
  await v.getByRole('button', { name: 'Discard mine' }).click()
  await expect(v.getByRole('textbox', { name: 'Markdown' })).toHaveValue('# Plan\n\nTheirs.\n')
  expect(await a.read('/plan.md')).toBe('# Plan\n\nTheirs.\n')
  await a.dispose()
})

test('read-only shares and public links show it formatted, without Edit', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const owner = await person(baseURL!, info, 'mdo')
  const reader = await person(baseURL!, info, 'mdr')
  await owner.mkdir('/Shared')
  await owner.mkdir('/Shared/img')
  await owner.put('/Shared/img/photo.png', photo)
  await owner.put('/Shared/guide.md', sample)
  const toReader = await owner.share({ path: '/Shared', type: 'user', withId: reader.id, permissions: 1 })
  await placeShare(baseURL!, reader.name, toReader.id)
  const link = await owner.share({ path: '/Shared', type: 'link', permissions: 1 })
  const single = await owner.share({ path: '/Shared/guide.md', type: 'link', permissions: 1 })
  const bad = watchPage(page)

  await signIn(page, reader.name, password)
  await signedIn(page)
  const where = (await reader.list('/')).find((c) => c.name === 'Shared')!.path
  const v = await openFile(page, where, 'guide.md')
  await expect(v.getByRole('heading', { level: 1, name: 'Field guide' })).toBeVisible()
  await expect(v.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await expect.poll(() => v.getByRole('img', { name: 'The camp' }).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(640)
  await shot(page, info, 'md-06-read-only-share')

  // A public folder: the picture comes through the link.
  await page.context().clearCookies()
  await page.goto('/s/' + link.token)
  await page.getByRole('button', { name: /guide\.md/ }).click()
  const pub = page.getByRole('dialog', { name: 'guide.md' })
  await expect(pub.getByRole('heading', { level: 1, name: 'Field guide' })).toBeVisible()
  await expect(pub.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await expect.poll(() => pub.getByRole('img', { name: 'The camp' }).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(640)
  // The visible window only: a full-page capture of the link's viewer
  // never settled in Chromium (its body is a fixed layer).
  await page.screenshot({ path: `screenshots/${info.project.name}/md-07-public-folder.png`, timeout: 20_000 })
  // A file shared alone: formatted, its neighbours out of reach.
  await page.goto('/s/' + single.token)
  await expect(page.locator('.pub-md').getByRole('heading', { level: 1, name: 'Field guide' })).toBeVisible()
  await expect(page.locator('.pub-md').getByRole('img')).toHaveCount(0)
  await shot(page, info, 'md-08-public-file')
  expect(bad).toEqual([])
  await owner.dispose()
  await reader.dispose()
})

// The hostile file: every trick from the unit suite's list that a browser
// would act on, opened for real.
const hostile = `# Hostile

<script>window.pwned = 1</script>

<img src="x" onerror="window.pwned = 2">

<IMG SRC=x OnErRoR=window.pwned=3>

<svg onload="window.pwned=4"><script>window.pwned=5</script></svg>

<math><mtext><table><mglyph><style><img src=x onerror=window.pwned=6></style></mglyph></table></mtext></math>

<iframe src="https://evil.example/frame"></iframe>

<object data="https://evil.example/o.swf"></object><embed src="https://evil.example/e">

<form action="https://evil.example/f"><input name="pw"><button>Send</button></form>

<style>body { display: none }</style>

<div style="position:fixed;inset:0;background:red">overlay</div>

<link rel="stylesheet" href="https://evil.example/x.css">

<meta http-equiv="refresh" content="0;url=https://evil.example/">

<base href="https://evil.example/">

<a href="javascript:window.pwned=7">js link</a> [md js](javascript:window.pwned=8) <a href="java&#x09;script:window.pwned=9">tab js</a>

<details open ontoggle="window.pwned=10">toggle</details>

<!--><script>window.pwned=11</script>-->

<scr<script>ipt>window.pwned=12</script>

![remote](https://tracker.example/pixel.gif) <img src="https://tracker.example/p2.png"> <img srcset="https://tracker.example/x.png 1x">

![svg data](data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9ImFsZXJ0KDEpIj48L3N2Zz4=)

<video poster="https://evil.example/p.png" src="https://evil.example/v.mp4"></video>

Still readable.
`

test('a hostile file runs nothing and fetches nothing from elsewhere', async ({ page, baseURL }, info) => {
  const a = await person(baseURL!, info, 'mdh')
  await a.put('/hostile.md', hostile)
  const elsewhere = watchElsewhere(page, baseURL!)
  const bad = watchPage(page)
  await signIn(page, a.name, password)
  await signedIn(page)
  const v = await openFile(page, '/', 'hostile.md')
  await expect(v.getByText('Still readable.')).toBeVisible()
  await v.getByText('js link').click()
  await v.getByText('md js').click()
  await v.getByText('toggle').first().click()
  await page.waitForTimeout(500)
  expect(await page.evaluate(() => (window as unknown as { pwned?: number }).pwned)).toBeUndefined()
  expect(await v.locator('.md').locator('script, iframe, object, embed, form, input:not([type=checkbox]), style, link, meta, base, svg:not(a.md-remote svg), video, [style]').count()).toBe(0)
  // Only the one picture path in the file ("x"), from Files; never from
  // elsewhere, never with a handler.
  for (const src of await v.locator('.md img').evaluateAll((l) => l.map((i) => i.getAttribute('src')))) expect(src).toMatch(/^\/api\/v1\/files\/content\?path=/)
  await expect(page.locator('body')).toBeVisible()
  await shot(page, info, 'md-09-hostile')
  expect(elsewhere).toEqual([])
  expect(bad).toEqual([])
  await a.dispose()
})

test('speed: a 1 MB file is drawn without freezing the page', async ({ page, baseURL }, info) => {
  const a = await person(baseURL!, info, 'mds')
  const part = '## Section\n\nSome *emphasis* and **bold** text with a [link](https://example.org) and `code`. Lorem ipsum dolor sit amet, consectetur adipiscing elit.\n\n- item one\n- item two\n  - nested\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```js\nconst x = 1\n```\n\n> quote\n\n'
  let big = '# Big file\n\n'
  while (big.length < 1024 * 1024) big += part
  await a.put('/big.md', big)
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto('/files')
  const T = Date.now(); const lap = (s: string) => console.log(`[${info.project.name}] lap ${s} ${Date.now() - T}`)
  await page.evaluate(() => {
    const w = window as unknown as { longest: number; longTasks: number; gap: number }
    w.longest = 0
    w.longTasks = 0
    w.gap = 0
    if (PerformanceObserver.supportedEntryTypes.includes('longtask')) {
      new PerformanceObserver((l) => {
        for (const e of l.getEntries()) {
          w.longest = Math.max(w.longest, e.duration)
          w.longTasks++
        }
      }).observe({ type: 'longtask' })
    }
    let last = performance.now()
    const tick = () => { const now = performance.now(); w.gap = Math.max(w.gap, now - last); last = now; setTimeout(tick, 10) }
    setTimeout(tick, 10)
  })
  const t0 = Date.now()
  await page.getByRole('button', { name: 'big.md', exact: true }).click()
  const v = page.getByRole('dialog', { name: 'big.md' })
  lap('clicked')
  await expect(v.getByRole('heading', { level: 1, name: 'Big file' })).toBeVisible()
  const first = Date.now() - t0
  // Waited for without layout: a visibility check makes the browser lay
  // out the whole file each time it asks, which is not what a reader does.
  await page.waitForFunction(() => document.querySelector('.md[data-state="done"]'), undefined, { polling: 250, timeout: 30_000 })
  const done = Date.now() - t0
  lap('done')
  // The page answers while the file is drawn: a scroll goes through.
  await v.locator('.md-stage').evaluate((e) => e.scrollTo(0, 5000))
  lap('scrolled')
  const { longest, longTasks, gap } = await page.evaluate(() => {
    const w = window as unknown as { longest: number; longTasks: number; gap: number }
    return { longest: w.longest, longTasks: w.longTasks, gap: w.gap }
  })
  lap('read')
  const sections = await v.locator('h2').count()
  lap('counted')
  info.annotations.push({ type: 'speed', description: `1 MB: first part ${first} ms, all ${done} ms, longest task ${Math.round(longest)} ms, ${longTasks} long tasks, ${sections} sections` })
  console.log(`[${info.project.name}] 1 MB Markdown: first part ${first} ms, all drawn ${done} ms, longest task ${Math.round(longest)} ms, long tasks ${longTasks}, gap ${Math.round(gap)}`)
  expect(sections).toBeGreaterThan(4000)
  expect(longest).toBeLessThan(200)
  await a.dispose()
  lap('end')
})
