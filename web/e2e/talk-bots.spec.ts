// Talk's bots (internal/talkbots; docs/plans/talk-standard.md, section 4),
// on desktop, phone and iPhone (WebKit): Administration, Talk, Bots (a
// webhook made into a Standard chat, its address shown once, turned off
// and on), a webhook's message in the chat under its name with the bot
// mark, a poll made with /poll from the smart picker and voted on, and a
// chat's Bots section in its details. Screenshots tb1-tb5.
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// standardChat makes a Standard group of login's, through the API.
async function standardChat(baseURL: string, login: string, name: string) {
  const a = await api(baseURL, login, password)
  const r = (await a.call('POST', '/talk/rooms', { kind: 'group', name, members: [], standard: true })) as { id: number }
  await a.dispose()
  return r.id
}

// hook posts to a webhook's address as an outside service does: no
// cookie, no Origin.
async function hook(baseURL: string, path: string, data: unknown) {
  const ctx = await request.newContext({ baseURL })
  const r = await ctx.post(path, { data })
  await ctx.dispose()
  return r.status()
}

// snap is shot, with the picture attached to the report too, so a run on
// GitHub brings it back to be looked at.
async function snap(page: Page, info: TestInfo, name: string) {
  await shot(page, info, name)
  await info.attach(name, { path: `screenshots/${info.project.name}/${name}.png`, contentType: 'image/png' })
}

async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

async function send(page: Page, info: TestInfo, text: string) {
  const box = page.getByRole('textbox', { name: 'Message' })
  await box.fill(text)
  if (isPhone(info)) await page.getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
}

test('talk bots: Administration, Talk, Bots', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const owner = unique(info, 'tbo')
  await makeUser(baseURL!, owner)
  const chat = `Ops ${owner}`
  await standardChat(baseURL!, owner, chat)
  watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/talk')
  const bots = page.getByRole('region', { name: 'Bots' })
  await bots.getByRole('button', { name: 'New bot' }).click()
  const dlg = page.getByRole('dialog', { name: 'New bot' })
  await dlg.getByLabel('Name', { exact: true }).fill(`CI ${owner}`)
  await dlg.getByLabel('Chats', { exact: true }).fill(owner)
  await dlg.getByRole('radio', { name: chat }).check()
  await snap(page, info, 'tb1-new-bot')
  await dlg.getByRole('button', { name: 'Make' }).click()
  // The address, shown this once.
  const shown = page.getByRole('dialog', { name: `CI ${owner}` })
  const address = (await shown.getByLabel('Webhook address').textContent())!
  expect(address).toContain('/api/v1/talk/hooks/')
  await snap(page, info, 'tb2-hook-address')
  await shown.getByRole('button', { name: 'Done' }).click()
  const row = bots.getByRole('group', { name: `CI ${owner}` })
  await expect(row).toContainText(`Webhook · ${chat}`)
  await expect(page.getByText(address)).toHaveCount(0)
  const path = new URL(address).pathname
  expect(await hook(baseURL!, path, { text: 'Build passed' })).toBe(200)
  // Off: the address answers as if it were not there.
  await row.getByRole('switch', { name: `CI ${owner} on` }).click()
  await expect(row.getByRole('switch', { name: `CI ${owner} on` })).toHaveAttribute('aria-checked', 'false')
  expect(await hook(baseURL!, path, { text: 'Build passed' })).toBe(404)
  await snap(page, info, 'tb3-bots')
  // Deleted.
  await row.getByRole('button', { name: `Delete CI ${owner}` }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(row).toHaveCount(0)
})

test('talk bots: a webhook message, a poll and the chat\'s bots', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const login = unique(info, 'tbp')
  await makeUser(baseURL!, login, { displayName: `Ada ${login}` })
  const chat = `Ops ${login}`
  const room = await standardChat(baseURL!, login, chat)
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/auth/confirm', { password: adminPassword() })
  const made = (await admin.call('POST', '/admin/talk/bots', { kind: 'webhook', name: 'CI', room })) as { hook: string }
  await admin.dispose()
  expect(await hook(baseURL!, made.hook, { text: 'Build **412** passed' })).toBe(200)

  const ctx = await browser.newContext({ ...info.project.use })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[page] ${e.message}`))
  watchPolicy(page)
  await signIn(page, login, password)
  await signedIn(page)
  await openTalk(page)
  await page.getByRole('listitem').filter({ hasText: chat }).click()
  const msg = page.locator('.talk-msg').filter({ hasText: 'Build 412 passed' })
  await expect(msg.locator('.talk-msg-name')).toContainText('CI')
  await expect(msg.locator('.talk-bot-mark')).toHaveText('Bot')

  // A poll: "/" opens the smart picker, Poll puts the command into the
  // composer, the rest is typed and sent to the command route.
  const box = page.getByRole('textbox', { name: 'Message' })
  await box.fill('/')
  await page.getByRole('dialog', { name: 'Smart picker' }).getByRole('button', { name: 'Poll' }).click()
  await expect(box).toHaveValue('/poll ')
  await box.pressSequentially('Lunch? | Pizza | Sushi')
  if (isPhone(info)) await page.getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
  const poll = page.getByRole('group', { name: 'Lunch?' })
  await expect(poll).toBeVisible()
  await expect(box).toHaveValue('')
  await expect(page.locator('.talk-msg').filter({ hasText: '/poll' })).toHaveCount(0)
  await poll.getByRole('button', { name: 'Pizza: 0' }).click()
  await expect(poll.getByRole('button', { name: 'Pizza: 1' })).toHaveAttribute('aria-pressed', 'true')
  // A second choice moves the vote.
  await poll.getByRole('button', { name: 'Sushi: 0' }).click()
  await expect(poll.getByRole('button', { name: 'Sushi: 1' })).toHaveAttribute('aria-pressed', 'true')
  await expect(poll.getByRole('button', { name: 'Pizza: 0' })).toBeVisible()
  await expect(poll).toContainText('1 vote')
  await snap(page, info, 'tb4-webhook-and-poll')

  // An unknown command is refused to the sender, its text kept.
  await send(page, info, '/dance now')
  await expect(page.getByText('Unknown command. Try /poll or /remind')).toBeVisible()
  await expect(box).toHaveValue('/dance now')
  await box.fill('')

  // The chat's bots, in its details.
  await page.getByRole('button', { name: 'Chat details' }).click()
  const details = page.getByRole('complementary', { name: 'Chat details' })
  await details.getByRole('button', { name: 'Bots' }).click()
  await expect(details.getByRole('list', { name: 'Bots' }).getByRole('listitem').filter({ hasText: 'CI' })).toContainText('Webhook')
  await details.getByLabel('New webhook').fill('Monitor')
  await details.getByRole('button', { name: 'Make', exact: true }).click()
  await expect(details.getByLabel('Webhook address')).toContainText('/api/v1/talk/hooks/')
  await details.getByLabel('Webhook address').scrollIntoViewIfNeeded()
  await snap(page, info, 'tb5-chat-bots')
  await ctx.close()
})
