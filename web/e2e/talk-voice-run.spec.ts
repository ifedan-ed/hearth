// Voice messages back to back play one after another (as WhatsApp, and
// the apps): Ada sends two; Ben sees both unplayed, plays the first, and
// the second plays on by itself, each losing its dot as it starts.
// Chromium with its stand-in microphone, as talk-plus.spec. Screenshot tv1.
import { chromium, expect, test } from '@playwright/test'
import { isIPhone, shot } from './helpers'
import { pair } from './talkpair'

test('talk: voice messages back to back play on, each marked played', async ({ browser, baseURL }, info) => {
  test.skip(isIPhone(info), 'Chromium\'s stand-in microphone')
  test.setTimeout(150_000)
  void browser
  const chrome = await chromium.launch({ args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required'] })
  const { ada, ben } = await pair(chrome, baseURL!, info, 'vr', { permissions: ['microphone'] })
  for (let i = 0; i < 2; i++) {
    await ada.page.getByRole('button', { name: 'Record voice message' }).click()
    await expect(ada.page.getByRole('timer')).toHaveText(/0:0[1-9]/, { timeout: 10_000 })
    await ada.page.getByRole('button', { name: 'Send voice message' }).click()
    await expect(ada.page.getByRole('group', { name: 'Voice message' })).toHaveCount(i + 1)
  }
  const notes = ben.page.getByRole('group', { name: 'Voice message' })
  await expect(notes).toHaveCount(2)
  await expect(ben.page.getByRole('img', { name: 'Not played' })).toHaveCount(2)
  await notes.first().getByRole('button', { name: 'Play', exact: true }).click()
  await expect(notes.first().getByRole('img', { name: 'Not played' })).toHaveCount(0)
  // The second plays by itself once the first has ended.
  await expect(notes.nth(1).getByRole('img', { name: 'Not played' })).toHaveCount(0, { timeout: 20_000 })
  await shot(ben.page, info, 'tv1-voice-run')
  for (const p of [ada, ben]) await p.ctx.close()
  await chrome.close()
})
