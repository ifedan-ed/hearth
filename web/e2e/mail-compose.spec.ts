// The composer, end to end (docs/design.md, "Mail: signatures and the
// composer"): formatting from the bar, a table with rows added, a picture
// in the text, a link, pasting from Word; signatures set in Mail settings
// with a picture, placed in new mail and answers and swapped with From;
// the full window and a window of its own. Messages go through the
// throwaway Dovecot (MAIL_TEST_DOVECOT=1) and are read back from the
// receiving mailbox: the HTML as sent, the picture as an inline part
// (multipart/related, cid:), the plain-text alternative. At desktop,
// phone and in WebKit on an iPhone.
import { writeFileSync } from 'node:fs'
import { expect, request, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot, openMail } from './mail'

/** A person with two Dovecot mailboxes (one to send from, one to read back), on the mail screen. */
async function setup(page: Page, baseURL: string, info: TestInfo) {
  test.setTimeout(180_000)
  const who = unique(info, 'cmp')
  await makeUser(baseURL, who, { displayName: 'Cam Compose' })
  const [from, to] = ['a', 'b'].map((x) => `${who}-${x}@dovecot.test`)
  const [fromId, toId] = await connectDovecot(baseURL, who, password, [from, to])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  return { who, from, to, fromId, toId }
}

