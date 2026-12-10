// A chat that holds still (Maintainer, 2026-12-03, on his iPhone: "talk in
// web still nonsense amateur vibrating"). Every frame is measured
// (steady.ts) while a chat with pictures opens, while its history is
// scrolled up page after page, while messages come with the person
// reading further up and at the foot, while they send one, while the
// other types, while the composer grows, and (phones) while the keyboard
// opens, pans and shuts. A message may move only as the scroll moves it,
// or once when a message is added at the foot; the header never moves;
// the composer stays inside what is seen. Desktop, phone (Chromium) and
// iPhone (WebKit). Screenshots ts-*.
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { makePng } from './png'
import { installSteady, keyboard, measure, type Report } from './steady'
import { pair, plus, say } from './talkpair'

// scrollUp scrolls the messages up by dy each frame, n frames, as a
// finger does (the history pages load on the way).
async function scrollUp(page: Page, dy: number, n: number) {
  await page.evaluate(async ({ dy, n }) => {
    const el = document.querySelector('.talk-messages')!
    for (let i = 0; i < n; i++) {
      el.scrollBy(0, -dy)
      await new Promise((r) => requestAnimationFrame(r))
    }
  }, { dy, n })
}

// still fails when a message moved unexplained in any frame.
function still(what: string, r: Report) {
  expect(r.shifts, `${what}: messages moved by themselves (${r.frames} frames)`).toEqual([])
}

// once: each message added at the foot moves the others up once, never
// back down and never twice for one message.
function once(what: string, r: Report, added: number) {
  expect(r.shifts.length, `${what}: ${JSON.stringify(r.shifts)}`).toBeLessThanOrEqual(added)
  expect(r.shifts.filter((s) => s.d > 0), `${what}: moved back down`).toEqual([])
}

// gap is how far above the composer the newest message ends.
function gap(r: Report, at: 'first' | 'last') {
  const f = r[at]!
  const newest = Object.entries(f.msgs).sort((a, b) => b[1].b - a[1].b)[0][1]
  return Math.round(f.comp!.t - newest.b)
}

