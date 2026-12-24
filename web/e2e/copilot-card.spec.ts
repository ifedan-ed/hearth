// The Copilot's confirmation card for a document, and opening what it
// made from the panel (Maintainer, 2026-11-27, on his iPhone): the card shows
// the document's text formatted (headings, bold, bullets; clipped with
// Show all), never its Markdown; Open, a citation or a toast's Show
// opened from a panel that covers the app (a phone, a narrow window)
// minimises the panel so the file is seen, and the chat is there again
// from the header's button; beside the app (desktop) the panel stays.
// Runs with the stand-in model (E2E_COPILOT_STANDIN=1), at desktop and
// phone, and on Safari's engine with E2E_WEBKIT=1 (desktop-webkit,
// iphone-webkit); the deck in Hearth Office with the office engines
// (scripts/office-engines.sh up). Screenshots c1-c6.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, editor, loaded, session } from './office-helpers'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model (E2E_COPILOT_STANDIN=1) calls the tool by name')

// optimism is the deck's Markdown as the Copilot wrote it for Maintainer.
const optimism = '# Optimism\n\n**Expecting good outcomes — and working toward them**\n\n' +
  '- **What it is:** a hopeful view of the future, not blind positivity — optimism pairs a positive outlook with realistic action\n' +
  '- **Why it matters:** linked to better wellbeing, stronger resilience under stress, and more persistent problem-solving\n' +
  '- **How it shows up:** explaining setbacks as temporary and specific rather than permanent and pervasive, and expecting effort to pay off\n' +
  '- **How to build it:** practise noticing what went well, reframe setbacks, set small achievable goals, and spend time with hopeful people\n'

// covered says whether the panel lies over the app here (a phone, or a
// window narrower than the docked layout).
async function covered(page: Page) {
  const app = await page.locator('.shell-body').boundingBox()
  const panel = await page.locator('aside.side-panel').boundingBox()
  return !!app && !!panel && panel.x < app.x + app.width - 1
}

