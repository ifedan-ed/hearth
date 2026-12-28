// Send in an open file's bar (screens/files/SendFile.tsx): an Office
// document and a PDF go to a chat or into a mail as they are on screen,
// and the person comes back to the file. At desktop, phone and iPhone.
//
// Office's own pages are real here but the engine is a stand-in (as
// office-app.spec), which answers the messages the page sends it and
// writes the file when Hearth asks; the last test types into the real
// engine (E2E_OFFICE_URL). Mail goes through the throwaway Dovecot
// (MAIL_TEST_DOVECOT=1). Pictures send-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { connectDovecot, dovecot, jmapVia } from './mail'
import { docText, dismiss, loaded, session, setOffice, type } from './office-helpers'
import { makePdf } from './pdfgen'
import { open, tool } from './pdfpage'
import * as phone from './phone-audit'
import { pair } from './talkpair'

test.setTimeout(240_000)

const send = (page: Page) => page.getByRole('button', { name: 'Send', exact: true })
const chats = (page: Page) => page.getByRole('dialog', { name: 'Send to a chat' })
const mail = (page: Page) => page.getByRole('dialog', { name: 'New message' })

// menu opens Send: both ways are there, and its place is the bar's end.
async function menu(page: Page, info: TestInfo, bar: string, name: string) {
  await expect(send(page)).toBeEnabled({ timeout: 30_000 })
  const at = (await send(page).boundingBox())!
  const last = await page.locator(`${bar} button, ${bar} a`).evaluateAll((els) => Math.max(...els.map((e) => e.getBoundingClientRect().right)))
  expect(Math.abs(at.x + at.width - last), 'the last button of the bar').toBeLessThan(1)
  expect(at.x + at.width).toBeLessThanOrEqual(page.viewportSize()!.width)
  if (isPhone(info)) expect(Math.min(at.width, at.height)).toBeGreaterThanOrEqual(44)
  await send(page).click()
  await expect(page.getByRole('menuitem')).toHaveText(['Send to a chat', 'Send by mail'])
  await shot(page, info, name)
}

async function toChat(page: Page, name: string) {
  await chats(page).getByRole('button', { name, exact: true }).click()
  await expect(page.getByText(`Sent to ${name}`).last()).toBeVisible()
  await expect(chats(page)).toHaveCount(0)
}

const pdf = () => makePdf([{ w: 595, h: 842, lines: ['Consent'] }])

// tick puts a tick on the page and leaves it there, not saved.
async function tick(page: Page) {
  await tool(page, 'Tick or cross')
  await page.getByRole('button', { name: 'Add a tick' }).click()
  await expect(page.locator('.pdf-overlay .pdf-shape.placed')).toHaveCount(1)
}

test('a PDF goes to a chat with the marks on screen', async ({ browser, baseURL }, info) => {
  const { ada, ben, a, b, benName } = await pair(browser, baseURL!, info, 'sop')
  const page = ada.page
  const s = await session(baseURL!, a)
  const { id } = await s.put('/Consent.pdf', Buffer.from(pdf()))
  await open(page, id)
  await tick(page)
  await menu(page, info, '.pdf-bar', 'send-pdf-menu')
  if (isPhone(info)) expect(await phone.audit(page, info, 'send-pdf', { focus: false })).toEqual([])

  // Not saved: not sent, and the tick is still there to be saved.
  const ask = page.getByRole('dialog')
  const before = await s.bytes('/Consent.pdf')
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  await expect(ask).toContainText('Save your changes to this PDF before sending?')
  await ask.getByRole('button', { name: 'Cancel' }).click()
  await expect(ask).toHaveCount(0)
  await expect(page.locator('.pdf-overlay .pdf-shape.placed')).toHaveCount(1)
  expect((await s.bytes('/Consent.pdf')).equals(before)).toBe(true)

  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  await ask.getByRole('button', { name: 'Save and send' }).click()
  await expect(chats(page).getByText('Everyone in the chat can view Consent.pdf')).toBeVisible({ timeout: 30_000 })
  expect((await s.bytes('/Consent.pdf')).equals(before), 'the tick is in the file').toBe(false)
  await shot(page, info, 'send-pdf-chats')
  await toChat(page, benName)
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Consent.pdf' })).toBeVisible()
  const his = await api(baseURL!, b, password)
  const got = (await his.call('GET', '/shares/with-me')) as { shares: { name: string; role: string }[] }
  await his.dispose()
  expect(got.shares.find((x) => x.name === 'Consent.pdf')?.role).toBe('view')
  await s.ctx.dispose()
  for (const p of [ada, ben]) await p.ctx.close()
})

