// Reading higher up while an answer is written (Thread.tsx, "Scrolling"):
// with the stand-in model writing a long answer, the person scrolls up
// mid-stream and the thread stays where they put it, words still
// arriving below; "Jump to latest" shows, and pressed, takes them to the
// bottom and the thread follows the words again. A question sent goes to
// its answer once.
import { expect, test, type Page } from '@playwright/test'
import { makeUser, password, sendChat, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stream runs with the stand-in model (E2E_COPILOT_STANDIN=1)')

// gap is how far the thread is from its bottom; top its scroll position.
const where = (page: Page) => page.locator('.cp-main .cp-scroll').evaluate((el) => ({
  top: el.scrollTop,
  gap: el.scrollHeight - el.scrollTop - el.clientHeight,
  room: el.scrollHeight - el.clientHeight,
}))

const written = async (page: Page) => ((await page.locator('.cp-main .cp-turn').last().locator('.cp-md').textContent()) ?? '').length

test('copilot scroll: reading up mid-stream stays put; Jump to latest follows again', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const name = unique(info, 'csc')
  await makeUser(baseURL!, name, { displayName: 'Wren Scroll' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/copilot')
  const main = page.locator('.cp-main')
  const box = main.getByRole('textbox', { name: 'Ask the Copilot' })
  const jump = main.getByRole('button', { name: 'Jump to latest' })

  // Two long answers first, so the thread is taller than the screen.
  for (let i = 0; i < 2; i++) {
    await expect(box).toBeEnabled()
    await box.fill('Tell me at length')
    await sendChat(page)
    await expect(main.locator('.cp-answer-tools')).toHaveCount(i + 1, { timeout: 30_000 })
  }

  // The third: sending goes to it, and the thread follows while at the bottom.
  await box.fill('Tell me at length')
  await sendChat(page)
  await expect(main.locator('.cp-turn').last().locator('.cp-md')).toContainText('keeps writing')
  await expect.poll(async () => (await where(page)).gap).toBeLessThanOrEqual(40)
  expect((await where(page)).room, 'the thread scrolls').toBeGreaterThan(300)

  // Up mid-stream: a wheel on desktop; on phones the wheel event the
  // listeners see first, then the move itself.
  const thread = main.locator('.cp-scroll')
  if (info.project.name === 'desktop') {
    const b = (await thread.boundingBox())!
    await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2)
    await page.mouse.wheel(0, -300)
  } else {
    await thread.evaluate((el) => {
      el.dispatchEvent(new WheelEvent('wheel', { deltaY: -300, bubbles: true }))
      el.scrollTop -= 300
    })
  }
  await expect.poll(async () => (await where(page)).gap).toBeGreaterThan(200)
  const held = (await where(page)).top
  const before = await written(page)
  await expect(jump).toBeVisible()
  await page.waitForTimeout(1500)
  expect(await written(page), 'the answer is still being written').toBeGreaterThan(before)
  expect(Math.abs((await where(page)).top - held), 'the thread stayed where the person put it').toBeLessThanOrEqual(1)
  await shot(page, info, 'csc-1-reading-up')

  // Jump to latest: at the bottom, and following again as words arrive.
  await jump.click()
  await expect(jump).toBeHidden()
  const after = await written(page)
  await page.waitForTimeout(1000)
  expect(await written(page), 'still being written after the jump').toBeGreaterThan(after)
  expect((await where(page)).gap, 'following the newest words').toBeLessThanOrEqual(40)
  await shot(page, info, 'csc-2-following')
  await expect(main.locator('.cp-answer-tools')).toHaveCount(3, { timeout: 30_000 })
  await expect(jump).toBeHidden()
})