/** The mail as the receiving mailbox has it: HTML, text, parts, and the raw message. */
async function readBack(baseURL: string, who: string, acct: number, subject: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  const session = await (await ctx.get(`/api/v1/mail/accounts/${acct}/session`)).json()
  const accountId = session.primaryAccounts['urn:ietf:params:jmap:mail'] as string
  const jmap = async (calls: unknown[]) => (await (await ctx.post(`/api/v1/mail/accounts/${acct}/jmap`, {
    headers: { 'X-CSRF-Token': csrf }, data: { using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'], methodCalls: calls },
  })).json()).methodResponses
  let ids: string[] = []
  await expect.poll(async () => {
    ids = (await jmap([['Email/query', { accountId, filter: { subject } }, 'q']]))[0][1].ids
    return ids.length
  }, { timeout: 30_000 }).toBe(1)
  const e = (await jmap([['Email/get', { accountId, ids, properties: ['blobId', 'htmlBody', 'textBody', 'attachments', 'bodyValues'], fetchHTMLBodyValues: true, fetchTextBodyValues: true }, 'g']]))[0][1].list[0]
  const raw = await (await ctx.get(`/api/v1/mail/accounts/${acct}/download/${encodeURIComponent(accountId)}/${encodeURIComponent(e.blobId)}`)).text()
  await ctx.dispose()
  return {
    html: e.bodyValues[e.htmlBody[0].partId].value as string,
    text: (e.bodyValues[e.textBody[0].partId].value as string).replace(/\r\n/g, '\n'),
    parts: e.attachments as { cid: string | null, disposition: string | null, type: string }[],
    raw,
  }
}

/** New message: the sidebar's button, or on a phone the floating one. */
async function newMessage(page: Page, info: TestInfo) {
  await (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()
  return page.getByRole('dialog', { name: 'New message' })
}

/** Open the phone's More formatting sheet, when the bar has one and it is closed. */
async function more(bar: Locator) {
  const button = bar.getByRole('button', { name: 'More formatting' })
  if (await button.count() && (await button.getAttribute('aria-expanded')) !== 'true') await button.click()
}

/** Close the phone's sheet, when it is open (it covers the composer's foot). */
async function done(bar: Locator) {
  const sheet = bar.getByRole('dialog', { name: 'More formatting' })
  if (await sheet.count()) await sheet.getByRole('button', { name: 'Done' }).click()
}

/** A bar button by name; on a phone the ones not in its short row are in the More sheet. */
async function tool(bar: Locator, name: string) {
  if (!(await bar.getByRole('button', { name, exact: true }).count())) await more(bar)
  await bar.getByRole('button', { name, exact: true }).click()
}

/** Drop a picture file onto the editor, as from the desktop. */
async function dropPicture(area: Locator, name = 'plan.png') {
  await area.evaluate(async (el, file) => {
    const c = document.createElement('canvas')
    c.width = 240
    c.height = 120
    const g = c.getContext('2d')!
    g.fillStyle = '#2f6fde'
    g.fillRect(0, 0, 240, 120)
    const blob: Blob = await new Promise((r) => c.toBlob((b) => r(b!), 'image/png'))
    const dt = new DataTransfer()
    dt.items.add(new File([blob], file, { type: 'image/png' }))
    const r = el.getBoundingClientRect()
    // At the end of the text, where a person drops below the last line.
    const at = { clientX: r.left + 10, clientY: r.bottom - 6, bubbles: true, cancelable: true, dataTransfer: dt }
    el.dispatchEvent(new DragEvent('dragover', at))
    el.dispatchEvent(new DragEvent('drop', at))
  }, name)
}

test('formatting, a table, a picture and a link, sent and read back', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const { who, to, toId } = await setup(page, baseURL!, info)
  const subject = `Formatted ${unique(info, 's')}`
  const compose = await newMessage(page, info)
  await compose.getByRole('combobox', { name: 'To' }).fill(to)
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(subject)
  const bar = compose.getByRole('toolbar', { name: 'Formatting' })
  const area = compose.getByRole('textbox', { name: 'Message' })
  await area.click()

  // Bold from the bar, italic from the keyboard, red from the palette, a font.
  await tool(bar, 'Bold (Ctrl+B)')
  await page.keyboard.type('Strong')
  await tool(bar, 'Bold (Ctrl+B)')
  await page.keyboard.press('ControlOrMeta+i')
  await page.keyboard.type(' leaning')
  await page.keyboard.press('ControlOrMeta+i')
  await tool(bar, 'Text colour')
  await page.getByRole('menu', { name: 'Text colour' }).getByRole('menuitemradio', { name: '#cc0000' }).click()
  await page.keyboard.type(' red')
  await tool(bar, 'Text colour')
  await page.getByRole('menu', { name: 'Text colour' }).getByRole('menuitemradio', { name: 'Automatic' }).click()
  await more(bar)
  await bar.getByLabel('Font').selectOption('georgia')
  await page.keyboard.type(' serif')
  await bar.getByLabel('Font').selectOption('sans')
  await done(bar)
  await expect(area.locator('b', { hasText: 'Strong' }).or(area.locator('strong', { hasText: 'Strong' }))).toBeVisible()
  await expect(area.locator('.mc-cc0000')).toHaveText(' red')
  // The editor never writes a style attribute (the page would refuse it).
  expect(await area.evaluate((el) => el.querySelectorAll('[style]').length)).toBe(0)

  // A list with a nested item.
  await page.keyboard.press('Enter')
  await tool(bar, 'Bullets')
  await page.keyboard.type('one')
  await page.keyboard.press('Enter')
  await page.keyboard.type('nested')
  await tool(bar, 'Increase indent')
  await done(bar)
  await page.keyboard.press('Enter')
  await page.keyboard.press('Enter')
  await page.keyboard.press('Enter')
  await expect(area.locator('ul ul li')).toHaveText('nested')

  // A 2 by 2 table, then a row added below.
  await tool(bar, 'Table')
  await page.getByRole('menu', { name: 'Table' }).getByRole('menuitem', { name: '2 by 2' }).click()
  for (const cell of ['Time', 'Place', '09:00']) {
    await page.keyboard.type(cell)
    await page.keyboard.press('Tab')
  }
  await page.keyboard.type('Gate A')
  await tool(bar, 'Table')
  await page.getByRole('menu', { name: 'Table' }).getByRole('menuitem', { name: 'Insert row below' }).click()
  await expect(area.locator('table tr')).toHaveCount(3)
  // The cursor stays in Gate A's cell: Tab goes on to the new row.
  await page.keyboard.press('Tab')
  await page.keyboard.type('10:30')
  await page.keyboard.press('Tab')
  await page.keyboard.type('Gate B')
  await done(bar)
  await shot(page, info, 'compose-table')

  // A picture dropped into the text: shown at once, uploaded as an inline part.
  await area.locator('p').last().click()
  await dropPicture(area)
  await expect(area.locator('.mail-pic img')).toHaveCount(1)
  // On a line of its own: the paragraph holding it has nothing else.
  expect(await area.locator('p:has(.mail-pic)').evaluate((p) => p.textContent?.trim())).toBe('')
  await expect.poll(() => area.locator('.mail-pic img').evaluate((img: HTMLImageElement) => img.naturalWidth)).toBe(240)
  await expect(compose.locator('.mail-attach')).toHaveCount(0)
  // Selected, it shows its handle; dragging the handle makes it smaller.
  await area.locator('.mail-pic img').click()
  const handle = area.locator('.mail-pic-handle')
  await expect(handle).toBeVisible()
  const box = (await handle.boundingBox())!
  if (!isPhone(info)) {
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
    await page.mouse.down()
    await page.mouse.move(box.x - 80, box.y, { steps: 5 })
    await page.mouse.up()
    await expect.poll(async () => Number(await area.locator('.mail-pic img').getAttribute('width'))).toBeLessThan(200)
    expect(Number(await area.locator('.mail-pic img').getAttribute('height'))).toBeLessThan(100)
  }
  await shot(page, info, 'compose-picture')

  // A link with Ctrl+K, on a line of its own after the picture. The press
  // is at the paragraph's right end, beside the picture: on a phone the
  // picture is not made smaller above, so the paragraph's middle is the
  // picture itself, which a press selects (Ctrl+K then made the picture
  // the link, and Enter did not make a new line).
  const last = area.locator('p').last()
  const lastBox = (await last.boundingBox())!
  await last.click({ position: { x: lastBox.width - 2, y: lastBox.height / 2 } })
  await page.keyboard.press('End')
  await page.keyboard.press('Enter')
  await page.keyboard.press('ControlOrMeta+k')
  await page.getByLabel('Link address').fill('example.org/plans')
  await page.getByLabel('Link address').press('Enter')
  await expect(area.locator('a[href="https://example.org/plans"]')).toBeVisible()
  // The link form alone: elsewhere the same keys open the launcher.
  await expect(page.getByRole('dialog', { name: 'Apps' })).toHaveCount(0)

  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 20_000 })

  const got = await readBack(baseURL!, who, toId, subject)
  // Kept for the rendering check in mail programs' engines (docs/progress.md, 2026-11-27).
  writeFileSync(info.outputPath('sent.eml'), got.raw)
  expect(got.html).toMatch(/<b>Strong<\/b>/)
  expect(got.html).toContain('<i> leaning</i>')
  expect(got.html).toContain('color:#cc0000')
  expect(got.html).toContain('font-family:Georgia, serif')
  expect(got.html).toContain('<table border="1" cellpadding="6" cellspacing="0"')
  expect(got.html).toContain('<a href="https://example.org/plans">')
  expect(got.html).not.toContain('class="m')
  const cid = /src="cid:([^"]+)"/.exec(got.html)?.[1]
  expect(cid, got.html).toBeTruthy()
  expect(got.parts.filter((p) => p.cid === cid && p.disposition === 'inline')).toHaveLength(1)
  expect(got.raw).toMatch(/multipart\/related/i)
  expect(got.text).toContain('- one')
  expect(got.text).toContain('Time | Place')
  expect(got.text).toContain('10:30 | Gate B')
  // No empty row went out.
  expect(got.html).not.toMatch(/<tr>(<td[^>]*><p[^>]*><br><\/p><\/td>)+<\/tr>/)
  expect(got.text).toContain('example.org/plans <https://example.org/plans>')
  expect(policy).toEqual([])
})

