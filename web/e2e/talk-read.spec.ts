// Real encrypted messages and two browser contexts. A reply itself marks
// previous messages read, so the reader never sends a message here.
import { expect, test, type Page } from '@playwright/test'
import { pair, say } from './talkpair'

const receipt = /\/talk\/rooms\/\d+\/read$/
const note = (page: Page, text: string) => page.locator('.talk-msg').filter({ hasText: text })
const tick = (page: Page, text: string, label: 'Sent' | 'Read') =>
  note(page, text).getByRole('img', { name: label, exact: true })

// Playwright runs each context in its own foreground window. Dispatch
// the tab lifecycle transitions in the recipient's document only.
async function tab(page: Page, value: 'visible' | 'hidden') {
  await page.evaluate((v) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: v })
    document.dispatchEvent(new Event('visibilitychange'))
  }, value)
}

test('returning to a hidden conversation reports the message read without a reply', async ({ browser, baseURL }, info) => {
  const { ada, ben } = await pair(browser, baseURL!, info, 'trv')
  try {
    await expect(tick(ada.page, 'Hi', 'Read')).toBeVisible()
    const requests: number[] = []
    ben.page.on('request', (req) => {
      if (req.method() === 'PUT' && receipt.test(req.url())) requests.push(req.postDataJSON().seq)
    })
    await tab(ben.page, 'hidden')
    const text = 'Read when the conversation returns'
    await say(ada.page, info, text)
    await expect(note(ben.page, text)).toBeVisible()
    await ben.page.waitForTimeout(650)
    expect(requests).toEqual([])
    await expect(tick(ada.page, text, 'Sent')).toBeVisible()
    await tab(ben.page, 'visible')
    await expect(tick(ada.page, text, 'Read')).toBeVisible({ timeout: 8000 })
    await tab(ben.page, 'hidden')
    await tab(ben.page, 'visible')
    await ben.page.waitForTimeout(650)
    expect(requests).toHaveLength(1)
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('a transient failure reporting a read is retried at the same sequence', async ({ browser, baseURL }, info) => {
  const { ada, ben } = await pair(browser, baseURL!, info, 'trr')
  try {
    await expect(tick(ada.page, 'Hi', 'Read')).toBeVisible()
    const attempts: number[] = []
    await ben.page.route(receipt, async (route) => {
      attempts.push(route.request().postDataJSON().seq)
      if (attempts.length === 1) return route.fulfill({ status: 503, json: { title: 'Temporarily unavailable' } })
      await route.continue()
    })
    const text = 'Read after a network interruption'
    await say(ada.page, info, text)
    const bubble = note(ben.page, text)
    await expect(bubble).toBeInViewport()
    await expect.poll(() => attempts.length).toBeGreaterThan(0)
    await expect(tick(ada.page, text, 'Read')).toBeVisible({ timeout: 10_000 })
    await ben.page.waitForTimeout(750)
    const seq = Number(await bubble.getAttribute('data-seq'))
    expect(seq).toBeGreaterThan(0)
    expect(attempts).toEqual([seq, seq])
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('reading earlier messages leaves a message below the viewport unread', async ({ browser, baseURL }, info) => {
  const { ada, ben } = await pair(browser, baseURL!, info, 'trs')
  try {
    await expect(tick(ada.page, 'Hi', 'Read')).toBeVisible()
    await say(ada.page, info, Array.from({ length: 60 }, (_, i) => 'Planning note ' + i).join('\n'))
    await expect(tick(ada.page, 'Planning note 59', 'Read')).toBeVisible()
    const list = ben.page.getByRole('log', { name: 'Messages' })
    await list.evaluate((el) => { el.scrollTop = -el.scrollHeight })
    await expect(note(ben.page, 'Hi')).toBeInViewport()
    const text = 'Another message at the bottom'
    await say(ada.page, info, text)
    await expect(note(ben.page, text)).toBeAttached()
    await expect(note(ben.page, text)).not.toBeInViewport()
    await ben.page.waitForTimeout(850)
    await expect(tick(ada.page, text, 'Sent')).toBeVisible()
    await list.evaluate((el) => { el.scrollTop = 0 })
    await expect(note(ben.page, text)).toBeInViewport()
    await expect(tick(ada.page, text, 'Read')).toBeVisible()
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('looking for an older message does not read a filtered-out delivery', async ({ browser, baseURL }, info) => {
  test.skip(info.project.name.includes('phone'), 'Find in chat has a desktop toolbar button')
  const { ada, ben } = await pair(browser, baseURL!, info, 'trf')
  try {
    await expect(tick(ada.page, 'Hi', 'Read')).toBeVisible()
    await ben.page.getByRole('button', { name: 'Find in chat' }).click()
    const field = ben.page.getByRole('searchbox', { name: 'Find in chat' })
    await field.fill('Hi')
    const text = 'Another team update'
    await say(ada.page, info, text)
    await expect(tick(ada.page, text, 'Sent')).toBeVisible()
    await expect(ben.page.getByRole('listitem').filter({ hasText: text }).locator('.talk-unread')).toHaveText('1')
    await ben.page.waitForTimeout(650)
    await expect(tick(ada.page, text, 'Sent')).toBeVisible()
    await expect(note(ben.page, text)).toHaveCount(0)
    await field.press('Escape')
    await expect(note(ben.page, text)).toBeInViewport()
    await expect(tick(ada.page, text, 'Read')).toBeVisible()
    await expect(ben.page.locator('.talk-unread')).toHaveCount(0)
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('a late room list cannot erase a newer preview or its unread count', async ({ browser, baseURL }, info) => {
  test.skip(info.project.name.includes('phone'), 'The room list stays beside the open conversation on a computer')
  const { ada, ben } = await pair(browser, baseURL!, info, 'trl')
  const page = ben.page
  let release!: () => void
  let finish!: () => void
  const held = new Promise<void>((done) => { release = done })
  const checkDone = new Promise<void>((done) => { finish = done })
  try {
    await expect(tick(ada.page, 'Hi', 'Read')).toBeVisible()
    await page.getByRole('button', { name: 'Chat details' }).click()
    const mute = page.getByRole('switch', { name: 'Mute' })
    await expect(mute).toHaveAttribute('aria-checked', 'false')
    let waiting = 0
    await page.route(/\/talk\/rooms\?keysAfter=/, async (route) => {
      const response = await route.fetch()
      // The update and its stream event may each request a refresh.
      if (++waiting === 1) await held
      else await checkDone
      await route.fulfill({ response })
    })
    await mute.click()
    await expect.poll(() => waiting).toBe(1)
    await tab(page, 'hidden')
    const text = 'An unread note while updating details'
    await say(ada.page, info, text)
    const row = page.getByRole('listitem').filter({ hasText: text })
    await expect(row.locator('.talk-unread')).toHaveText('1')
    release()
    await expect(mute).toHaveAttribute('aria-checked', 'true')
    await expect(row.locator('.talk-unread')).toHaveText('1', { timeout: 2500 })
    await tab(page, 'visible')
    await expect(tick(ada.page, text, 'Read')).toBeVisible()
    await expect(row.locator('.talk-unread')).toHaveCount(0)
  } finally {
    release()
    finish()
    await page.unrouteAll({ behavior: 'wait' })
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('receipts for a burst wait for the pending read then advance to the last visible message', async ({ browser, baseURL }, info) => {
  const { ada, ben } = await pair(browser, baseURL!, info, 'trb')
  let release!: () => void
  const held = new Promise<void>((done) => { release = done })
  try {
    await expect(tick(ada.page, 'Hi', 'Read')).toBeVisible()
    const writes: number[] = []
    await ben.page.route(receipt, async (route) => {
      writes.push(route.request().postDataJSON().seq)
      await held
      await route.continue()
    })
    await say(ada.page, info, 'First of three')
    await expect.poll(() => writes.length).toBe(1)
    await say(ada.page, info, 'Middle of three')
    await say(ada.page, info, 'Last of three')
    const last = note(ben.page, 'Last of three')
    await expect(last).toBeInViewport()
    const seq = Number(await last.getAttribute('data-seq'))
    await ben.page.waitForTimeout(600)
    expect(writes).toHaveLength(1)
    release()
    await expect(tick(ada.page, 'Last of three', 'Read')).toBeVisible()
    expect(writes).toEqual([seq - 2, seq])
  } finally {
    release()
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})
