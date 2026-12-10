// The Copilot's speed budgets (docs/copilot-v2.md, C7; Maintainer: "never
// slowed... keep always like this or even faster"), as tests that fail:
//
//   - the panel opens, from the click to a composer that takes typing:
//     under 300 ms the first time (its code fetched), under 100 ms once
//     its code is loaded;
//   - the first word of an answer is on screen under 400 ms after Enter,
//     with the stand-in model (no model time: this is Hearth's own
//     share, server and browser);
//   - a chat of 500 messages opens to its newest screenful under 200 ms
//     (S3b: it opens a window of its newest turns, older ones come as
//     the person scrolls up);
//   - in that chat, fully loaded, typing in the composer redraws the
//     composer alone (no React commit draws a turn or the thread) and
//     costs under a frame (16 ms) of main-thread CPU per key (Chromium's
//     trace, as Notes' typing is held; decisions.md);
//   - a streamed answer redraws the turn being written and nothing else:
//     no commit draws more than that one turn, and words arriving within
//     one frame are drawn in one commit (commits per word printed).
//
// How the figures are taken so they mean something and do not flake on
// a busy machine:
//   - Timed inside the page (performance.now()), from the click or key
//     to the frame after the change is in the document, so Playwright's
//     own round trips are not counted.
//   - Several runs; the median is held to the budget (the p90 is
//     printed). One slow run on a loaded machine does not fail the test.
//   - A calibration (shared, in budget.ts): a fixed piece of script work is timed in the same
//     page first. On a machine slower than the reference the budgets
//     stretch by the same factor, at most 3 times: a loaded CI box
//     passes, a real regression still fails. The reference is its median
//     in Chromium on Hearth's server at load 55 (2026-11-24; the server
//     is never idle), so at today's load or lighter the budgets apply
//     unstretched.
//
// The tool round trip (a search, then the first word) is printed, not
// held: it has no budget of its own yet. Runs with the stand-in model
// only (E2E_COPILOT_STANDIN=1).
import { execFileSync } from 'node:child_process'
import { expect, test, type Page } from '@playwright/test'
import { calibrate, fmt, median, REFERENCE_MS } from './budget'
import { countReactCommits, keysLessMeasuring, reactCommits } from './cpu'
import { isPhone, makeUser, nav, password, sendChat, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the speed budgets run with the stand-in model (E2E_COPILOT_STANDIN=1)')

// openPanel clicks the header's Copilot button and resolves with the
// time until the panel's composer is in the page, enabled and focused,
// and a frame has been drawn with it.
async function openPanel(page: Page): Promise<number> {
  return page.evaluate(() => new Promise<number>((resolve, reject) => {
    const button = document.querySelector<HTMLButtonElement>('header button[aria-label="Copilot"]')
    if (!button) return reject(new Error('no Copilot button in the header'))
    const ready = () => {
      const box = document.querySelector<HTMLTextAreaElement>('aside[aria-label="Copilot"] textarea[aria-label="Ask the Copilot"]')
      return !!box && !box.disabled && document.activeElement === box
    }
    let t0 = 0
    const done = () => requestAnimationFrame(() => resolve(performance.now() - t0))
    const obs = new MutationObserver(() => {
      if (ready()) {
        obs.disconnect()
        done()
      }
    })
    obs.observe(document.body, { childList: true, subtree: true, attributes: true })
    t0 = performance.now()
    button.click()
    setTimeout(() => { obs.disconnect(); reject(new Error('the panel did not open in 10 s')) }, 10_000)
  }))
}

async function closePanel(page: Page) {
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await panel.getByRole('button', { name: 'Close Copilot' }).click()
  await expect(panel).toHaveCount(0)
}

// firstWord presses Enter in the panel's composer (its text typed
// already) and resolves with the time until the answer's first words are
// on screen.
async function firstWord(page: Page, text: string): Promise<number> {
  const box = page.getByRole('complementary', { name: 'Copilot' }).getByRole('textbox', { name: 'Ask the Copilot' })
  await box.fill(text)
  await page.evaluate(() => {
    const w = window as unknown as { cpT0?: number; cpFirst?: Promise<number> }
    const before = document.querySelectorAll('aside[aria-label="Copilot"] .cp-answer .cp-md').length
    w.cpFirst = new Promise<number>((resolve) => {
      const obs = new MutationObserver(() => {
        const answers = document.querySelectorAll('aside[aria-label="Copilot"] .cp-answer .cp-md')
        if (answers.length > before && (answers[answers.length - 1].textContent ?? '').trim() !== '') {
          obs.disconnect()
          requestAnimationFrame(() => resolve(performance.now() - w.cpT0!))
        }
      })
      obs.observe(document.body, { childList: true, subtree: true, characterData: true })
    })
    // From the key or the tap that sends (on a touch screen the Send
    // button sends; Enter is a new line there).
    const aside = document.querySelector('aside[aria-label="Copilot"]')!
    const mark = () => { w.cpT0 ??= performance.now() }
    w.cpT0 = undefined
    aside.addEventListener('keydown', mark, { once: true, capture: true })
    aside.addEventListener('pointerdown', mark, { once: true, capture: true })
  })
  await sendChat(page, page.getByRole('complementary', { name: 'Copilot' }).locator('.cp-composer'))
  return page.evaluate(() => (window as unknown as { cpFirst: Promise<number> }).cpFirst)
}

test('copilot speed: the panel opens, first word, a long chat', async ({ page, browser, baseURL, browserName }, info) => {
  test.setTimeout(300_000)
  await countReactCommits(page)
  const name = unique(info, 'cv')
  await makeUser(baseURL!, name, { displayName: 'Vera Speed' })
  await signIn(page, name, password)
  await signedIn(page)
  const cal = await calibrate(page)
  const stretch = (budget: number) => budget * cal.factor
  const tag = `[${info.project.name}]`
  console.log(`${tag} calibration ${cal.ms.toFixed(1)} ms (reference ${REFERENCE_MS} ms): budgets x${cal.factor.toFixed(2)}`)

  // The first time: each run in a new browser context (nothing cached),
  // signed in as the same person. Five runs, after one not counted (the
  // first new context also pays the browser's own warm-up, not Hearth's):
  // with three, one or two slow runs decided the median. On GitHub's
  // iPhone (WebKit) one run of three had a median of 369 ms and a slowest
  // of 1.2 s, the two others 144 and 162 ms. Each counted run is as cold
  // for Hearth's code as before; the samples are printed.
  const state = await page.context().storageState()
  const first: number[] = []
  for (let i = 0; i < 6; i++) {
    const ctx = await browser.newContext({ storageState: state, viewport: page.viewportSize()!, isMobile: isPhone(info), hasTouch: isPhone(info) })
    const p = await ctx.newPage()
    await p.goto('/files/all')
    await expect(p.locator('header button[aria-label="Copilot"]')).toBeVisible()
    const ms = await openPanel(p)
    if (i > 0) first.push(ms)
    await ctx.close()
  }
  // Once loaded: open and close in the same page.
  await page.goto('/files/all')
  await expect(page.locator('header button[aria-label="Copilot"]')).toBeVisible()
  await openPanel(page)
  await closePanel(page)
  const again: number[] = []
  for (let i = 0; i < 12; i++) {
    again.push(await openPanel(page))
    await closePanel(page)
  }
  console.log(`${tag} panel opens, first time: ${fmt(first)} (${first.map(Math.round).join(', ')}); once loaded: ${fmt(again)}`)

  // First word with the stand-in: a greeting (no tool), five new chats.
  await openPanel(page)
  const words: number[] = []
  for (let i = 0; i < 5; i++) {
    words.push(await firstWord(page, 'Hello there'))
    await expect(page.getByRole('complementary', { name: 'Copilot' }).getByRole('textbox', { name: 'Ask the Copilot' })).toBeEnabled()
    await page.getByRole('complementary', { name: 'Copilot' }).getByRole('button', { name: 'New chat' }).click()
  }
  // A tool round trip: a search of the files, then the answer's first
  // word (printed, no budget).
  const tools: number[] = []
  for (let i = 0; i < 3; i++) {
    tools.push(await firstWord(page, "Find my 'report'"))
    await page.getByRole('complementary', { name: 'Copilot' }).getByRole('button', { name: 'New chat' }).click()
  }
  console.log(`${tag} first word on screen (stand-in, no tool): ${fmt(words)}; after one tool call: ${fmt(tools)}`)
  await shot(page, info, 'v1-copilot-speed-panel')
  await closePanel(page)

  // A chat of 500 messages, written straight into the test database,
  // opened from the chats list.
  const chat = execFileSync('go', ['run', './scripts/copilot-eval', 'seed-chat', '-db', process.env.TEST_DATABASE_URL!, '-user', name, '-messages', '500'],
    { cwd: '..', encoding: 'utf8', env: { ...process.env, GOTOOLCHAIN: process.env.GOTOOLCHAIN ?? 'auto' } }).trim()
  const opens: number[] = []
  for (let i = 0; i < 3; i++) {
    await page.goto('/copilot')
    // On a phone the chats list is behind the navigation's toggle.
    await expect((await nav(page, 'Chats')).locator(`a[href="/copilot/c/${chat}"]`)).toBeVisible()
    opens.push(await page.evaluate((id) => new Promise<number>((resolve, reject) => {
      const a = document.querySelector<HTMLAnchorElement>(`a[href="/copilot/c/${id}"]`)!
      const last = () => [...document.querySelectorAll('.cp-answer .cp-md')].find((e) => e.textContent?.includes('The last answer of the long chat.'))
      let t0 = 0
      const check = () => {
        const el = last()
        if (!el) return false
        const r = el.getBoundingClientRect()
        return r.bottom > 0 && r.top < innerHeight
      }
      const obs = new MutationObserver(() => {
        if (check()) {
          obs.disconnect()
          requestAnimationFrame(() => resolve(performance.now() - t0))
        }
      })
      obs.observe(document.body, { childList: true, subtree: true })
      t0 = performance.now()
      a.click()
      setTimeout(() => { obs.disconnect(); reject(new Error('the long chat did not show its newest message in 10 s')) }, 10_000)
    }), chat))
  }
  console.log(`${tag} a chat of 500 messages opens to its newest screenful: ${fmt(opens)}`)

  // Typing in the long chat with every turn loaded: scrolled to the top
  // until the first question is there (the older windows come in as the
  // person scrolls).
  const scroll = page.locator('.cp-main .cp-scroll')
  // Older turns come in above without the page moving: the turn at the
  // top stays where it was on the screen.
  const turns0 = await page.locator('.cp-turn').count()
  const anchor = await scroll.evaluate((el) => {
    el.scrollTop = 0
    const t = el.querySelector('.cp-turn')!
    t.setAttribute('data-anchor', '1')
    return t.getBoundingClientRect().top
  })
  await expect.poll(() => page.locator('.cp-turn').count()).toBeGreaterThan(turns0)
  const moved = Math.abs((await page.locator('[data-anchor="1"]').evaluate((t) => t.getBoundingClientRect().top)) - anchor)
  console.log(`${tag} older turns came in above; the turn on screen moved ${moved.toFixed(1)} px`)
  expect(moved, 'the turn on screen moved while older turns came in (px)').toBeLessThan(3)
  for (let i = 0; i < 40 && (await page.locator('.cp-bubble', { hasText: 'Question 1:' }).count()) === 0; i++) {
    await scroll.evaluate((el) => { el.scrollTop = 0 })
    await page.waitForTimeout(150)
  }
  await expect(page.locator('.cp-turn')).toHaveCount(250)
  const box = page.getByRole('textbox', { name: 'Ask the Copilot' })
  await box.focus()
  const typed = 'What changed in the stock levels?'
  const commits0 = (await reactCommits(page)).length
  let perKey: number[] = []
  const typeAll = async () => {
    for (const ch of typed) {
      await page.keyboard.type(ch)
      await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
    }
  }
  // The measuring's own cost per key is taken off, each key against a
  // Shift press just before it in the same trace (cpu.ts,
  // keysLessMeasuring: a baseline taken apart swung with the shared
  // machine's load by more than the budget).
  let base = 0
  if (browserName === 'chromium') ({ perKey, base } = await keysLessMeasuring(browser, page, typed))
  else await typeAll()
  const typingCommits = (await reactCommits(page)).slice(commits0).filter((c) => c.length > 0)
  const drewThread = typingCommits.filter((c) => c.some((n) => n === 'TurnView' || n === 'ThreadView' || n === 'LiveTurn'))
  console.log(`${tag} typing in a 500-message chat: ${typingCommits.length} commits for ${typed.length} keys, components ${[...new Set(typingCommits.flat())].join(', ')}` +
    (perKey.length ? `; main-thread CPU per key ${fmt(perKey)}, max ${Math.round(Math.max(...perKey))} ms (the measuring's own ${Math.round(base)} ms a key taken off)` : ''))
  await box.fill('')

  // A streamed answer in the long chat: only the turn being written.
  const commits1 = (await reactCommits(page)).length
  await box.fill('Tell me at length')
  await sendChat(page)
  await expect(page.getByRole('button', { name: 'Send' })).toBeVisible({ timeout: 60_000 })
  const streamCommits = (await reactCommits(page)).slice(commits1).filter((c) => c.length > 0)
  const widest = Math.max(...streamCommits.map((c) => c.filter((n) => n === 'TurnView').length))
  const streamed = 400
  console.log(`${tag} a streamed answer of ${streamed} words in a 500-message chat: ${streamCommits.length} commits (${(streamCommits.length / streamed).toFixed(2)} a word), at most ${widest} turn(s) drawn in one`)
  await shot(page, info, 'v1-copilot-speed-long-chat')

  expect(median(first), 'panel opens the first time (ms)').toBeLessThan(stretch(300))
  expect(median(again), 'panel opens once loaded (ms)').toBeLessThan(stretch(100))
  expect(median(words), 'first word on screen with the stand-in (ms)').toBeLessThan(stretch(400))
  expect(median(opens), 'a chat of 500 messages opens to its newest screenful (ms)').toBeLessThan(stretch(200))
  expect(drewThread, 'typing redrew a turn or the thread').toEqual([])
  if (perKey.length) expect(median(perKey), 'main-thread CPU per key while typing (ms)').toBeLessThan(16)
  expect(widest, 'turns drawn in one commit while an answer streams').toBeLessThanOrEqual(1)
  expect(streamCommits.length, 'commits while 400 words stream').toBeLessThanOrEqual(streamed)
})