test('pasting from Word keeps the structure and drops the rest; undo takes it back', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await setup(page, baseURL!, info)
  const compose = await newMessage(page, info)
  const area = compose.getByRole('textbox', { name: 'Message' })
  await area.click()
  await area.evaluate((el) => {
    const dt = new DataTransfer()
    dt.setData('text/html', `<html xmlns:o="urn:schemas-microsoft-com:office:office"><body><!--StartFragment--><p class=MsoNormal><b><span style='font-family:"Calibri";color:#C00000'>Agenda</span></b><o:p></o:p></p>
<p class=MsoListParagraph style='text-indent:-18.0pt;mso-list:l0 level1 lfo1'><![if !supportLists]><span style='mso-list:Ignore'>·<span>&nbsp; </span></span><![endif]>Welcome<o:p></o:p></p>
<p class=MsoListParagraph style='text-indent:-18.0pt;mso-list:l0 level1 lfo1'><![if !supportLists]><span style='mso-list:Ignore'>·<span>&nbsp; </span></span><![endif]>Plans<o:p></o:p></p><!--EndFragment--></body></html>`)
    dt.setData('text/plain', 'Agenda\nWelcome\nPlans')
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  })
  await expect(area.locator('ul li')).toHaveText(['Welcome', 'Plans'])
  await expect(area.locator('strong, b').first()).toHaveText('Agenda')
  expect(await area.innerHTML()).not.toMatch(/Mso|mso|Calibri|·/)
  const bar = compose.getByRole('toolbar', { name: 'Formatting' })
  await tool(bar, 'Undo (Ctrl+Z)')
  // The sheet stays open on a phone: Redo is beside Undo.
  await expect(area.locator('ul')).toHaveCount(0)
  await tool(bar, 'Redo (Ctrl+Y)')
  await expect(area.locator('ul li')).toHaveCount(2)
  await done(bar)
  // Cells of a spreadsheet come with a picture of them: the cells are pasted.
  await area.evaluate((el) => {
    const dt = new DataTransfer()
    dt.setData('text/html', '<table><tr><td>Ward</td><td>Beds</td></tr></table>')
    dt.setData('text/plain', 'Ward\tBeds')
    dt.items.add(new File([new Uint8Array([137, 80, 78, 71])], 'image.png', { type: 'image/png' }))
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  })
  await expect(area.locator('td')).toHaveText(['Ward', 'Beds'])
  await expect(area.locator('img')).toHaveCount(0)
  await compose.getByRole('button', { name: 'Discard' }).click()
  expect(policy).toEqual([])
})

