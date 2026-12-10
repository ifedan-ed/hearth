// The Copilot and pictures (docs/copilot-v2.md, "S5b and S4e as built"),
// with the stand-in model: a figure drawn in the chat (light and dark), a
// picture looked at by a model that sees pictures, an SVG drawn on its
// card before the yes, a crop confirmed, a picture made by the image
// model an admin chose, and the admins' setting. At desktop, phone and
// iPhone (WebKit). Screenshots q0-qx.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, hasPictures, makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

// A 160 x 120 PNG.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAKAAAAB4CAIAAAD6wG44AAABIUlEQVR4nOzRMRGAQBAEwYE6/yF6qbdx3xvMCuip76m3dGXnvO0dYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAAQMGDBgwYMCAbwf+BwDQgQRTCKoXpAAAAABJRU5ErkJggg==', 'base64')

async function ask(page: Page, text: string) {
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
  await sendChat(page, page.locator('.cp-composer'))
}

// free: the turn has ended and the composer can send again.
async function free(page: Page) {
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible({ timeout: 30_000 })
}

// loaded: a picture in the chat has been fetched and drawn.
async function loaded(page: Page, img: ReturnType<Page['locator']>) {
  await expect(img).toBeVisible({ timeout: 30_000 })
  // Pictures load lazily, as they come into view; the chat may draw the
  // turn again meanwhile, so the whole check is retried.
  await expect(async () => {
    await img.scrollIntoViewIfNeeded({ timeout: 2_000 })
    expect(await img.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBeGreaterThan(0)
  }).toPass({ timeout: 20_000 })
}

async function noSidewaysScroll(page: Page) {
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth)).toBeLessThanOrEqual(0)
}

test('copilot: figures, pictures, an SVG card and the image model', async ({ page, baseURL }, info) => {
  test.skip(!(await hasPictures(baseURL!)), 'needs the picture engine (scripts/build-image-engine.sh)')
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'pic')
  await makeUser(baseURL!, name, { displayName: 'Pia Pictures' })
  const me = await api(baseURL!, name, password)
  await me.call('POST', '/files/folder', { path: '/Photos' })
  // The large stand-in, which sees pictures, is one people may choose;
  // made pictures are on for this person (off by default).
  const boss = await api(baseURL!, 'admin', adminPassword())
  await boss.call('PUT', '/admin/copilot/people-models', { models: ['standin-large'], imageModels: [] })
  await boss.dispose()
  await me.call('PUT', '/me/copilot', { model: 'standin-large', makePictures: true })
  await me.call('PUT', '/files/content?path=' + encodeURIComponent('/Photos/cat.png'), png)
  await me.dispose()
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    const view = await admin.call('PUT', '/admin/copilot/image-model', { model: 'standin-image' }) as { imageModel: string; imageModels: string[] }
    expect(view.imageModel).toBe('standin-image')
    expect(view.imageModels).toEqual(['standin-image'])
    await signIn(page, name, password)
    await signedIn(page)
    await openCopilot(page)
    const log = page.getByRole('log')

    // A figure, drawn as a picture beside the answer.
    await ask(page, 'draw a chart of visits')
    const fig = log.locator('.cp-picture[data-kind="figure"] img').first()
    await loaded(page, fig)
    await expect(fig).toHaveAttribute('alt', 'A bar chart of visits by month, highest in March.')
    await free(page)
    await shot(page, info, 'q0-copilot-figure')

    // A picture of hers, looked at by a model that sees pictures.
    await ask(page, 'look at /Photos/cat.png')
    await expect(log.getByText(/I see 1 picture/)).toBeVisible({ timeout: 30_000 })
    await free(page)

    // An SVG: the card draws it before the yes; written after it.
    await ask(page, 'draw an svg /Photos/sketch.svg')
    const svgCard = log.locator('.cp-action[data-tool="write_svg"]')
    await loaded(page, svgCard.locator('.cp-svg-drawing img'))
    await expect(svgCard.getByText('/Photos/sketch.svg')).toBeVisible()
    await shot(page, info, 'q1-copilot-svg-card')
    await svgCard.getByRole('button', { name: 'Confirm' }).click()
    await expect(svgCard.getByText('Done', { exact: true })).toBeVisible()
    await free(page)

    // A crop to a copy, after the yes.
    await ask(page, 'crop /Photos/cat.png')
    const crop = log.getByRole('group', { name: 'Edit cat.png' })
    await expect(crop.getByText('a copy: /Photos/cat (edited).png')).toBeVisible({ timeout: 30_000 })
    await shot(page, info, 'q2-copilot-crop-card')
    await crop.getByRole('button', { name: 'Confirm' }).click()
    await expect(crop.getByText('Done', { exact: true })).toBeVisible()
    await free(page)

    // A picture made by the image model.
    await ask(page, "generate an image of 'a lighthouse'")
    const made = log.locator('.cp-picture[data-kind="generated"] img')
    await loaded(page, made)
    await free(page)
    await noSidewaysScroll(page)
    await shot(page, info, 'q3-copilot-generated')

    // Pressed, it opens in the picture viewer: full size, Save to Files,
    // Download under its name, and its own address in a new tab.
    await made.click()
    const viewer = page.getByRole('dialog', { name: 'a lighthouse' })
    await expect(viewer.locator('img')).toBeVisible()
    const opened = viewer.getByRole('link', { name: 'Open in new tab' })
    await expect(opened).toHaveAttribute('target', '_blank')
    const href = await opened.getAttribute('href')
    const res = await page.request.get(href!)
    expect([res.status(), res.headers()['content-type'], res.headers()['x-content-type-options']]).toEqual([200, 'image/png', 'nosniff'])
    await expect(viewer.getByRole('link', { name: 'Download' })).toHaveAttribute('href', /download=true/)
    await shot(page, info, 'q3b-copilot-picture-viewer')
    await viewer.getByRole('button', { name: 'Full size' }).click()
    await expect(viewer.getByRole('button', { name: 'Fit' })).toBeVisible()
    await viewer.getByRole('button', { name: 'Save to Files' }).click()
    await expect(page.getByText(/^Saved as \/Copilot\/a lighthouse/)).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(viewer).toHaveCount(0)

    // Dark: a figure drawn now comes in its dark version.
    await page.emulateMedia({ colorScheme: 'dark' })
    await ask(page, 'draw a chart of visits')
    const darkFig = log.locator('.cp-picture[data-kind="figure"] img').last()
    await expect(darkFig).toHaveAttribute('src', /theme=dark/, { timeout: 30_000 })
    await loaded(page, darkFig)
    await free(page)
    await shot(page, info, 'q4-copilot-figure-dark')
    // A figure opens the same way (the newest: pressing one far up scrolls
    // the chat there, and it no longer follows new answers, as a person's
    // own scrolling does).
    await darkFig.click()
    await expect(page.getByRole('dialog').locator('img')).toBeVisible()
    await shot(page, info, 'q4b-copilot-figure-viewer-dark')
    await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await page.emulateMedia({ colorScheme: 'light' })

    const mine = await api(baseURL!, name, password)
    const files = JSON.stringify(await mine.call('GET', '/files/list?path=' + encodeURIComponent('/Photos')))
    await mine.dispose()
    expect(files).toContain('sketch.svg')
    expect(files).toContain('cat (edited).png')
    expect(policy).toEqual([])
  } finally {
    await admin.call('PUT', '/admin/copilot/image-model', { model: '' })
    await admin.dispose()
  }
})

