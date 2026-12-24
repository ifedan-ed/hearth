// Presentations the Copilot makes (docs/plans/copilot-decks.md, P2 and
// P3), with the stand-in model: the card while the slides are written
// (each slide arriving in its place), after a reload in the middle, done,
// the viewer (previous, next, the keys), Save to Files and then Open in
// Office; a slide cut to fit and one not written, said on the card; a
// presentation that could not be made, in words; (P4, P5) the person's
// picture, a made picture and a figure on their slides, in the card and
// the viewer, another theme from the card, a slide written again from
// the chat and, saved, in Hearth Office (each slide shot into
// E2E_SLIDES_SHOTS when the office engines run). At desktop, phone and
// iPhone (WebKit). Screenshots dk0-dkx.
import { mkdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, hasPictures, makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, editor, loaded } from './office-helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

async function ask(page: Page, text: string) {
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
  await sendChat(page, page.locator('.cp-composer'))
}

async function noSidewaysScroll(page: Page) {
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth)).toBeLessThanOrEqual(0)
}

/** slides are the card's slide places; drawn are those with their picture loaded. */
function slides(page: Page) {
  return page.locator('.cp-deck .cp-deck-slide')
}
async function drawn(page: Page): Promise<number> {
  return page.locator('.cp-deck-thumb img').evaluateAll((imgs) => imgs.filter((i) => (i as HTMLImageElement).complete && (i as HTMLImageElement).naturalWidth > 0).length)
}

test('copilot: a presentation made slide by slide, viewed and saved', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'dk')
  await makeUser(baseURL!, name, { displayName: 'Dana Deck' })
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)

  // Slowly: slide n arrives n x 1.5 s after the outline.
  await ask(page, "Make a presentation 'slowly photosynthesis'")
  const card = page.locator('.cp-deck')
  await expect(card).toBeVisible({ timeout: 30_000 })
  await expect(slides(page)).toHaveCount(6, { timeout: 20_000 })
  await expect(page.locator('.cp-deck-waiting').first()).toBeVisible()
  await expect(card.getByRole('status')).toContainText('of 6 written')
  await shot(page, info, 'dk0-building')
  await noSidewaysScroll(page)

  // A reload in the middle: the card carries on from what is written.
  await expect(page.locator('.cp-deck-thumb img')).toHaveCount(1, { timeout: 15_000 })
  await page.reload()
  await expect(page.locator('.cp-deck')).toBeVisible({ timeout: 30_000 })
  await expect(slides(page)).toHaveCount(6, { timeout: 30_000 })
  await expect(page.locator('.cp-deck').getByRole('status')).toHaveText('6 slides', { timeout: 30_000 })
  await expect.poll(() => drawn(page), { timeout: 20_000 }).toBe(6)
  await shot(page, info, 'dk1-done')
  await noSidewaysScroll(page)

  // The viewer: a slide at full width, next and previous, the keys.
  await page.getByRole('button', { name: /^Slide 2:/ }).click()
  const viewer = page.getByRole('dialog')
  await expect(viewer.getByRole('heading')).toContainText('2 / 6')
  await expect(viewer.getByText('What to say over slide 2.')).toBeVisible()
  await shot(page, info, 'dk2-viewer')
  await viewer.getByRole('button', { name: 'Next' }).click()
  await expect(viewer.getByRole('heading')).toContainText('3 / 6')
  await page.keyboard.press('ArrowLeft')
  await expect(viewer.getByRole('heading')).toContainText('2 / 6')
  await viewer.getByRole('button', { name: 'Close' }).click()

  // Nothing in Files until Save; then Open in Office.
  const me = await api(baseURL!, name, password)
  const files = async (path: string) => (await me.call('GET', '/files/list?path=' + encodeURIComponent(path))).children as
    { id: number; path: string; isDir: boolean; size: number }[]
  const before = await files('/')
  if (before.some((f) => f.path === '/Copilot')) before.push(...await files('/Copilot'))
  expect(before.filter((f) => /\.pptx$/i.test(f.path))).toHaveLength(0)
  await card.getByRole('button', { name: 'Save to Files' }).click()
  const office = card.getByRole('link', { name: /^(Open in Office|Show in Files)$/ })
  await expect(office).toBeVisible()
  const path = '/Copilot/Stand-in- slowly photosynthesis.pptx'
  await expect(card.getByText(path, { exact: true })).toBeVisible()
  const saved = (await files('/Copilot')).filter((f) => f.path === path && !f.isDir)
  expect(saved).toHaveLength(1)
  expect(saved[0].size).toBeGreaterThan(0)
  await expect(office).toHaveAttribute('href', new RegExp(`^/(office|files/id)/${saved[0].id}$`))
  await me.dispose()
  await shot(page, info, 'dk3-saved')
  expect(policy, "no policy violations").toEqual([])
})

