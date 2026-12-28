// The bar under a call (screens/talk/call/LiveView.tsx, DevicesButton.tsx): on a
// computer the arrow joined to the microphone opens a menu of microphones
// and speakers, the camera's one of cameras; a choice is in use at once;
// the window with the level and the speaker's test is the microphone's last
// entry. A phone has no arrows and keeps Devices. E2E_CALLS=1: a real
// LiveKit, with Chromium's stand-in devices. Screenshots bar-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { chromeArgs } from './calls'
import { api, isPhone, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ launchOptions: { args: chromeArgs } })

const active = (page: Page, kind: string) => page.evaluate((k) =>
  (globalThis as unknown as { hearthCall: { getActiveDevice(k: string): string | undefined } }).hearthCall.getActiveDevice(k), kind)

async function shots(page: Page, info: TestInfo, name: string) {
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.waitForTimeout(300)
    await page.screenshot({ path: `screenshots/${info.project.name}/bar-${name}-${scheme}.png` })
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

test('the call bar: an arrow opens its own menu, and a phone has Devices', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs calls with a real LiveKit')
  test.setTimeout(120_000)
  const phone = isPhone(info)
  const ada = unique(info, 'bar')
  await makeUser(baseURL!, ada, { displayName: 'Ada Obi' })
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Weekly planning', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC', talkMeeting: 'new' })
  const policy = watchPolicy(page)
  if (!phone) await page.setViewportSize({ width: 1440, height: 800 })
  await page.context().grantPermissions(['camera', 'microphone'])
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto(`/meet/${ev.talkMeeting}`)
  await page.getByRole('button', { name: /^(Start|Join)$/ }).click()
  const call = page.getByRole('dialog', { name: 'Call: Weekly planning' })
  const button = (name: string) => call.getByRole('button', { name, exact: true })
  await expect(button('Whiteboard')).toBeEnabled({ timeout: 30_000 })
  await expect(button('Breakout rooms')).toBeVisible()
  await shots(page, info, 'closed')
  const panel = page.getByRole('dialog', { name: 'Devices' })
  if (phone) {
    await expect(button('Choose microphone')).toHaveCount(0)
    await expect(button('Choose camera')).toHaveCount(0)
    await button('Devices').click()
    await expect(panel.getByRole('meter', { name: 'Microphone level' })).toBeVisible()
    await expect(panel.getByRole('button', { name: 'Test' })).toBeVisible()
    await shots(page, info, 'devices')
    await page.keyboard.press('Escape')
    await expect(panel).toHaveCount(0)
    expect(policy).toEqual([])
    return
  }
  await expect(button('Devices')).toHaveCount(0)

  // One height for all, the arrow against its button.
  const box = async (name: string) => (await button(name).boundingBox())!
  const [mic, arrow, leave] = [await box('Mute'), await box('Choose microphone'), await box('Leave')]
  expect(arrow.x - (mic.x + mic.width)).toBeLessThanOrEqual(1)
  for (const b of [arrow, await box('Turn camera off'), await box('Share screen'), await box('Chat'), leave]) {
    expect([b.y, b.height]).toEqual([mic.y, mic.height])
  }

  // By keyboard: the one in use has the focus, the arrows move, Escape
  // closes and gives the focus back, Tab goes on along the bar.
  const menu = page.getByRole('menu', { name: 'Microphone and Speaker' })
  await button('Choose microphone').focus()
  await page.keyboard.press('Enter')
  await expect(button('Choose microphone')).toHaveAttribute('aria-expanded', 'true')
  const mics = menu.getByRole('group', { name: 'Microphone' }).getByRole('menuitemradio')
  await expect(mics.and(page.locator('[aria-checked=true]'))).toHaveCount(1)
  await expect(mics.and(page.locator('[aria-checked=true]'))).toBeFocused()
  await expect(menu.getByRole('group', { name: 'Speaker' }).getByRole('menuitemradio').first()).toBeVisible()
  await page.keyboard.press('End')
  await expect(menu.getByRole('menuitem', { name: 'Test microphone and speaker' })).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(mics.first()).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(menu).toHaveCount(0)
  await expect(button('Choose microphone')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(menu).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(menu).toHaveCount(0)
  await expect(button('Turn camera off')).toBeFocused()

  // A choice is in use at once, and ticked the next time.
  await button('Choose microphone').click()
  await expect(menu).toBeInViewport({ ratio: 1 })
  expect((await menu.boundingBox())!.y + (await menu.boundingBox())!.height).toBeLessThanOrEqual(mic.y)
  await shots(page, info, 'microphone')
  const last = mics.last()
  const name = (await last.textContent())!
  await last.click()
  await expect(menu).toHaveCount(0)
  await button('Choose microphone').click()
  await expect(menu.getByRole('menuitemradio', { name, exact: true }).first()).toHaveAttribute('aria-checked', 'true')
  const kept = await page.evaluate(() => JSON.parse(localStorage.getItem('hearth.callDevices')!).audioinput)
  expect(await active(page, 'audioinput')).toBe(kept)
  // The arrow again, or a press elsewhere, closes it.
  await button('Choose microphone').click()
  await expect(menu).toHaveCount(0)
  await button('Choose microphone').click()
  await button('Raise hand').click()
  await expect(menu).toHaveCount(0)

  // The level and the speaker's test, one entry away.
  await button('Choose microphone').click()
  await menu.getByRole('menuitem', { name: 'Test microphone and speaker' }).click()
  await expect(panel.getByRole('meter', { name: 'Microphone level' })).toBeVisible()
  await expect(panel.getByLabel('Microphone', { exact: true })).toBeFocused()
  await panel.getByRole('button', { name: 'Test' }).click()
  await shots(page, info, 'devices')
  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(button('Choose microphone')).toBeFocused()

  const cameras = page.getByRole('menu', { name: 'Camera' })
  await button('Choose camera').click()
  await expect(cameras.getByRole('menuitemradio').and(page.locator('[aria-checked=true]'))).toHaveCount(1)
  await expect(cameras.getByRole('group', { name: 'Microphone' })).toHaveCount(0)
  await shots(page, info, 'camera')
  await page.keyboard.press('Escape')
  await button('Mute').click()
  await button('Turn camera off').click()
  await expect(button('Turn camera on')).toBeVisible()
  await page.mouse.move(700, 300)
  await shots(page, info, 'muted')
  await a.dispose()
  expect(policy).toEqual([])
})
