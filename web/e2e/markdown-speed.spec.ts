// A 1 MB Markdown file in Files is drawn without freezing the page
// (ui/markdown, MarkdownDocument): the first part at once, the rest in
// slices, a scroll answered while it draws.
//
// A file of its own because it runs without Playwright's trace (a trace
// setting can only be the whole file's): the trace snapshots the page
// before and after each step, and a 1 MB file drawn is a very large
// page. In Safari's engine each snapshot held the page for about 11 s (a
// 10 ms timer did not tick that long), so the test ran past its minute
// (full run at 59b28a1c) though the file was drawn in 2 to 5 s; without
// the trace the whole test takes 3.5 s there. In Chromium the snapshots
// stalled the page 0.8 s against 0.1 s without, inside what the test
// measures.
import { expect, test } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique, uploadFile } from './helpers'

test.use({ trace: 'off' })

test('speed: a 1 MB file is drawn without freezing the page', async ({ page, baseURL }, info) => {
  const name = unique(info, 'mds')
  await makeUser(baseURL!, name)
  const part = '## Section\n\nSome *emphasis* and **bold** text with a [link](https://example.org) and `code`. Lorem ipsum dolor sit amet, consectetur adipiscing elit.\n\n- item one\n- item two\n  - nested\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```js\nconst x = 1\n```\n\n> quote\n\n'
  let big = '# Big file\n\n'
  while (big.length < 1024 * 1024) big += part
  await uploadFile(baseURL!, name, '/big.md', Buffer.from(big))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files')
  // The longest task, where the engine reports long tasks (Chromium):
  // Safari's engine has no Long Tasks API, so there it is not measured
  // and the test says so rather than passing on a zero.
  const measured = await page.evaluate(() => {
    const w = window as unknown as { longest: number; longTasks: number }
    w.longest = 0
    w.longTasks = 0
    if (!PerformanceObserver.supportedEntryTypes.includes('longtask')) return false
    new PerformanceObserver((l) => {
      for (const e of l.getEntries()) {
        w.longest = Math.max(w.longest, e.duration)
        w.longTasks++
      }
    }).observe({ type: 'longtask' })
    return true
  })
  const t0 = Date.now()
  await page.getByRole('button', { name: 'big.md', exact: true }).click()
  const v = page.getByRole('dialog', { name: 'big.md' })
  await expect(v.getByRole('heading', { level: 1, name: 'Big file' })).toBeVisible()
  const first = Date.now() - t0
  // Waited for without layout: a visibility check makes the browser lay
  // out the whole file each time it asks, which is not what a reader does.
  await page.waitForFunction(() => document.querySelector('.md[data-state="done"]'), undefined, { polling: 250, timeout: 30_000 })
  const done = Date.now() - t0
  // The page answers while the file is drawn: a scroll goes through.
  await v.locator('.md-stage').evaluate((e) => e.scrollTo(0, 5000))
  const { longest, longTasks } = await page.evaluate(() => {
    const w = window as unknown as { longest: number; longTasks: number }
    return { longest: w.longest, longTasks: w.longTasks }
  })
  const sections = await v.locator('h2').count()
  const tasks = measured ? `longest task ${Math.round(longest)} ms, ${longTasks} long tasks` : 'long tasks not measured (no Long Tasks API in this engine)'
  info.annotations.push({ type: 'speed', description: `1 MB: first part ${first} ms, all ${done} ms, ${tasks}, ${sections} sections` })
  console.log(`[${info.project.name}] 1 MB Markdown: first part ${first} ms, all drawn ${done} ms, ${tasks}`)
  expect(sections).toBeGreaterThan(4000)
  if (measured) expect(longest).toBeLessThan(200)
})