test('copilot: a presentation with a slide cut, one not written, and one that fails', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = unique(info, 'dkf')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  await ask(page, "Make a presentation 'always too long and fails'")
  const card = page.locator('.cp-deck').last()
  await expect(card.getByRole('status')).toHaveText('6 slides · 1 shortened to fit · 1 not written', { timeout: 30_000 })
  await expect(card.locator('.cp-deck-slide[data-trimmed]')).toHaveCount(1)
  await shot(page, info, 'dk4-cut')
  await ask(page, "Make a presentation 'no outline'")
  await expect(page.locator('.cp-deck').last().getByRole('status')).toContainText('could not be made', { timeout: 30_000 })
  await shot(page, info, 'dk5-failed')
})

test('copilot: a presentation with the person\'s picture, a made picture and a figure', async ({ page, baseURL }, info) => {
  test.skip(!(await hasPictures(baseURL!)), 'needs the picture engine (scripts/build-image-engine.sh)')
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'dkp')
  await makeUser(baseURL!, name)
  const me = await api(baseURL!, name, password)
  await me.call('POST', '/files/folder', { path: '/Garden' })
  await me.call('PUT', '/files/content?path=' + encodeURIComponent('/Garden/meadow.jpg'), readFileSync(new URL('fixtures/bg-busy.jpg', import.meta.url)))
  // Made pictures are off until a person turns them on.
  await me.call('PUT', '/me/copilot', { makePictures: true })
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PUT', '/admin/copilot/image-model', { model: 'standin-image' })
  try {
    await signIn(page, name, password)
    await signedIn(page)
    await openCopilot(page)
    await ask(page, "Make a presentation 'garden pictures' with photos in /Garden")
    const card = page.locator('.cp-deck').last()
    await expect(card.getByRole('status')).toHaveText('6 slides', { timeout: 60_000 })
    await expect.poll(() => drawn(page), { timeout: 20_000 }).toBe(6)
    await shot(page, info, 'dk6-pictures')
    await noSidewaysScroll(page)

    // The person's picture, full width in the viewer.
    await page.getByRole('button', { name: /^Slide 2:/ }).click()
    const viewer = page.getByRole('dialog')
    await expect(viewer.getByRole('heading')).toContainText('2 / 6')
    await expect.poll(() => viewer.locator('img').evaluate((i) => (i as HTMLImageElement).naturalWidth)).toBeGreaterThan(0)
    await shot(page, info, 'dk7-picture')
    await viewer.getByRole('button', { name: 'Next' }).click()
    await shot(page, info, 'dk8-made-picture')
    await viewer.getByRole('button', { name: 'Next' }).click()
    await shot(page, info, 'dk9-figure')
    await viewer.getByRole('button', { name: 'Close' }).click()

    // Another theme from the card: the slides drawn again, no model call.
    const first = card.locator('.cp-deck-thumb img').first()
    const was = await first.getAttribute('src')
    await card.getByLabel('Theme').selectOption({ label: 'Night' })
    await expect(first).not.toHaveAttribute('src', was!)
    await expect.poll(() => drawn(page), { timeout: 20_000 }).toBeGreaterThanOrEqual(6)
    await shot(page, info, 'dk10-theme')

    // A slide written again from the chat: the presentation's card is
    // shown again under the answer, slide 5 in its new kind.
    const five = await card.locator('.cp-deck-thumb img').nth(4).getAttribute('src')
    await ask(page, "Change slide 5: 'make it stats'")
    const again = page.locator('.cp-deck').last()
    await expect(page.locator('.cp-deck')).toHaveCount(2, { timeout: 30_000 })
    await expect(again.locator('.cp-deck-thumb img').nth(4)).not.toHaveAttribute('src', five!)
    await expect(card.locator('.cp-deck-thumb img').nth(4)).not.toHaveAttribute('src', five!)
    await shot(page, info, 'dk11-changed')
    await noSidewaysScroll(page)

    // Saved, it opens in Hearth Office with its pictures (when the
    // office engines run): each slide shot for a person to look at.
    await again.getByRole('button', { name: 'Save to Files' }).click()
    const office = again.getByRole('link', { name: /^(Open in Office|Show in Files)$/ })
    await expect(office).toBeVisible()
    if (process.env.E2E_OFFICE_URL && info.project.name === 'desktop') {
      await office.click()
      await loaded(page)
      await editor(page)
      await dismiss(page)
      const out = join(process.env.E2E_SLIDES_SHOTS ?? info.outputPath('slides'), 'copilot-pictures')
      mkdirSync(out, { recursive: true })
      const box = (await page.locator('.office-frame').boundingBox())!
      await page.mouse.click(box.x + 60, box.y + box.height * 0.35)
      await page.waitForTimeout(800)
      for (let i = 1; i <= 7; i++) {
        if (i > 1) {
          await page.keyboard.press('PageDown')
          await page.waitForTimeout(900)
        }
        await page.screenshot({ path: join(out, `slide-${String(i).padStart(2, '0')}.png`) })
      }
    }
  } finally {
    // A fresh sign-in: the setting asks for a recent password, and the
    // Office part may have taken longer than that.
    await admin.dispose()
    const again = await api(baseURL!, 'admin', adminPassword())
    await again.call('PUT', '/admin/copilot/image-model', { model: '' })
    await again.dispose()
    await me.dispose()
  }
  expect(policy, 'no policy violations').toEqual([])
})

