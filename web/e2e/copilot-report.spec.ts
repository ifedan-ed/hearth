// Reports the Copilot makes (docs/plans/copilot-decks.md, P6), with the
// stand-in model: the card while the sections are written, after a reload
// in the middle, done, Save to Files and then Open in Office, where the
// report is shot page by page (E2E_REPORTS_SHOTS) when the office engines
// run; and the reports' corpus (internal/reports/reportstest, written by
// REPORTS_CORPUS_OUT=... go test ./internal/reports/docx, E2E_REPORTS_DIR)
// with its tables, figures, pictures, quote and references opened in Hearth
// Office and shot. At desktop, phone and iPhone (WebKit). Screenshots rp0-rpx.
import { mkdirSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, editor, loaded, session } from './office-helpers'

async function ask(page: Page, text: string) {
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
  await sendChat(page, page.locator('.cp-composer'))
}

async function noSidewaysScroll(page: Page) {
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth)).toBeLessThanOrEqual(0)
}

/** pages shoots an open Office document page by page into folder. */
async function pages(page: Page, info: TestInfo, folder: string, count: number) {
  const out = join(process.env.E2E_REPORTS_SHOTS ?? info.outputPath('reports'), info.project.name, folder)
  mkdirSync(out, { recursive: true })
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2)
  await page.keyboard.press('Control+Home')
  await page.waitForTimeout(1000)
  for (let i = 1; i <= count; i++) {
    if (i > 1) {
      await page.keyboard.press('PageDown')
      await page.waitForTimeout(900)
    }
    await page.screenshot({ path: join(out, `page-${String(i).padStart(2, '0')}.png`) })
  }
}

test('copilot: a report made section by section, saved and opened in Office', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'rp')
  await makeUser(baseURL!, name, { displayName: 'Rae Report' })
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)

  // Slowly: section n arrives n x 1.5 s after the outline.
  await ask(page, "Write a report on 'slowly honeybees'")
  const card = page.locator('.cp-deck')
  await expect(card).toBeVisible({ timeout: 30_000 })
  await expect(card.locator('.cp-report-section')).toHaveCount(4, { timeout: 20_000 })
  await expect(card.locator('.cp-report-waiting').first()).toBeVisible()
  await expect(card.getByRole('status')).toContainText('of 4 written')
  await shot(page, info, 'rp0-building')
  await noSidewaysScroll(page)

  // A reload in the middle: the card carries on.
  await expect(card.locator('.cp-report-section[data-ready]')).not.toHaveCount(0, { timeout: 15_000 })
  await page.reload()
  const again = page.locator('.cp-deck')
  await expect(again.getByRole('status')).toHaveText('4 sections', { timeout: 40_000 })
  await expect(again.locator('.cp-report-section[data-ready]')).toHaveCount(4)
  await expect(again.getByText('1 table').first()).toBeVisible()
  await shot(page, info, 'rp1-done')
  await noSidewaysScroll(page)

  // Nothing in Files until Save; then Open in Office.
  await again.getByRole('button', { name: 'Save to Files' }).click()
  const office = again.getByRole('link', { name: /^(Open in Office|Show in Files)$/ })
  await expect(office).toBeVisible()
  await expect(again.getByText(/\.docx$/)).toBeVisible()
  await shot(page, info, 'rp2-saved')
  // Hearth's own pages hold to the policy; the office editor's frame is
  // the engine's (WebKit reports its inline styles), so it is checked
  // before the editor opens.
  expect(policy, 'no policy violations').toEqual([])
  if (process.env.E2E_OFFICE_URL) {
    await office.click()
    await loaded(page)
    await editor(page)
    await dismiss(page)
    await pages(page, info, 'copilot', 3)
  }
})

test("reports: the corpus opens in Hearth Office, every page in its place", async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_OFFICE_URL || !process.env.E2E_REPORTS_DIR, 'with the office engines and the corpus (E2E_REPORTS_DIR)')
  test.setTimeout(240_000)
  const name = unique(info, 'rpc')
  await makeUser(baseURL!, name)
  const me = await session(baseURL!, name)
  try {
    // The corpus, and any report a real model wrote put beside it
    // (model-*.docx): every one opened and shot.
    const names = readdirSync(process.env.E2E_REPORTS_DIR!).filter((f) => f.endsWith('.docx') && f !== 'short.docx').map((f) => f.replace(/\.docx$/, ''))
    await signIn(page, name, password)
    await signedIn(page)
    for (const file of names) {
      const { id } = await me.put(`/${file}.docx`, readFileSync(join(process.env.E2E_REPORTS_DIR!, `${file}.docx`)))
      await page.goto(`/office/${id}`)
      await loaded(page)
      await editor(page)
      await dismiss(page)
      await pages(page, info, file, file === 'full' ? 6 : 2)
    }
  } finally {
    await me.ctx.dispose()
  }
})

test('copilot: an infographic made section by section, shown and saved', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'ig')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)

  await ask(page, "Make an infographic 'slowly honeybees'")
  const card = page.locator('.cp-deck')
  await expect(card.locator('.cp-report-section')).toHaveCount(4, { timeout: 30_000 })
  await expect(card.getByRole('status')).toContainText('of 4 written')
  await shot(page, info, 'ig0-building')
  await noSidewaysScroll(page)

  await expect(card.getByRole('status')).toHaveText('4 sections', { timeout: 40_000 })
  const poster = card.locator('.cp-poster img')
  await expect.poll(() => poster.evaluate((i) => (i as HTMLImageElement).complete && (i as HTMLImageElement).naturalWidth), { timeout: 20_000 }).toBeGreaterThan(0)
  await shot(page, info, 'ig1-done')
  await noSidewaysScroll(page)
  const out = join(process.env.E2E_REPORTS_SHOTS ?? info.outputPath('reports'), info.project.name)
  mkdirSync(out, { recursive: true })
  await poster.screenshot({ path: join(out, 'infographic-in-card.png') })

  await card.getByRole('button', { name: 'Save to Files' }).click()
  await expect(card.getByRole('link', { name: 'Show in Files' })).toBeVisible()
  await shot(page, info, 'ig2-saved')
  expect(policy, 'no policy violations').toEqual([])
})
