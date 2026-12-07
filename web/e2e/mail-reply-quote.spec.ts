// The quote in a reply or forward shows the message formatted, as the
// reader does (docs/design.md, "Mail: signatures and the composer"): a
// message whose HTML came labelled text/plain (a marketing sender's whole
// document, with a <style> and a web picture) is quoted as HTML, never as
// markup; its styles stay out of the composer; its web picture is drawn
// without being fetched; a multipart/alternative message is quoted from
// its HTML part. Messages come through the throwaway Dovecot
// (MAIL_TEST_DOVECOT=1); desktop, phone and WebKit on an iPhone.
import { expect, test, type Page } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot, message, openMail, row, smtpDeliver } from './mail'

// A 2x2 red PNG: a picture the composer can show (data: pictures are local).
const PNG = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAEklEQVR4nGP4z8DAwMDAxMDAAAAeBAH/2ctZ4QAAAABJRU5ErkJggg=='

const DOCUMENT = '<!DOCTYPE html><html><head><style>* { box-sizing: content-box !important; } body { margin: 77px !important; }</style></head>'
  + '<body><div data-block="image"><div style="padding:16px 32px;text-align:center">'
  + '<img src="https://d1.cloudfront.example/logo.png" alt="Sender logo" width="120" height="40"></div></div>'
  + '<p>We are sorry: please ignore our email from Friday.</p></body></html>'

/** A message whose HTML shows a picture of its own (cid:), as mail apps send one. */
function related(o: { from: string, to: string, subject: string }) {
  return [`From: "Sender News" <${o.from}>`, `To: <${o.to}>`, `Subject: ${o.subject}`, `Date: ${new Date().toUTCString()}`,
    `Message-ID: <${Date.now()}.cid@example.org>`, 'MIME-Version: 1.0', 'Content-Type: multipart/related; boundary="r1"', '',
    '--r1', 'Content-Type: text/html; charset=utf-8', '', '<p>Our <i>new</i> logo:</p><p><img src="cid:logo@x" alt="logo" width="20" height="20"></p>',
    '--r1', 'Content-Type: image/png; name="logo.png"', 'Content-Transfer-Encoding: base64', 'Content-ID: <logo@x>', 'Content-Disposition: inline; filename="logo.png"', '',
    PNG.split(',')[1], '--r1--', ''].join('\n')
}

async function setup(page: Page, baseURL: string, info: Parameters<typeof unique>[0]) {
  test.setTimeout(150_000)
  const who = unique(info, 'rq')
  await makeUser(baseURL, who, { displayName: 'Quote Reader' })
  const to = `${who}-a@dovecot.test`
  await connectDovecot(baseURL, who, password, [to])
  const mark = unique(info, 'm')
  const from = 'news@sender.example'
  await smtpDeliver([
    // HTML labelled text/plain, the only part.
    { to, from, raw: message({ from, fromName: 'Sender News', to, subject: `Sorry ${mark}`, text: DOCUMENT }) },
    // A picture inside the message (multipart/related, cid:).
    { to, from, raw: related({ from, to, subject: `Inline ${mark}` }) },
    // An ordinary multipart/alternative message.
    { to, from, raw: message({ from, fromName: 'Sender News', to, subject: `Rich ${mark}`, text: 'Plain version only.',
      html: `<p>The <b>rich</b> version.</p><p><img src="${PNG}" alt="dot" width="20" height="20"></p>` }) },
  ])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  return mark
}

/** Open a message and answer it; the composer's quote block. */
async function answer(page: Page, subject: string, kind: 'Reply' | 'Forward') {
  await row(page, subject).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await reader.getByRole('button', { name: kind, exact: true }).last().click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  const quote = compose.getByRole('textbox', { name: 'Message' }).locator('.hearth-quote')
  await expect(quote).toBeVisible()
  return { compose, quote }
}

async function discard(page: Page, compose: ReturnType<Page['getByRole']>, info: Parameters<typeof isPhone>[0]) {
  await compose.getByRole('button', { name: 'Discard' }).click()
  await expect(compose).toBeHidden()
  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
}

test('a reply and a forward quote the message formatted, never as markup', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const mark = await setup(page, baseURL!, info)
  await expect(row(page, `Sorry ${mark}`)).toBeVisible({ timeout: 30_000 })
  const margin = await page.evaluate(() => getComputedStyle(document.body).margin)

  for (const kind of ['Reply', 'Forward'] as const) {
    const { compose, quote } = await answer(page, `Sorry ${mark}`, kind)
    await expect(quote).toContainText('please ignore our email from Friday')
    await expect(quote).not.toContainText('<!DOCTYPE')
    await expect(quote).not.toContainText('box-sizing')
    // The web picture is a picture in the quote, drawn as its frame, not fetched.
    const img = quote.locator('.mail-pic-web img')
    await expect(img).toHaveCount(1)
    await expect(img).toHaveAttribute('alt', 'Sender logo')
    expect(await img.evaluate((el: HTMLImageElement) => el.getAttribute('src'))).toBeNull()
    // The message's own styles reached nothing.
    expect(await page.evaluate(() => getComputedStyle(document.body).margin)).toBe(margin)
    await shot(page, info, `reply-quote-${kind.toLowerCase()}-html-in-text`)
    await discard(page, compose, info)
  }

  // A picture of the message's own: shown in the quote from its part, sent again inline.
  {
    await expect(row(page, `Inline ${mark}`)).toBeVisible()
    const { compose, quote } = await answer(page, `Inline ${mark}`, 'Reply')
    const logo = quote.locator('.mail-pic img')
    await expect(logo).toHaveAttribute('src', /^blob:/)
    await expect.poll(() => logo.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBe(2)
    // Not a file chip: it travels inside the message.
    await expect(compose.getByText('logo.png')).toHaveCount(0)
    await shot(page, info, 'reply-quote-inline-picture')
    await discard(page, compose, info)
  }

  // multipart/alternative: the HTML part, its picture shown.
  const { compose, quote } = await answer(page, `Rich ${mark}`, 'Reply')
  await expect(quote.locator('strong, b')).toHaveText('rich')
  await expect(quote).not.toContainText('Plain version only')
  const dot = quote.locator('.mail-pic img')
  await expect(dot).toHaveCount(1)
  await expect.poll(() => dot.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBe(2)
  await shot(page, info, 'reply-quote-multipart')
  await discard(page, compose, info)
  expect(policy).toEqual([])
})
