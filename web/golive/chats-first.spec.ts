// The first chat on a running Hearth, pressed while Talk still opens
// (store.ts, openRoom): its messages are asked for at the press, and one
// written in that moment is there too. Between the two temporary accounts
// of calls-speed.spec.ts and run the same way; three times.
import { expect, test } from '@playwright/test'
import { openTalk, startWith } from '../e2e/calls'
import { signIn, signedIn } from '../e2e/helpers'

test('the first chat pressed while Talk opens, live', async ({ browser, browserName }) => {
  test.skip(browserName !== 'chromium', 'the desktop project only')
  test.setTimeout(180_000)
  const person = async (login: string) => {
    const ctx = await browser.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1440, height: 900 } })
    const page = await ctx.newPage()
    await signIn(page, login, process.env.GOLIVE_PASSWORD!)
    await signedIn(page)
    await openTalk(page)
    return page
  }
  const ben = await person(process.env.GOLIVE_B!)
  const ada = await person(process.env.GOLIVE_A!)
  const say = async (text: string) => {
    const box = ben.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()
    await box.fill(text)
    await box.press('Enter')
    await expect(ben.locator('.talk-msg').filter({ hasText: text })).not.toHaveClass(/pending/)
  }
  await startWith(ben, process.env.GOLIVE_A!, 'Callq Ada')
  await say('Written before')
  const row = ada.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: 'Callq Ben' }).getByRole('link')
  await expect(row).toBeVisible()
  // A wrong count of keys held makes Talk ask for the list twice; the
  // second answer is held, so Talk stays opening.
  await ada.addInitScript(() => {
    for (const k of Object.keys(localStorage)) if (k.startsWith('hearth-talk-keys-to:')) localStorage.setItem(k, '99999')
  })
  let release = () => {}
  let held = Promise.resolve()
  let waiting = false
  await ada.route((u) => u.pathname === '/api/v1/talk/rooms' && u.searchParams.get('keysAfter') !== '99999', async (route) => {
    waiting = true
    await held
    await route.continue()
  })
  const fetches: number[] = []
  ada.on('request', (r) => { if (/\/talk\/rooms\/\d+\/messages\?limit/.test(r.url())) fetches.push(Date.now()) })
  for (let i = 1; i <= 3; i++) {
    held = new Promise<void>((done) => { release = done })
    waiting = false
    await ada.goto('/talk')
    await expect(row).toBeVisible()
    await expect.poll(() => waiting).toBe(true)
    fetches.length = 0
    const pressed = Date.now()
    await row.click()
    await expect.poll(() => fetches.length).toBe(1)
    const early = fetches[0] - pressed
    await say(`Meanwhile ${i}`)
    await ada.waitForTimeout(1500)
    const released = Date.now()
    release()
    await expect(ada.locator('.talk-messages')).toContainText(`Meanwhile ${i}`)
    await expect(ada.locator('.talk-messages')).toContainText('Written before')
    await expect(ada.locator('.talk-messages .talk-msg')).toHaveCount(i + 1)
    console.log('CHAT', i, `asked ${early} ms after the press, Talk still opening; shown ${Date.now() - released} ms after Talk was let open; fetched ${fetches.length} times`)
  }
})