test('copilot: a document card shows its text formatted; Open from the panel shows the file and keeps the chat', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'cd')
  await makeUser(baseURL!, name, { displayName: 'Cora Card' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await expect(panel.getByRole('heading', { name: 'How can I help?' })).toBeVisible()

  // The proposal: the text drawn as a document, not as Markdown.
  await panel.getByRole('textbox', { name: 'Ask the Copilot' }).fill(`/tool write_document ${JSON.stringify({ format: 'pptx', markdown: optimism })}`)
  await sendChat(page, panel.locator('.cp-composer'))
  const card = panel.getByRole('group', { name: 'Save Optimism.pptx (PowerPoint presentation)' })
  await expect(card).toBeVisible({ timeout: 30_000 })
  const doc = card.locator('.cp-field-doc .cp-doc-md')
  await expect(doc.getByRole('heading', { name: 'Optimism' })).toBeVisible()
  await expect(doc.locator('strong').first()).toHaveText('Expecting good outcomes — and working toward them')
  await expect(doc.locator('li')).toHaveCount(4)
  await expect(card.getByText('# Optimism')).toHaveCount(0)
  await expect(card.getByText(/\*\*What it is/)).toHaveCount(0)
  // Compact: the document's heading is a step above the card's text.
  const sizes = await doc.evaluate((d) => {
    const px = (e: Element | null) => parseFloat(getComputedStyle(e!).fontSize)
    return { h1: px(d.querySelector('h1, h2, h3')), li: px(d.querySelector('li')) }
  })
  expect(sizes.h1).toBeLessThanOrEqual(sizes.li * 1.2)
  // Clipped to a few lines, the rest behind Show all.
  const box = card.locator('.cp-doc')
  const clipped = (await box.boundingBox())!.height
  await expect(card.locator('.cp-doc-clip')).toHaveCount(1)
  await card.getByRole('button', { name: 'Show all' }).click()
  await expect(card.getByRole('button', { name: 'Show less' })).toBeVisible()
  expect((await box.boundingBox())!.height).toBeGreaterThan(clipped)
  await expect(doc.locator('li').last()).toBeInViewport()
  await shot(page, info, 'c1-card-formatted')
  await card.getByRole('button', { name: 'Show less' }).click()
  await expect(card.getByRole('button', { name: 'Show all' })).toBeVisible()

  // Confirmed: the deck is written; Open opens it.
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(panel.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible()
  await shot(page, info, 'c2-card-done')
  const a = await api(baseURL!, name, password)
  expect(JSON.stringify(await a.call('GET', '/files/list?path=%2FCopilot'))).toContain('Optimism.pptx')
  await a.dispose()
  const covering = await covered(page)
  expect(covering).toBe(isPhone(info))
  await card.getByRole('link', { name: 'Open' }).click()
  // The deck opens in Hearth Office with the engines (Files hands the
  // address on to /office/<id>), else in Files' viewer.
  const office = !!process.env.E2E_OFFICE_URL
  const opened = office ? page.locator('.office-stage') : page.getByRole('dialog', { name: 'Optimism.pptx' })
  await expect(opened).toBeVisible({ timeout: 90_000 })
  if (office) await loaded(page)
  await expect(page).toHaveURL(office ? /\/office\/\d+/ : /\/files\/all\/Copilot\/Optimism\.pptx/)
  if (covering) {
    // The panel steps aside: the file is what is seen.
    await expect(panel).toBeHidden()
    // Hearth Office has the phone's whole screen, the header with the
    // Copilot's button gone; the viewer leaves the header there.
    const button = page.getByRole('button', { name: 'Copilot', exact: true })
    if (office) await expect(button).toHaveCount(0)
    else await expect(button).toHaveAttribute('aria-expanded', 'false')
    await shot(page, info, 'c3-open-from-panel')
    // Done with the file, the header's button brings the chat back as it
    // was (an answer still being written would have gone on).
    if (office) await page.goBack()
    else await page.getByRole('dialog', { name: 'Optimism.pptx' }).getByRole('button', { name: 'Close' }).click()
    await page.getByRole('button', { name: 'Copilot', exact: true }).click()
    await expect(panel).toBeVisible()
    await expect(panel.getByRole('group', { name: 'Save Optimism.pptx (PowerPoint presentation)' }).getByText('Done', { exact: true })).toBeVisible()
    await expect(panel.locator('.cp-field-doc .cp-doc-md').getByRole('heading', { name: 'Optimism' })).toBeVisible()
    await shot(page, info, 'c4-chat-kept')
  } else {
    // Beside the app: the file opens next to the panel, which stays.
    await expect(panel).toBeVisible()
    await expect(panel.getByRole('group', { name: 'Save Optimism.pptx (PowerPoint presentation)' })).toBeVisible()
    // The file stops at the panel rather than covering it.
    const viewer = await opened.boundingBox()
    expect(viewer!.x + viewer!.width).toBeLessThanOrEqual((await panel.boundingBox())!.x + 1)
    await shot(page, info, 'c3-open-beside-panel')
  }
  expect(policy).toEqual([])
})

test('copilot: Show on a saved answer\'s toast shows the folder from a covering panel', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'the panel covers the app on a phone only')
  test.setTimeout(120_000)
  const name = unique(info, 'ct')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await panel.getByRole('textbox', { name: 'Ask the Copilot' }).fill('a rich answer please')
  await sendChat(page, panel.locator('.cp-composer'))
  await expect(panel.getByRole('heading', { name: 'A rich answer', exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(panel.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible()
  await panel.getByRole('button', { name: 'Save as' }).last().click()
  await page.getByRole('menuitem', { name: 'Markdown' }).click()
  await expect(page.getByText('Saved as /Copilot/A rich answer.md')).toBeVisible()
  await page.getByRole('button', { name: 'Show', exact: true }).click()
  await expect(panel).toBeHidden()
  await expect(page.getByRole('link', { name: 'A rich answer.md' }).first()).toBeVisible()
  await shot(page, info, 'c5-toast-show')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  await expect(panel.getByRole('heading', { name: 'A rich answer', exact: true })).toBeVisible()
})

// slideCount reads a deck's number of slides from its presentation part.
function slideCount(b: Buffer): number {
  const dir = mkdtempSync(join(tmpdir(), 'deck-e2e-'))
  try {
    writeFileSync(join(dir, 'd.pptx'), b)
    return execFileSync('unzip', ['-p', join(dir, 'd.pptx'), 'ppt/presentation.xml']).toString().split('<p:sldId ').length - 1
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

// longDeck has more points than one slide holds, a section and notes.
const longDeck = '# Optimism at work\n\n**A practical guide — for teams and leaders**\n\n' +
  Array.from({ length: 8 }, (_, i) => `- **Point ${i + 1}:** a hopeful view of the future, not blind positivity — paired with realistic action, planning and honest feedback\n`).join('') +
  '\nNotes: ask the room for one setback they reframed.\n\n## Building it\n\n### Daily\n\n- Notice what went well\n- Reframe one setback\n\n### Weekly\n\n1. Set a small goal\n2. Review it on Friday\n'

test('copilot: the deck it writes opens in Hearth Office with every slide', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engines (scripts/office-engines.sh up)')
  test.setTimeout(240_000)
  const name = unique(info, 'co')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await panel.getByRole('textbox', { name: 'Ask the Copilot' }).fill(`/tool write_document ${JSON.stringify({ format: 'pptx', markdown: longDeck })}`)
  await sendChat(page, panel.locator('.cp-composer'))
  const card = panel.getByRole('group', { name: /^Save Optimism at work\.pptx/ })
  await card.getByRole('button', { name: 'Confirm' }).click({ timeout: 30_000 })
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })
  await card.getByRole('link', { name: 'Open' }).click()
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  // The deck's own slide count, from the file Hearth wrote.
  const a = await session(baseURL!, name)
  const total = slideCount(await a.bytes('/Copilot/Optimism at work.pptx'))
  await a.ctx.dispose()
  expect(total).toBeGreaterThanOrEqual(5)
  if (!isPhone(info)) {
    // The engine counts them too ("Slide 1 of N" in its status bar), and
    // each is drawn: stepped through with Page Down, a screenshot each.
    await expect.poll(() => ed.evaluate(() => Number(document.body.innerText.match(/Slide \d+ of (\d+)/)?.[1] ?? 0)), { timeout: 30_000 }).toBe(total)
    // The keys go to the slide view: a click on its grey margin, above
    // the slide, selects nothing.
    const stage = (await page.locator('.office-stage').boundingBox())!
    await page.mouse.click(stage.x + stage.width / 2, stage.y + 200)
    for (let i = 1; i <= total; i++) {
      await shot(page, info, `c6-office-slide-${i}`)
      await page.keyboard.press('PageDown')
      await expect.poll(() => ed.evaluate(() => Number(document.body.innerText.match(/Slide (\d+) of/)?.[1] ?? 0))).toBe(Math.min(i + 1, total))
    }
  } else {
    // The phone's editor: the slide and the strip of every slide below it.
    await shot(page, info, 'c6-office-phone')
    console.log('strip', await ed.evaluate(() => [...document.querySelectorAll('[class*=thumb], [id*=thumb]')].slice(0, 8).map((e) => `${e.tagName}.${e.className}#${e.id}`).join(' | ')))
  }
})
