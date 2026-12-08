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
    // Plain text only, to two people (Reply all is offered).
    { to, from, raw: message({ from, fromName: 'Sender News', to, subject: `Plain ${mark}`, text: 'A plain line.\n\nIts second paragraph.',
      headers: { Cc: 'Other Reader <other@sender.example>' } }) },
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

/** Where the caret is in the composer's text: the top-level block it is in, and whether the text has the focus. */
const caret = (page: Page) => page.evaluate(() => {
  const area = document.querySelector('.mail-compose .mail-editor-area')!
  const sel = getSelection()!
  let node: Node | null = sel.anchorNode
  while (node && node.parentNode !== area) node = node.parentNode
  const block = node as HTMLElement | null
  const at = sel.rangeCount ? sel.getRangeAt(0).getBoundingClientRect() : null
  const line = block?.getBoundingClientRect()
  return {
    focused: document.activeElement === area,
    collapsed: sel.isCollapsed,
    index: block ? Array.from(area.children).indexOf(block) : -1,
    tag: block?.tagName ?? '',
    text: block?.textContent ?? '',
    // The caret's own box where the engine gives one, else its line's.
    top: at && at.height ? at.top : line?.top ?? -1,
    bottom: at && at.height ? at.bottom : line?.bottom ?? -1,
  }
})

// Maintainer, 2026-12-08, Safari on an iPhone: a reply opened with the caret
// on the "On ... wrote:" line, so what he typed joined it. An answer
// opens on an empty line of its own at the very top, one blank line above
// the signature (when it goes above) and the quoted message, with the
// caret in it and in view above the keyboard.
test('an answer opens on an empty first line with the caret in it; typing never joins the quote', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const mark = await setup(page, baseURL!, info)
  await expect(row(page, `Plain ${mark}`)).toBeVisible({ timeout: 30_000 })
  const cases = [
    { subject: `Rich ${mark}`, kind: 'Reply', line: /^On .+, Sender News wrote:$/ },
    { subject: `Plain ${mark}`, kind: 'Reply', line: /^On .+, Sender News wrote:$/ },
    { subject: `Plain ${mark}`, kind: 'Reply all', line: /^On .+, Sender News wrote:$/ },
    { subject: `Rich ${mark}`, kind: 'Forward', line: /^-+ Forwarded message -+/ },
  ] as const
  for (const c of cases) {
    const name = `${c.kind} ${c.subject.split(' ')[0]}`.toLowerCase().replace(/ /g, '-')
    const { compose, quote } = await answer(page, c.subject, c.kind)
    const area = compose.getByRole('textbox', { name: 'Message' })
    const first = area.locator(':scope > *').first()
    const attribution = quote.locator('p').first()
    await expect(attribution).toHaveText(c.line)
    const before = await attribution.textContent()
    // A reply has someone to go to, so the text has the caret; a forward
    // starts in To, and the caret waits at the top for when the text
    // takes the focus (given here with no tap to place it).
    if (c.kind === 'Forward') {
      await expect(compose.getByRole('combobox', { name: 'To' })).toBeFocused()
      await area.focus()
    }
    await expect(area).toBeFocused()
    // Nothing here is a sign-in to a browser (iOS offered the saved
    // password over the keyboard): no form around the text, no password
    // or account field on the page, and every field asks for no filling in.
    expect(await page.evaluate(() => {
      const compose = document.querySelector('.mail-compose')!
      const area = compose.querySelector('.mail-editor-area')!
      const fields = Array.from(compose.querySelectorAll<HTMLInputElement>('input:not([type=file])'))
      const signIn = /user|login|pass|account|e-?mail/i
      return {
        form: !!area.closest('form'),
        area: area.getAttribute('autocomplete'),
        to: [compose.querySelector('input[aria-label=To]')!.getAttribute('inputmode'), compose.querySelector('input[aria-label=To]')!.getAttribute('type')],
        filled: fields.filter((f) => f.autocomplete !== 'off').map((f) => f.getAttribute('aria-label')),
        signIn: Array.from(document.querySelectorAll<HTMLInputElement>('input')).filter((f) => f.type === 'password' || f.type === 'email' || signIn.test(`${f.name} ${f.id} ${f.autocomplete}`)).length,
      }
    })).toEqual({ form: false, area: 'off', to: ['email', 'text'], filled: [], signIn: 0 })
    // The caret: in the first block, an empty paragraph above everything.
    await expect.poll(() => caret(page), name).toMatchObject({ focused: true, collapsed: true, index: 0, tag: 'P', text: '' })
    // One blank line, then the quoted message, its first line as it was.
    await expect(area.locator(':scope > *').nth(1)).toHaveText('')
    await expect(area.locator(':scope > *').nth(2)).toHaveClass(/hearth-quote/)
    const inSight = async () => {
      const at = await caret(page)
      const seen = await page.evaluate(() => ({ top: visualViewport!.offsetTop, bottom: visualViewport!.offsetTop + visualViewport!.height }))
      // Between the formatting bar and Send's bar, which stays at the composer's foot.
      const bar = await compose.locator('.mail-editor-bar').evaluate((el) => el.getBoundingClientRect().bottom)
      const foot = await compose.locator('.mail-compose-foot').evaluate((el) => el.getBoundingClientRect().top)
      const top = (await compose.boundingBox())!.y
      return at.top >= Math.max(seen.top, top, bar) - 1 && at.bottom <= Math.min(seen.bottom, foot)
    }
    // The keyboard comes up (the visual viewport loses its height, as on
    // an iPhone): the caret's line is still in what is seen.
    if (isPhone(info)) {
      await page.evaluate(() => {
        const vv = window.visualViewport!
        const h = innerHeight
        Object.defineProperty(vv, 'height', { configurable: true, get: () => h - 336 })
        vv.dispatchEvent(new Event('resize'))
      })
      await expect.poll(inSight, `${name}: the caret above the keyboard`).toBe(true)
    }
    await shot(page, info, `reply-caret-${name}`)
    await page.keyboard.type('Hello')
    await expect(first).toHaveText('Hello')
    if (isPhone(info)) await expect.poll(inSight, `${name}: the line typed above the keyboard`).toBe(true)
    expect(await first.evaluate((el) => el.tagName)).toBe('P')
    await expect(attribution).toHaveText(before!)
    await expect(area.locator(':scope > *').nth(1)).toHaveText('')
    // A second line stays above the quote too.
    await page.keyboard.press('Enter')
    await page.keyboard.type('Again')
    await expect(area.locator(':scope > *').nth(1)).toHaveText('Again')
    await expect(attribution).toHaveText(before!)
    // A finger a little off: a tap in the room just above the quoted
    // message belongs to the line before it, never to "On ... wrote:".
    const box = (await quote.boundingBox())!
    if (info.project.use.hasTouch) await page.touchscreen.tap(box.x + 60, box.y - 4)
    else await page.mouse.click(box.x + 60, box.y - 4)
    await expect.poll(() => caret(page), `${name}: a tap above the quote`).toMatchObject({ focused: true, index: 2, tag: 'P', text: '' })
    await page.keyboard.type('Under')
    await expect(area.locator(':scope > *').nth(2)).toHaveText('Under')
    await expect(attribution).toHaveText(before!)
    await shot(page, info, `reply-caret-${name}-typed`)
    if (isPhone(info)) {
      await page.evaluate(() => {
        delete (window.visualViewport as unknown as { height?: number }).height
        window.visualViewport!.dispatchEvent(new Event('resize'))
      })
    }
    await discard(page, compose, info)
  }
  expect(policy).toEqual([])
})