// An SVG the Copilot writes as a file (create_file, as models often do):
// its card shows the drawing, never its code, pressed it opens larger,
// and once written Open opens the file in Files' viewer, not as a folder.
test('copilot: an SVG file written shows its drawing, and Open opens the file', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'svgf')
  await makeUser(baseURL!, name, { displayName: 'Sam Svg' })
  const me = await api(baseURL!, name, password)
  await me.call('POST', '/files/folder', { path: '/Diagrams' })
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  const log = page.getByRole('log')

  await ask(page, 'save the file /Diagrams/Oxygen-delivery.svg')
  const card = log.locator('.cp-action[data-tool="create_file"]')
  await loaded(page, card.locator('.cp-svg-drawing img'))
  // The drawing, not its code: no text of the SVG anywhere on the card.
  await expect(card).not.toContainText('<svg')
  await expect(card).not.toContainText('circle')
  await expect(card.getByText('Oxygen-delivery.svg', { exact: true })).toBeVisible()
  await noSidewaysScroll(page)
  await shot(page, info, 'q5-copilot-svg-file-card')

  // Pressed, it opens in the picture viewer.
  await card.getByRole('button', { name: 'Open the drawing' }).click()
  const big = page.getByRole('dialog', { name: 'Drawing' })
  await expect(big.locator('img')).toBeVisible()
  await shot(page, info, 'q5b-copilot-svg-file-viewer')
  await big.getByRole('button', { name: 'Close' }).click()
  await expect(big).toHaveCount(0)

  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible()
  await free(page)
  await expect(card.locator('.cp-svg-drawing img')).toBeVisible()
  await shot(page, info, 'q5c-copilot-svg-file-done')

  // Open: the file in its viewer over its folder, never "not a folder".
  await card.getByRole('link', { name: 'Open' }).click()
  await expect(page.getByRole('dialog', { name: 'Oxygen-delivery.svg' })).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText('That is not a folder')).toHaveCount(0)
  await shot(page, info, 'q5d-copilot-svg-file-open')
  expect(policy).toEqual([])
})