test('a chat holds still: opening, history, messages coming, sending, typing, the composer', async ({ browser, baseURL }, info) => {
  test.setTimeout(300_000)
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'st')
  // Ada writes a history of two pages with two pictures in it.
  const words = 'the quick brown fox jumps over the lazy dog and runs on through the long grass until evening comes'.split(' ')
  for (let i = 1; i <= 72; i++) {
    await say(ada.page, info, `#${i} ` + words.slice(0, 3 + ((i * 7) % 18)).join(' '))
    if (i === 40 || i === 60) {
      const chooser = ada.page.waitForEvent('filechooser')
      await plus(ada.page, 'Upload from device')
      await (await chooser).setFiles([{ name: `p${i}.png`, mimeType: 'image/png', buffer: makePng(i === 40 ? 120 : 64, i === 40 ? 80 : 110) }])
      await expect(ada.page.locator('.talk-msg.pending')).toHaveCount(0, { timeout: 20_000 })
    }
  }
  await expect(ada.page.locator('.talk-msg.pending')).toHaveCount(0, { timeout: 30_000 })

  // Ben opens the chat afresh, measured from the first frame.
  await installSteady(ben.page)
  await ben.page.goto('/talk')
  const row = ben.page.getByRole('listitem').filter({ hasText: adaName })
  const open = await measure(ben.page, async () => {
    await row.click()
    await expect(ben.page.locator('.talk-msg').filter({ hasText: /#72 the quick/ })).toBeVisible()
    await expect(ben.page.locator('img.talk-pic')).toHaveCount(2, { timeout: 15_000 })
  }, 1500)
  still('opening the chat', open)
  expect(open.headMoves, 'the header moved while the chat opened').toBeLessThanOrEqual(1)
  await shot(ben.page, info, 'ts-1-open')

  // Up through the history: the older page comes in above and nothing
  // that is read moves.
  const up = await measure(ben.page, () => scrollUp(ben.page, 60, 120), 1500)
  still('scrolling up through the history', up)
  await expect(ben.page.locator('.talk-msg').filter({ hasText: /#1 the quick/ })).toBeAttached({ timeout: 15_000 })
  await shot(ben.page, info, 'ts-2-history')

  // Reading half way up while Ada writes three messages: the words read
  // stay where they are.
  await ben.page.evaluate(() => { document.querySelector('.talk-messages')!.scrollTop = -900 })
  await ben.page.waitForTimeout(300)
  const reading = await measure(ben.page, async () => {
    for (let i = 0; i < 3; i++) await say(ada.page, info, `while reading ${i}, a message long enough to take two lines on a phone`)
    await expect(ben.page.locator('.talk-msg').filter({ hasText: 'while reading 2' })).toBeAttached()
  }, 1000)
  still('messages coming while reading further up', reading)

  // Ada types: the header says so, and nothing moves.
  // (A device says it is typing at most every three seconds.)
  await ada.page.waitForTimeout(3200)
  const typing = await measure(ben.page, async () => {
    await ada.page.locator('.talk-room').getByRole('textbox', { name: 'Message' }).pressSequentially('typing')
    await expect(ben.page.locator('.talk-room-sub')).toHaveText('typing…')
  }, 500)
  expect(typing.headMoves, 'the header moved for typing').toBe(0)
  still('the other typing', typing)
  await ada.page.locator('.talk-room').getByRole('textbox', { name: 'Message' }).fill('')

  // At the foot, a message coming moves the others up once each.
  await ben.page.evaluate(() => { document.querySelector('.talk-messages')!.scrollTop = 0 })
  await ben.page.waitForTimeout(300)
  const coming = await measure(ben.page, async () => {
    for (let i = 0; i < 2; i++) {
      await say(ada.page, info, `at the foot ${i}`)
      await expect(ben.page.locator('.talk-msg').filter({ hasText: `at the foot ${i}` })).toBeVisible()
    }
  }, 800)
  once('messages coming at the foot', coming, 2)

  // The composer grows line by line: the newest message rides on it.
  const field = ben.page.locator('.talk-room').getByRole('textbox', { name: 'Message' })
  await field.focus()
  const grows = await measure(ben.page, async () => {
    for (let i = 0; i < 5; i++) {
      await field.pressSequentially(`line ${i}`)
      await field.press('Shift+Enter')
    }
  }, 500)
  expect(grows.compMoves, 'the composer did not grow').toBeGreaterThan(0)
  expect(Math.abs(gap(grows, 'last') - gap(grows, 'first')), 'the newest message parted from the composer').toBeLessThanOrEqual(1)
  expect(grows.headMoves).toBe(0)
  await shot(ben.page, info, 'ts-3-composer')

  // Sending it: the message is added once, at its size, and stays.
  const sent = await measure(ben.page, async () => {
    if (isPhone(info)) await ben.page.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).click()
    else await field.press('Enter')
    await expect(ben.page.locator('.talk-msg.mine').last()).not.toHaveClass(/pending/, { timeout: 15_000 })
  }, 800)
  once('sending', sent, 2)
  expect(sent.headMoves).toBe(0)
  await shot(ben.page, info, 'ts-4-sent')
  await ada.ctx.close()
  await ben.ctx.close()
})

test('phones: the keyboard keeps the composer in view and the chat still', async ({ browser, baseURL }, info) => {
  test.skip(!isPhone(info), 'phones')
  test.setTimeout(120_000)
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'kb')
  for (let i = 0; i < 12; i++) await say(ada.page, info, `message ${i} with a few words in it`)
  await installSteady(ben.page)
  await ben.page.goto('/talk')
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'message 11' })).toBeVisible()
  const field = ben.page.locator('.talk-room').getByRole('textbox', { name: 'Message' })
  await field.focus()
  // What is seen ends at the composer's foot, and the header starts it.
  const fits = async (what: string) => {
    const r = await ben.page.evaluate(() => {
      const c = document.querySelector('.talk-composer')!.getBoundingClientRect()
      const h = document.querySelector('.talk-room-head')!.getBoundingClientRect()
      const vv = window.visualViewport!
      return { comp: Math.round(c.bottom), head: Math.round(h.top), top: Math.round(vv.offsetTop), bottom: Math.round(vv.offsetTop + vv.height) }
    })
    expect(Math.abs(r.comp - r.bottom), `${what}: the composer ends at ${r.comp}, what is seen at ${r.bottom}`).toBeLessThanOrEqual(1)
    expect(Math.abs(r.head - r.top), `${what}: the header starts at ${r.head}, what is seen at ${r.top}`).toBeLessThanOrEqual(1)
  }
  // The keyboard opens (300 px), then Safari pans what is seen down by
  // steps to show the field, as it does.
  const opening = await measure(ben.page, async () => {
    await keyboard(ben.page, 300)
    await ben.page.waitForTimeout(200)
    await fits('keyboard open')
    for (const pan of [100, 200, 300]) {
      await keyboard(ben.page, 300, pan)
      await ben.page.waitForTimeout(150)
      await fits(`panned ${pan}`)
    }
  }, 800)
  // The chat moves with what is seen and nothing in it moves by itself;
  // after the last pan nothing is written again (no loop).
  still('the keyboard opening', opening)
  const quiet = await measure(ben.page, () => ben.page.waitForTimeout(600), 0)
  expect(quiet.writes, 'the page kept rewriting the keyboard properties').toBe(0)
  expect(quiet.appMoves, 'the chat kept moving with no keyboard change').toBe(0)
  await shot(ben.page, info, 'ts-5-keyboard')
  const closing = await measure(ben.page, () => keyboard(ben.page, 0), 800)
  still('the keyboard shutting', closing)
  await fits('keyboard shut')
  // A keyboard told only through --kb (as the phone audit simulates one)
  // is cleared too.
  const foot = await ben.page.evaluate(async () => {
    document.documentElement.style.setProperty('--kb', '300px')
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    const b = document.querySelector('.talk-composer')!.getBoundingClientRect().bottom
    document.documentElement.style.removeProperty('--kb')
    return Math.round(innerHeight - b)
  })
  expect(foot, 'the composer clears a keyboard told through --kb').toBeGreaterThanOrEqual(300)
  await ada.ctx.close()
  await ben.ctx.close()
})