test('signatures: set with a picture, placed in new mail and answers, swapped with From', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const { who, from, to, toId } = await setup(page, baseURL!, info)
  await page.goto('/mail/settings')
  await page.getByRole('region', { name: 'Writing' }).or(page.locator('section', { has: page.getByRole('heading', { name: 'Writing' }) })).getByRole('link', { name: 'Edit' }).click()
  await expect(page.getByRole('heading', { name: 'Signatures' })).toBeVisible()
  const address = page.getByLabel('Address')
  await address.selectOption((await address.locator('option', { hasText: from }).first().getAttribute('value'))!)
  const sig = page.getByRole('textbox', { name: 'Signature' })
  await sig.click()
  const bar = page.getByRole('toolbar', { name: 'Formatting' })
  await tool(bar, 'Bold (Ctrl+B)')
  await page.keyboard.type('Cam Compose')
  await tool(bar, 'Bold (Ctrl+B)')
  await page.keyboard.press('Enter')
  await page.keyboard.type('Head of Plans')
  await page.keyboard.press('Enter')
  await dropPicture(sig, 'logo.png')
  await expect(sig.locator('.mail-pic img')).toHaveAttribute('src', /\/api\/v1\/mail\/signature-pictures\//)
  // Answers: below the quoted message.
  await page.getByLabel('In replies').selectOption('below')
  await shot(page, info, 'signature-settings')
  // Another address asks first: what is typed is not saved yet.
  const mine = await address.inputValue()
  await address.selectOption((await address.locator('option', { hasText: to }).first().getAttribute('value'))!)
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()
  await expect(address).toHaveValue(mine)
  await expect(sig).toContainText('Cam Compose')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Signature saved')).toBeVisible()

  // New mail from that address: the signature is there.
  await openMail(page)
  const compose = await newMessage(page, info)
  const area = compose.getByRole('textbox', { name: 'Message' })
  await compose.getByLabel('From', { exact: true }).selectOption({ index: 0 })
  const fromValue = await compose.getByLabel('From', { exact: true }).locator('option', { hasText: from }).first().getAttribute('value')
  await compose.getByLabel('From', { exact: true }).selectOption(fromValue!)
  await expect(area.locator('.hearth-signature')).toContainText('Cam Compose')
  await expect(area.locator('.hearth-signature .mail-pic img')).toHaveCount(1)
  // Another address (no signature): it goes; back again: it returns.
  const other = await compose.getByLabel('From', { exact: true }).locator('option', { hasText: to }).first().getAttribute('value')
  await compose.getByLabel('From', { exact: true }).selectOption(other!)
  await expect(area.locator('.hearth-signature')).toHaveCount(0)
  await compose.getByLabel('From', { exact: true }).selectOption(fromValue!)
  await expect(area.locator('.hearth-signature')).toHaveCount(1)
  const subject = `Signed ${unique(info, 's')}`
  await compose.getByRole('combobox', { name: 'To' }).fill(to)
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(subject)
  await area.locator('p').first().click()
  await page.keyboard.type('Hello.')
  await shot(page, info, 'signature-in-new-mail')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 20_000 })

  // The signature's picture went inside the message, not as a link to Hearth.
  const got = await readBack(baseURL!, who, toId, subject)
  expect(got.html).toContain('class="hearth-signature"')
  expect(got.html).not.toContain('/api/v1/mail/signature-pictures/')
  const cid = /src="cid:([^"]+)"/.exec(got.html)?.[1]
  expect(got.parts.filter((p) => p.cid === cid && p.disposition === 'inline')).toHaveLength(1)
  expect(got.text).toMatch(/-- \n(\[image: logo\]\n)?Cam Compose\nHead of Plans/)
  expect(policy).toEqual([])
})