test('a PDF goes by mail, and the mail leads back to it', async ({ page, baseURL }, info) => {
  test.skip(!dovecot().imap, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const who = unique(info, 'spm')
  await makeUser(baseURL!, who)
  const address = `${who}@dovecot.test`
  const [box] = await connectDovecot(baseURL!, who, password, [address])
  const s = await session(baseURL!, who)
  const { id } = await s.put('/Consent.pdf', Buffer.from(pdf()))
  await signIn(page, who, password)
  await signedIn(page)
  await open(page, id)
  await tick(page)
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send by mail' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Save and send' }).click()
  await expect(mail(page).locator('.mail-attach.ready')).toContainText('Consent.pdf', { timeout: 60_000 })
  await expect(page).toHaveURL(/\/mail$/)
  await shot(page, info, 'send-pdf-mail')

  // Closed without sending: the PDF again. And the browser's Back.
  await mail(page).getByRole('button', { name: 'Close' }).click()
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await expect(send(page)).toBeEnabled({ timeout: 30_000 })
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send by mail' }).click()
  await expect(mail(page).locator('.mail-attach.ready')).toHaveCount(1, { timeout: 60_000 })
  await page.goBack()
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))

  // Sent: a way back beside "Sent".
  await expect(send(page)).toBeEnabled({ timeout: 30_000 })
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send by mail' }).click()
  await expect(mail(page).locator('.mail-attach.ready')).toHaveCount(1, { timeout: 60_000 })
  const subject = `Consent ${who}`
  await mail(page).getByRole('combobox', { name: 'To' }).fill(address)
  await mail(page).getByLabel('Subject').fill(subject)
  await mail(page).getByRole('button', { name: 'Send', exact: true }).click()
  await page.getByRole('button', { name: 'Back to the file' }).click({ timeout: 30_000 })
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))

  // What arrived is the file with its tick.
  const mine = await api(baseURL!, who, password)
  const { primaryAccounts } = await mine.call('GET', `/mail/accounts/${box}/session`) as { primaryAccounts: Record<string, string> }
  const accountId = primaryAccounts['urn:ietf:params:jmap:mail']
  const size = (await s.bytes('/Consent.pdf')).length
  await expect.poll(async () => {
    const r = await jmapVia(mine, box, [['Email/query', { accountId, filter: { subject } }, 'q'],
      ['Email/get', { accountId, '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' }, properties: ['attachments'] }, 'g']])
    return r.g.list[0]?.attachments[0]?.size
  }, { timeout: 60_000 }).toBe(size)
  expect(size).toBeGreaterThan(pdf().length)
  await mine.dispose()
  await s.ctx.dispose()
})

// standIn is Office with an engine that is not there: the open is
// answered, the editor's frame is a page that answers the page around it
// as the engine's does, and what Hearth asks the engine for on a save is
// done at once. It returns what happened, in order.
async function standIn(page: Page, baseURL: string, login: string, name: string, stuck = false) {
  const admin = await session(baseURL, 'admin', adminPassword())
  const view = await admin.json('GET', '/admin/office')
  const dead = 'http://127.0.0.1:18999'
  if (!view.settings.enabled || !view.settings.hearthOffice.url) {
    await setOffice(admin, { ...view.settings, enabled: true, hearthOffice: { url: dead, internalUrl: dead }, wopiUrl: baseURL })
  }
  const engine = new URL(view.settings.hearthOffice.url || dead).origin
  await admin.ctx.dispose()
  const s = await session(baseURL, login)
  const { id } = await s.put('/' + name, Buffer.from('as it was opened'))
  const order: string[] = []
  await page.route(engine + '/**', (route) => route.fulfill({ contentType: 'text/html', body: `<!doctype html><p>${name}</p><script>
    const say = (MessageId, Values) => parent.postMessage(JSON.stringify({ MessageId, Values }), '*')
    addEventListener('message', (e) => {
      const m = JSON.parse(e.data)
      if (m.MessageId !== 'Hearth_PrepareClose') return
      if (${stuck}) say('Hearth_CloseReady', { Request: m.Values.Request, Ready: false })
      else say('Hearth_CloseReady', { Request: m.Values.Request, Ready: true })
    })
    say('App_LoadingStatus', { Status: 'Document_Loaded', HearthPrepareClose: true })
  </script>` }))
  await page.route('**/api/v1/office/open', (route) => {
    const mode = (route.request().postDataJSON() as { mode: string }).mode
    return route.fulfill({ json: { action: engine + '/hosting/wopi/word/edit', fields: { access_token: 't' }, engineOrigin: engine,
      fileId: id, name, path: '/' + name, mode, canEdit: true, canShare: true, secure: false } })
  })
  await page.route('**/api/v1/office/save', async (route) => {
    expect(route.request().postDataJSON()).toEqual({ file: id })
    order.push('saved')
    await s.put('/' + name, Buffer.from('as it is on screen'))
    await route.fulfill({ status: 204 })
  })
  return { id, order, stored: async () => (await s.bytes('/' + name)).toString(), done: () => s.ctx.dispose() }
}

