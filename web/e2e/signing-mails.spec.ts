// The signing mails (docs/plans/pdf-forms-rules.md, part 2): Administration,
// Signing, Mail wording changes a mail's subject and heading and previews
// it as sent; and each mail, as the server renders it, at a computer's
// and a phone's width, light and dark (as Apple Mail and Outlook on the
// Mac and iPhone draw it from its own dark palette), with its <style>
// left out (as some Gmail apps do) and inverted by the client (as Gmail's
// and Outlook.com's dark modes do with a mail that has none of its own),
// beside the plain-text mail it replaces. Pictures in
// screenshots/signing-mails.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, shot, signIn, signedIn, watchPolicy } from './helpers'

const shots = 'screenshots/signing-mails'
const kinds = ['invite', 'reminder', 'completed', 'declined', 'cancelled', 'expired', 'owner_completed', 'owner_declined', 'paper']

// The invitation as it was mailed before (plain text only), with the
// preview's sample values.
const before = `Hello Sam Okafor,

Alex Morgan asks you to sign "Service agreement".

Hello Sam,
Here is the agreement we discussed. Page 3 has the dates.

Read and sign it here:
https://hearth.example.org/sign/sample

The page sends a code to this address before it opens the document.

The request closes on 12 December 2026.

The link is yours alone; do not pass it on.

--
Hearth`

// show puts a mail's HTML on the page as a mail client's reading pane does.
async function show(page: Page, html: string, how: 'light' | 'dark' | 'nostyle' | 'inverted') {
  await page.emulateMedia({ colorScheme: how === 'dark' ? 'dark' : 'light' })
  let doc = html
  if (how === 'nostyle' || how === 'inverted') doc = doc.replace(/<style>[\s\S]*?<\/style>/, '')
  if (how === 'inverted') doc = doc.replace('</head>', '<style>html{filter:invert(1) hue-rotate(180deg);background:#fff}</style></head>')
  await page.setContent(doc)
}

test('each signing mail, light and dark, at a computer\'s and a phone\'s width, and the mail it replaces', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop' && info.project.name !== 'desktop-webkit', 'renderings are taken once per engine')
  const a = await api(baseURL!, 'admin', adminPassword())
  try {
    for (const width of [600, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await page.emulateMedia({ colorScheme: 'light' })
      await page.setContent(`<!doctype html><body style="margin:0;padding:16px;font:14px/1.5 monospace;white-space:pre-wrap;color:#242424;background:#fff">${before.replace(/&/g, '&amp;').replace(/</g, '&lt;')}</body>`)
      await page.screenshot({ path: `${shots}/${info.project.name}-${width}-invite-before.png`, fullPage: true })
      for (const kind of kinds) {
        const p = await a.call('POST', '/admin/signing/mail-preview', { kind, wording: { subject: '', heading: '' } }) as { subject: string; html: string; text: string }
        expect(p.html.length).toBeLessThan(100_000)
        for (const how of ['light', 'dark', 'nostyle', 'inverted'] as const) {
          if (how !== 'light' && kind !== 'invite' && kind !== 'owner_declined') continue
          await show(page, p.html, how)
          await expect(page.locator('h1')).toBeVisible()
          // Nothing wider than the window: no sideways scroll on a phone.
          expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
          await page.screenshot({ path: `${shots}/${info.project.name}-${width}-${kind}-${how}.png`, fullPage: true })
        }
        // The button, where there is one, reads on its colour (WCAG AA).
        await show(page, p.html, 'light')
        const button = page.locator('a', { hasText: /Review and sign|Open the signed document|View the request/ }).first()
        if (await button.count()) {
          const ratio = await button.evaluate((el) => {
            const rgb = (c: string) => c.match(/\d+/g)!.slice(0, 3).map(Number)
            const lum = (c: number[]) => { const l = c.map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }); return 0.2126 * l[0] + 0.7152 * l[1] + 0.0722 * l[2] }
            const fg = lum(rgb(getComputedStyle(el).color)), bg = lum(rgb(getComputedStyle(el.parentElement!).backgroundColor))
            return (Math.max(fg, bg) + 0.05) / (Math.min(fg, bg) + 0.05)
          })
          expect(ratio, kind).toBeGreaterThanOrEqual(4.5)
        }
      }
    }
  } finally {
    await a.dispose()
  }
})