test('full window, and a window of its own while reading other mail', async ({ page, context, baseURL }, info) => {
  test.skip(isPhone(info), 'on a phone the composer is the whole screen already')
  const policy = watchPolicy(page)
  await setup(page, baseURL!, info)
  const compose = await newMessage(page, info)
  await compose.getByLabel('Subject').fill('Long letter')
  await compose.getByRole('textbox', { name: 'Message' }).click()
  await page.keyboard.type('Begun in the corner.')
  await compose.getByRole('button', { name: 'Full window' }).click()
  const box = (await compose.boundingBox())!
  const view = page.viewportSize()!
  expect(box.width).toBeGreaterThan(view.width - 4)
  expect(box.height).toBeGreaterThan(view.height - 80)
  await shot(page, info, 'compose-full-window')
  await compose.getByRole('button', { name: 'Exit full window' }).click()
  expect((await compose.boundingBox())!.width).toBeLessThan(700)

  // Its own window: the draft goes with it; this window can read meanwhile.
  const [own] = await Promise.all([context.waitForEvent('page'), compose.getByRole('button', { name: 'Open in a new window' }).click()])
  await expect(compose).toHaveCount(0)
  const there = own.getByRole('dialog', { name: 'New message' })
  await expect(there.getByLabel('Subject')).toHaveValue('Long letter', { timeout: 20_000 })
  await expect(there.getByRole('textbox', { name: 'Message' })).toContainText('Begun in the corner.')
  await expect(there.getByRole('button', { name: 'Full window' })).toHaveCount(0)
  await there.getByRole('textbox', { name: 'Message' }).click()
  await own.keyboard.press('End')
  await own.keyboard.type(' Finished in its own window.')
  await own.screenshot({ path: `screenshots/${info.project.name}/compose-own-window.png` })
  // The first window is free: Drafts opens and lists it.
  await page.getByRole('button', { name: 'Drafts' }).first().click()
  await expect(page.getByRole('option').filter({ hasText: 'Long letter' })).toBeVisible({ timeout: 20_000 })
  // Closing saves and closes the window.
  await Promise.all([own.waitForEvent('close'), there.getByRole('button', { name: 'Close' }).click()])
  await page.reload()
  await page.getByRole('button', { name: 'Drafts' }).first().click()
  await expect(page.getByRole('option').filter({ hasText: 'Finished in its own window' })).toBeVisible({ timeout: 20_000 })
  expect(policy).toEqual([])
})