test('a document goes to a chat, saved first', async ({ browser, baseURL }, info) => {
  const { ada, ben, a, benName } = await pair(browser, baseURL!, info, 'sod')
  const page = ada.page
  const doc = await standIn(page, baseURL!, a, 'Quarterly plan.docx')
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await menu(page, info, '.office-bar', 'send-office-menu')
  if (isPhone(info)) expect(await phone.audit(page, info, 'send-office', { focus: false })).toEqual([])
  expect(doc.order).toEqual([])
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  await expect(chats(page).getByText('Everyone in the chat can view Quarterly plan.docx')).toBeVisible()
  await toChat(page, benName)
  expect(doc.order).toEqual(['saved'])
  expect(await doc.stored()).toBe('as it is on screen')
  await expect(page).toHaveURL(new RegExp(`/office/${doc.id}$`))
  await expect(page.locator('.office-stage')).toBeVisible()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Quarterly plan.docx' })).toBeVisible()

  // Opened to read there is nothing of theirs to save.
  await page.goto(`/office/${doc.id}?view=1`)
  await loaded(page)
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  await expect(chats(page)).toBeVisible()
  expect(doc.order).toEqual(['saved'])
  await doc.done()
  for (const p of [ada, ben]) await p.ctx.close()
})

test('a document whose changes cannot be saved is not sent', async ({ browser, baseURL }, info) => {
  const { ada, ben, a, benName } = await pair(browser, baseURL!, info, 'sox')
  const page = ada.page
  const doc = await standIn(page, baseURL!, a, 'Stuck.docx', true)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  // The chats are listed at once; choosing one says why nothing goes.
  await chats(page).getByRole('button', { name: benName, exact: true }).click()
  await expect(chats(page).getByText('The latest changes could not be saved.')).toBeVisible()
  await shot(page, info, 'send-office-not-saved')
  await chats(page).getByRole('button', { name: 'Close' }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Stuck.docx' })).toHaveCount(0)
  expect(doc.order).toEqual([])
  await expect(send(page)).toBeEnabled()
  await doc.done()
  for (const p of [ada, ben]) await p.ctx.close()
})

test('a document goes by mail, and closing the mail leads back to it', async ({ page, baseURL }, info) => {
  test.skip(!dovecot().imap, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const who = unique(info, 'som')
  await makeUser(baseURL!, who)
  await connectDovecot(baseURL!, who, password, [`${who}@dovecot.test`])
  await signIn(page, who, password)
  await signedIn(page)
  const doc = await standIn(page, baseURL!, who, 'Quarterly plan.docx')
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send by mail' }).click()
  await expect(mail(page).locator('.mail-attach.ready')).toContainText('Quarterly plan.docx', { timeout: 60_000 })
  expect(doc.order).toEqual(['saved'])
  await shot(page, info, 'send-office-mail')
  await mail(page).getByRole('button', { name: 'Close' }).click()
  await expect(page).toHaveURL(new RegExp(`/office/${doc.id}$`))
  await loaded(page)
  await doc.done()
})

test('the real editor: what was typed a moment ago is what goes', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
  test.skip(isPhone(info), 'typing into the document is the desktop editor')
  const who = unique(info, 'sor')
  await makeUser(baseURL!, who)
  const s = await session(baseURL!, who)
  const doc = await s.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Typed' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await dismiss(page)
  for (const line of ['First words to send', 'More words after that']) {
    await type(page, line)
    await send(page).click()
    await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
    await expect(chats(page)).toBeVisible({ timeout: 40_000 })
    await expect.poll(async () => docText(await s.bytes('/Typed.docx')), { message: 'in the file, with the document still open', timeout: 40_000 }).toContain(line)
    await chats(page).getByRole('button', { name: 'Cancel' }).click()
  }
  // Nothing typed since: it goes all the same.
  await send(page).click()
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  await expect(chats(page)).toBeVisible({ timeout: 15_000 })
  await shot(page, info, 'send-office-real')
  await s.ctx.dispose()
})
