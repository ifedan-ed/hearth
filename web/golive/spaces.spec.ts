// Real Spaces library and Office conversion, using only two disposable
// ordinary accounts. The team's owner controls this space. There is no
// directory search, invitation, public link or mount in personal Files.
import { readFileSync } from 'node:fs'
import { expect, test as base, type Locator, type Page } from '@playwright/test'
import { watchPolicy } from '../e2e/helpers'
import { makePdf } from '../e2e/pdfgen'

import { account } from './account'

// Fixture teardown has its own time allowance even if a preview times out.
// Deleting this run's private team removes its space and libraries too.
type Team = { owner: Awaited<ReturnType<typeof account>>; id: number }
const test = base.extend<{ privateTeam: Team }>({
  privateTeam: async ({ page, baseURL }, use, info) => {
    const owner = await account(page, new URL(baseURL!).origin, process.env.GOLIVE_A!)
    const name = `Document check ${info.project.name} ${Date.now().toString(36)}`
    const { team } = await owner.call('POST', '/teams', { name })
    if (team?.name !== name || !Number.isSafeInteger(team.id) || team.role !== 'owner') {
      throw new Error('Expected a new private team owned by the temporary account')
    }
    try {
      await use({ owner, id: team.id })
    } finally {
      await owner.call('DELETE', '/teams/' + team.id)
    }
  },
})