test('Mail wording: a subject and heading changed, previewed as sent, saved, set back', async ({ page }, info) => {
  const refused = watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/signing')
  await page.getByRole('combobox', { name: /^Mail\b/ }).selectOption('invite')
  const frame = page.frameLocator('iframe[title="Mail preview"]')
  await expect(frame.getByText('Review and sign', { exact: true })).toBeVisible({ timeout: 30_000 })
  await page.getByLabel('Subject').fill('Signature needed: {document}')
  await page.getByLabel('Heading').fill('{sender} needs your signature, {signer}')
  await expect(page.locator('.sign-mail-subject')).toContainText('Signature needed: Service agreement')
  await expect(frame.getByRole('heading', { name: 'Alex Morgan needs your signature, Sam Okafor' })).toBeVisible()
  // The mail as sent, its own layout kept: the button is a cell of the
  // theme's colour.
  expect(await frame.getByText('Review and sign', { exact: true }).evaluate((a) => getComputedStyle(a.parentElement!).backgroundColor)).not.toBe('rgba(0, 0, 0, 0)')
  await page.locator('.sign-mail-preview').scrollIntoViewIfNeeded()
  await shot(page, info, 'sm01-mail-wording')
  // A placeholder not on the list is named, and the save refused.
  await page.getByLabel('Subject').fill('{password}')
  await expect(page.getByRole('alert').filter({ hasText: 'Unknown placeholder {password}' })).toBeVisible()
  await page.getByLabel('Subject').fill('Signature needed: {document}')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved')).toBeVisible()
  await page.reload()
  await page.getByRole('combobox', { name: /^Mail\b/ }).selectOption('invite')
  await expect(page.getByLabel('Subject')).toHaveValue('Signature needed: {document}')
  // Back to Hearth's own (the admin is shared by every spec).
  await page.getByLabel('Subject').fill('')
  await page.getByLabel('Heading').fill('')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved')).toBeVisible()
  expect(refused).toEqual([])
})

// The preview is to be read, not used (the owner: "shouldnt allow me to
// click it"): its button and address look as in the mail, but a press, a
// tap or Enter on them goes nowhere and opens nothing, they take no
// focus and show no hand.
test('Mail wording: the preview\'s button and address lead nowhere', async ({ page, context }, info) => {
  const refused = watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/signing')
  await page.getByRole('combobox', { name: /^Mail\b/ }).selectOption('invite')
  const frame = page.frameLocator('iframe[title="Mail preview"]')
  const button = frame.getByText('Review and sign', { exact: true })
  const address = frame.getByText(/\/sign\/sample$/)
  await expect(button).toBeVisible({ timeout: 30_000 })
  await expect(address).toBeVisible()
  // Nothing in the mail is a link, to a pointer or to a screen reader,
  // and the frame is no stop for Tab; the text is still there to read.
  await expect(frame.locator('a[href], button, input, [tabindex]')).toHaveCount(0)
  await expect(frame.getByRole('link')).toHaveCount(0)
  await expect(frame.getByRole('heading', { name: /Alex Morgan/ })).toBeVisible()
  await expect(page.locator('iframe[title="Mail preview"]')).toHaveAttribute('tabindex', '-1')
  // They look as the mail's do: the button on the theme's colour, the
  // address underlined; neither shows a hand.
  for (const el of [button, address]) expect(await el.evaluate((a) => getComputedStyle(a).cursor)).toBe('default')
  expect(await button.evaluate((a) => [getComputedStyle(a.parentElement!).backgroundColor, getComputedStyle(a).textDecorationLine])).toEqual([expect.not.stringMatching(/^rgba\(0, 0, 0, 0\)$/), 'none'])
  expect(await address.evaluate((a) => getComputedStyle(a).textDecorationLine)).toBe('underline')

  // What must not change: this page's address, the frame's, the windows.
  const opened: string[] = []
  context.on('page', (p) => opened.push(p.url()))
  const where = () => [page.url(), ...page.frames().map((f) => f.url())]
  const before = where()
  expect(before.some((u) => u.includes('/admin/signing/mail-preview'))).toBe(true)
  for (const el of [button, address]) {
    await el.click()
    if (info.project.use.hasTouch) await el.tap()
    // Enter on it, as far as focus will go: it takes none.
    await el.focus()
    expect(await el.evaluate((a) => a.ownerDocument.activeElement === a)).toBe(false)
    await page.keyboard.press('Enter')
    await el.press('Enter')
  }
  // Tab from the last field passes the mail by: nothing in it is focused.
  await page.getByLabel('Heading').focus()
  for (let i = 0; i < 3; i++) {
    await page.keyboard.press('Tab')
    expect(await button.evaluate((a) => a.ownerDocument.activeElement?.tagName ?? 'BODY')).toBe('BODY')
  }
  // Time for a navigation or a new window to show, had one begun.
  await page.waitForTimeout(500)
  expect(where()).toEqual(before)
  expect(opened).toEqual([])
  expect(context.pages()).toHaveLength(1)
  await expect(button).toBeVisible()
  await page.locator('.sign-mail-preview').scrollIntoViewIfNeeded()
  await shot(page, info, 'sm02-mail-preview-inert')
  expect(refused).toEqual([])
})