test("copilot: the organisation's logo on the title slide, light and dark, in Hearth Office", async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_OFFICE_URL || info.project.name !== 'desktop', 'once, at desktop width, with the office engines')
  test.setTimeout(240_000)
  const name = unique(info, 'dkl')
  await makeUser(baseURL!, name)
  // The logo is Hearth's own mark, an SVG: drawn to PNG for the slide.
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PUT', '/theming/images/logo', readFileSync(new URL('../public/favicon.svg', import.meta.url)).toString())
  const out = join(process.env.E2E_SLIDES_SHOTS ?? info.outputPath('slides'), 'logo')
  mkdirSync(out, { recursive: true })
  try {
    await signIn(page, name, password)
    await signedIn(page)
    await openCopilot(page)
    await ask(page, "Make a presentation 'logo light'")
    const card = page.locator('.cp-deck').last()
    await expect(card.getByRole('status')).toHaveText('6 slides', { timeout: 60_000 })
    const inOffice = async (file: string) => {
      await card.getByRole('button', { name: 'Save to Files' }).click()
      await card.getByRole('link', { name: /^(Open in Office|Show in Files)$/ }).click()
      await loaded(page)
      await editor(page)
      await dismiss(page)
      await page.waitForTimeout(1000)
      await page.screenshot({ path: join(out, file) })
      await page.goBack()
      await expect(card).toBeVisible({ timeout: 30_000 })
    }
    await inOffice('title-light.png')
    await card.getByLabel('Theme').selectOption({ label: 'Night' })
    await expect(card.getByRole('button', { name: 'Save to Files' })).toBeVisible()
    await inOffice('title-dark.png')
  } finally {
    const again = await api(baseURL!, 'admin', adminPassword())
    await again.call('DELETE', '/theming/images/logo')
    await again.dispose()
    await admin.dispose()
  }
})