test.skip(process.env.GOLIVE_SPACES !== '1', 'requires GOLIVE_SPACES=1 and two temporary accounts')
test.use({ trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US' })

// A blank PDF.js canvas is already visible while its page loads. The
// approved DOCX also has a sunset picture, absent from its replacement.
async function printed(canvas: Locator, picture = false) {
  await expect(canvas).toBeInViewport({ timeout: 60_000 })
  await expect.poll(() => canvas.evaluate((el, withPicture) => {
    if (!(el instanceof HTMLCanvasElement) || !el.width || !el.height) return false
    const sample = document.createElement('canvas')
    sample.width = 320
    sample.height = 400
    try {
      const ctx = sample.getContext('2d')!
      ctx.drawImage(el, 0, 0, 320, 400)
      const pixels = ctx.getImageData(0, 0, 320, 400).data
      let paper = 0, ink = 0, colour = 0
      for (let i = 0; i < pixels.length; i += 4) {
        if (pixels[i + 3] < 220) continue
        const r = pixels[i], g = pixels[i + 1], b = pixels[i + 2]
        if (r > 235 && g > 235 && b > 235) paper++
        if (r < 180 && g < 180 && b < 180) ink++
        if (Math.abs(r - g) > 40) colour++
      }
      return paper > 1000 && ink > 6 && (!withPicture || colour > 600)
    } finally {
      sample.width = sample.height = 0
    }
  }, picture), { message: 'the approved document is painted' }).toBe(true)
}

type Document = { name: string; id: number; bytes: Buffer; tag?: string }

async function read(page: Page, library: string, doc: Document) {
  const row = page.getByRole('grid', { name: 'Files' }).getByRole('button', { name: doc.name, exact: true })
  const office = doc.name.endsWith('.docx')
  const endpoint = '/api/v1' + library + '/content'
  const selected = (url: URL) => url.origin === new URL(page.url()).origin && url.pathname === endpoint &&
    url.searchParams.get('path') === '/' + doc.name && url.searchParams.get('expectedFileId') === String(doc.id) &&
    url.searchParams.get('expectedEtag') === (doc.tag ?? null)
  await expect(row).toBeVisible()
  const response = page.waitForResponse(r => new URL(r.url()).pathname === endpoint && r.request().method() === 'GET', { timeout: 60_000 })
  await row.click()
  const dialog = page.getByRole('dialog', { name: doc.name, exact: true })
  await expect(dialog).toBeVisible()
  const opened = await response
  const preview = new URL(opened.url())
  expect(opened.status()).toBe(200)
  expect(selected(preview) && !preview.searchParams.has('download')).toBe(true)
  expect(preview.searchParams.get('asPdf')).toBe(office ? '1' : null)
  if (doc.name.endsWith('.txt')) {
    const text = dialog.getByRole('region', { name: 'Document text' })
    await expect(text).toBeVisible()
    expect(await text.textContent() === doc.bytes.toString()).toBe(true)
    await expect(text.locator('strong')).toHaveCount(0)
  } else {
    await printed(dialog.locator('canvas[data-page="1"]'), office)
    if (!office) {
      // The pending PDF has only one page.
      await dialog.getByRole('button', { name: 'Next page' }).click()
      await expect(dialog.getByRole('textbox', { name: 'Page number' })).toHaveValue('2')
      await printed(dialog.locator('canvas[data-page="2"]'))
    }
  }
  const href = await dialog.getByRole('link', { name: 'Download' }).getAttribute('href')
  const download = new URL(href!, page.url())
  expect(selected(download) && download.searchParams.get('download') === '1' && !download.searchParams.has('asPdf')).toBe(true)
  const original = await page.request.get(download.href, { maxRedirects: 0 }).catch(() => { throw new Error('Document download failed') })
  expect(original.status()).toBe(200)
  expect((await original.body()).equals(doc.bytes), 'downloaded bytes belong to the selected revision').toBe(true)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
}

test('Spaces opens PDF, DOCX and text and keeps pending replacements out of the reader', async ({ privateTeam, browser, page, baseURL }, info) => {
  const { owner, id } = privateTeam
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const context = await browser.newContext({ baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, locale: 'en-US' })
  try {
    const reader = await context.newPage()
    const member = await account(reader, new URL(baseURL!).origin, process.env.GOLIVE_B!)
    expect(member.id !== owner.id).toBe(true)
    const policies = [watchPolicy(page), watchPolicy(reader)]
    let scriptErrors = 0
    for (const p of [page, reader]) p.on('pageerror', () => { scriptErrors++ })
    const space = await owner.call('GET', '/space-of-team/' + id)
    expect(space.teamId === id && space.kind === 'team' && space.level === 'full').toBe(true)
    const root = '/spaces/' + space.id
    const lib = await owner.call('POST', root + '/libraries', { title: 'Review', showInFiles: false, contentApproval: true })
    expect(lib.spaceId === space.id && lib.level === 'full' && lib.contentApproval && !lib.showInFiles).toBe(true)
    const library = root + '/libraries/' + lib.id
    const address = '/spaces/' + space.slug + '/libraries/' + lib.id
    const upload = (name: string) => library + '/content?path=' + encodeURIComponent('/' + name)
    const fixture = (name: string) => readFileSync(new URL('../e2e/fixtures/' + name, import.meta.url))
    const samples = [
      { name: 'Brief.pdf', bytes: fixture('doc.pdf'), draft: makePdf([{ w: 360, h: 420, lines: ['Pending draft'] }]) },
      { name: 'Report.docx', bytes: fixture('office/picture.docx'), draft: fixture('references/zotero-word.docx') },
      { name: 'Terms.txt', bytes: Buffer.from('Approved terms ✓\n<strong>Read first</strong>'), draft: Buffer.from('Pending terms') },
    ]
    const approved: Document[] = []
    for (const { name, bytes } of samples) {
      const file = await owner.call('PUT', upload(name), bytes)
      expect(file.approval).toBe('approved')
      expect(!!file.reviewEtag).toBe(true)
      approved.push({ name, bytes, id: file.id, tag: file.reviewEtag })
    }
    await page.goto(address)
    for (const file of approved) await test.step('Owner opens ' + file.name, () => read(page, library, file))

    // Keep approval requests entirely within the two temporary accounts.
    // Change the contributor's access before opening their browser view.
    const grant = (level: 'edit' | 'read') => owner.call('PUT', root + '/permissions', {
      object: { kind: 'space', id: space.id },
      grants: [{ kind: 'user', id: owner.id, level: 'full' }, { kind: 'user', id: member.id, level }],
    })
    await grant('edit')
    const pending: Document[] = []
    for (const [i, { name, draft }] of samples.entries()) {
      const next = await member.call('PUT', upload(name), draft)
      expect(next.id === approved[i].id && !!next.reviewEtag && next.reviewEtag !== approved[i].tag).toBe(true)
      expect(next.approval).toBe('pending')
      pending.push({ name, bytes: draft, id: next.id, tag: next.reviewEtag })
    }
    await grant('read')
    await page.reload()
    await test.step('Owner can review pending text', () => read(page, library, pending.find(d => d.name.endsWith('.txt'))!))
    const folder = await member.call('GET', library + '?path=/')
    expect(folder.library.level).toBe('read')
    expect(folder.items.length).toBe(approved.length)
    await reader.goto(address)
    for (const { name, bytes, id } of approved) {
      const item = folder.items.find((d: { id: number }) => d.id === id)
      expect(item?.size === bytes.length && !item.reviewEtag, 'reader metadata is for the approved document').toBe(true)
      await test.step('Reader opens approved ' + name, () => read(reader, library, { name, bytes, id }))
    }
    expect(policies.flat().length).toBe(0)
    expect(scriptErrors).toBe(0)
  } finally {
    await context.close()
  }
})
