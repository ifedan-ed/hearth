// Talk's sticker packs from Telegram (docs/talk-stickers.md), on desktop,
// phone and iPhone (WebKit). The server brings packs in from the stand-in
// Bot API scripts/e2e-server.sh starts (scripts/standin-telegram: drawn
// shapes, never Telegram itself). Each test asks for its pack under a
// name of its own ("<set>_x<tag>"), so runs side by side each bring one
// in and removing it touches nobody else's.
//
// Covers: a pack added in the picker by its link and converted while the
// picker shows it filling; a still, an animated and a video sticker as
// plain images; search by emoji and by an emoji's name; a sticker sent
// with one tap and received in a second browser, in an Encrypted and in
// a Standard chat, with no bubble, at 160 pixels, its time underneath; an
// animated sticker moving only while on screen; recents; a second
// person adding the server's copy at once and taking it out of their own
// picker alone; the order; the admins' list with sizes and their removal
// for everyone; a pack an admin adds for everyone, in a second person's
// picker without adding it, hidden and shown again, turned off and
// removed; and the time to open a pack of 120 on a phone profile.
// Screenshots sk1-sk13.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { openTalk, pair, person, say } from './talkpair'

const openPicker = async (page: Page) => {
  await page.getByRole('button', { name: 'GIFs and stickers' }).click()
  const picker = page.getByRole('dialog', { name: 'GIFs and stickers' })
  await picker.getByRole('tab', { name: 'Stickers' }).click()
  return picker
}

// loaded: every sticker picture in sight has come and is a real picture.
const loaded = (page: Page, within: string) =>
  expect.poll(() => page.evaluate((sel) => {
    const seen = [...document.querySelectorAll<HTMLImageElement>(`${sel} img`)].filter((i) => {
      const r = i.getBoundingClientRect()
      return r.width > 0 && r.bottom > 0 && r.top < innerHeight
    })
    return seen.length > 0 && seen.every((i) => i.complete && i.naturalWidth > 0)
  }, within), { timeout: 20_000 }).toBe(true)

// The sticker of a chat's last message, and the bubble it stands in.
const lastSticker = (page: Page) => page.locator('.talk-room .talk-msg img.talk-sticker').last()

// drawnAsSticker: no bubble behind it, 160 pixels, its time underneath.
async function drawnAsSticker(page: Page) {
  const img = lastSticker(page)
  await expect(img).toBeVisible()
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth)).toBeGreaterThan(0)
  const look = await img.evaluate((i: HTMLImageElement) => {
    const bubble = i.closest('.talk-bubble')!
    const meta = bubble.querySelector('.talk-msg-meta')!
    const s = getComputedStyle(bubble)
    const tail = getComputedStyle(bubble, '::after').content
    return { w: i.getBoundingClientRect().width, h: i.getBoundingClientRect().height, bg: s.backgroundColor, pad: s.paddingTop, tail,
      under: meta.getBoundingClientRect().top >= i.getBoundingClientRect().bottom - 1 }
  })
  expect(look.w).toBe(160)
  expect(look.h).toBe(160)
  expect(look.bg).toBe('rgba(0, 0, 0, 0)')
  expect(look.pad).toBe('0px')
  expect(['none', 'normal']).toContain(look.tail)
  expect(look.under).toBe(true)
  // The time, once the message is sent.
  await expect(page.locator('.talk-room .talk-bubble:has(> .talk-sticker) .talk-msg-meta').last()).toHaveText(/\d/)
}

// A pack of the test's own, brought in through the API as login, ready.
async function bringIn(baseURL: string, login: string, name: string) {
  const me = await api(baseURL, login, password)
  const { id } = (await me.call('POST', '/talk/sticker-sets', { link: `https://t.me/addstickers/${name}` })) as { id: number }
  type Sets = { sets: { id: number; state: string; error?: string; stickers: { id: number }[] }[] }
  let set: Sets['sets'][number] | undefined
  await expect.poll(async () => {
    set = ((await me.call('GET', '/talk/sticker-sets')) as Sets).sets.find((s) => s.id === id)
    return set?.state
  }, { timeout: 420_000, intervals: [500] }).not.toBe('fetching')
  await me.dispose()
  expect(set?.state, set?.error).toBe('ready')
  return set!
}

test('talk stickers: add a pack, send and receive in both kinds of chat, remove', async ({ browser, baseURL }, info) => {
  test.setTimeout(300_000)
  const { a, b, ada, ben, adaName, benName } = await pair(browser, baseURL!, info, 'sk')
  const name = `HearthShapes_x${unique(info, 's')}`
  // What Ada's browser sends as messages, to see that an Encrypted chat's
  // carry no word of the sticker.
  const sent: string[] = []
  ada.page.on('request', (r) => {
    if (r.method() === 'POST' && /\/talk\/rooms\/\d+\/messages/.test(r.url())) sent.push(r.postData() ?? '')
  })

  // The Stickers tab with no pack yet: the field to add one.
  const picker = await openPicker(ada.page)
  await picker.getByLabel('Pack link').fill(`https://t.me/addstickers/${name}`)
  await shot(ada.page, info, 'sk1-add-pack')
  await picker.getByRole('button', { name: 'Add', exact: true }).click()
  // It fills as the server converts it: a still, an animation, a video.
  const pack = picker.getByRole('region', { name: 'Hearth shapes' })
  await expect(pack.getByRole('button')).toHaveCount(3, { timeout: 90_000 })
  await expect(pack.locator('.talk-sets-state')).toHaveCount(0, { timeout: 30_000 })
  // The pointer, left where Add was, may rest on a tile that has come in
  // under it; a mouse on an animated tile plays it, so move it away.
  await ada.page.mouse.move(0, 0)
  await expect(pack.locator('img:not([src$="/thumb"])')).toHaveCount(0)
  await loaded(ada.page, '.talk-media')
  // Each is a plain WebP image, the picker's a small still.
  const stills = await pack.locator('img').evaluateAll((imgs) => Promise.all((imgs as HTMLImageElement[]).map(async (i) => {
    const res = await fetch(i.src)
    const head = new Uint8Array(await res.clone().arrayBuffer())
    return { type: res.headers.get('content-type'), cache: res.headers.get('cache-control'), bytes: head.length, w: i.naturalWidth, anim: new TextDecoder('latin1').decode(head).includes('ANMF') }
  })))
  for (const s of stills) {
    expect(s.type).toBe('image/webp')
    expect(s.cache).toContain('immutable')
    expect(s.w).toBe(128)
    expect(s.anim).toBe(false)
    expect(s.bytes).toBeLessThan(20_000)
  }
  await shot(ada.page, info, 'sk2-picker')

  // Search: by the emoji, and by words of its name.
  const search = picker.getByRole('searchbox', { name: 'Search' })
  await search.fill('🟧')
  await expect(pack.getByRole('button')).toHaveCount(1)
  await search.fill('blue')
  await expect(pack.getByRole('button', { name: '🟦' })).toBeVisible()
  await expect(pack.getByRole('button')).toHaveCount(1)
  await search.fill('')
  await expect(pack.getByRole('button')).toHaveCount(3)

  // One tap sends the animated one into the Encrypted chat.
  await pack.getByRole('button', { name: '🟦' }).click()
  await expect(picker).toHaveCount(0)
  await drawnAsSticker(ada.page)
  await drawnAsSticker(ben.page)
  // Ben never added the pack; his browser shows the server's animated
  // WebP of it, 256 pixels, while it is on screen.
  const got = lastSticker(ben.page)
  await expect(got).toHaveAttribute('src', /\/api\/v1\/talk\/sticker-sets\/stickers\/\d+$/)
  await expect.poll(() => got.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(256)
  expect(await got.evaluate(async (i: HTMLImageElement) => new TextDecoder('latin1').decode(await (await fetch(i.src)).arrayBuffer()).includes('ANMF'))).toBe(true)
  if (!isPhone(info)) await expect(ben.page.getByRole('listitem').filter({ hasText: adaName }).first()).toContainText('Sticker')
  await shot(ben.page, info, 'sk3-received-encrypted')
  expect(sent.length).toBeGreaterThan(0)
  for (const body of sent) expect(body).not.toMatch(/sticker|image\/webp|🟦/)

  // The still one too, from Recent this time after the first.
  const again = await openPicker(ada.page)
  await again.getByRole('region', { name: 'Hearth shapes' }).getByRole('button', { name: '🟢' }).click()
  await drawnAsSticker(ben.page)
  await expect.poll(() => lastSticker(ben.page).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(320)

  // An animated sticker moves only while it is on screen: scrolled away
  // it is its small still, back in sight the animation again.
  // (Each line ends in a stop: "Line 3" and its time read as "Line 307:57".)
  for (let i = 1; i <= 30; i++) await say(ada.page, info, `Line ${i}.`)
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Line 30.' })).toBeVisible()
  const animated = ben.page.locator('.talk-room .talk-msg img.talk-sticker').first()
  await expect(animated).not.toBeInViewport()
  await expect(animated).toHaveAttribute('src', /\/thumb$/)
  await animated.scrollIntoViewIfNeeded()
  await expect(animated).toHaveAttribute('src', /\/stickers\/\d+$/)

  // A Standard chat with the same person: the button opens on Stickers
  // (the tab used last), the sticker is among the recent ones.
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Back to chats' }).click()
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: benName }).getByRole('button').click()
  await dlg.getByRole('tab', { name: 'Standard' }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.page.locator('.talk-room-head').getByRole('img', { name: 'Standard' })).toBeVisible()
  await ada.page.getByRole('button', { name: 'GIFs and stickers' }).click()
  const std = ada.page.getByRole('dialog', { name: 'GIFs and stickers' })
  await expect(std.getByRole('tab', { name: 'Stickers' })).toHaveAttribute('aria-selected', 'true')
  const recent = std.getByRole('region', { name: 'Recent' })
  await expect(recent.getByRole('button')).toHaveCount(2)
  await loaded(ada.page, '.talk-media')
  await shot(ada.page, info, 'sk4-recent')
  await recent.getByRole('button', { name: '🟦' }).click()
  await drawnAsSticker(ada.page)
  if (isPhone(info)) await ben.page.getByRole('button', { name: 'Back to chats' }).click()
  await ben.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').first().click()
  await expect(ben.page.locator('.talk-room-head').getByRole('img', { name: 'Standard' })).toBeVisible()
  await drawnAsSticker(ben.page)
  await shot(ben.page, info, 'sk5-received-standard')

  // Ben adds the pack by its name: the server has it, so it is his at
  // once. Taking it out again is his alone.
  const his = await openPicker(ben.page)
  await his.getByLabel('Pack link').fill(name)
  await his.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(his.getByRole('region', { name: 'Hearth shapes' }).getByRole('button')).toHaveCount(3)
  await his.getByRole('button', { name: 'Packs', exact: true }).click()
  await expect(his.getByRole('list', { name: 'Packs' }).getByRole('listitem')).toContainText(['Hearth shapes'])
  await expect(his.getByRole('list', { name: 'Packs' })).toContainText('3 stickers')
  await shot(ben.page, info, 'sk6-packs')
  await his.getByRole('button', { name: 'Remove Hearth shapes' }).click()
  await expect(his.getByRole('list', { name: 'Packs' }).getByRole('listitem')).toHaveCount(0)
  await his.getByRole('button', { name: 'Back to stickers' }).click()
  await expect(his.getByRole('region', { name: 'Hearth shapes' })).toHaveCount(0)
  await ben.page.keyboard.press('Escape')
  const hers = await openPicker(ada.page)
  await expect(hers.getByRole('region', { name: 'Hearth shapes' }).getByRole('button')).toHaveCount(3)
  await ada.page.keyboard.press('Escape')

  // The admins see the pack with its size and its people, and remove it
  // for everyone: it leaves Ada's picker, and a sticker already sent
  // says it is no longer available.
  const ctx = await browser.newContext({ ...info.project.use })
  const admin = await ctx.newPage()
  watchPolicy(admin)
  await signIn(admin, 'admin', adminPassword())
  await signedIn(admin)
  await admin.goto('/admin/talk')
  const row = admin.getByRole('region', { name: 'Hearth shapes' }).filter({ hasText: `added by ${a}` })
  await expect(row).toContainText(/3 stickers · \d+(\.\d)? (KB|MB) · 1 person/)
  await row.scrollIntoViewIfNeeded()
  await shot(admin, info, 'sk7-admin')
  await row.getByRole('button', { name: 'Remove Hearth shapes' }).click()
  await admin.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(row).toHaveCount(0)
  await ctx.close()
  const after = await openPicker(ada.page)
  await expect(after.getByLabel('Pack link')).toBeVisible()
  await expect(after.getByRole('region', { name: 'Hearth shapes' })).toHaveCount(0)
  // (A browser that holds the picture keeps showing it; this one's kept
  // copies are set aside, as a device that never saw it: a routed request
  // is not answered from the browser's cache.)
  await ben.page.route('**/api/v1/talk/sticker-sets/stickers/**', (r) => r.continue())
  await ben.page.reload()
  await expect(ben.page.locator('.talk-room .talk-sticker.missing').first()).toHaveText('Sticker not available')
  await shot(ben.page, info, 'sk8-removed')
  for (const p of [ada, ben]) await p.ctx.close()
})

// The order of a person's packs, and a pack that Telegram does not have.
test('talk stickers: the order of packs, and a pack that is not there', async ({ browser, baseURL }, info) => {
  test.setTimeout(600_000)
  const login = unique(info, 'so')
  await makeUser(baseURL!, login, { displayName: `Ada ${login}` })
  const tag = unique(info, 'o')
  await bringIn(baseURL!, login, `HearthShapes_x${tag}`)
  await bringIn(baseURL!, login, `HearthTiny_x${tag}`)
  const ada = await person(browser, info, login)
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'Note to self' }).click()
  const picker = await openPicker(ada.page)
  // The person's packs in the picker, in order (their sections; uploaded
  // packs and Recent are other sections).
  const titles = (in_ = picker) => in_.locator('section[id^="talk-set-"]:not(#talk-set-recent)').evaluateAll((els) => els.map((e) => e.getAttribute('aria-label')))
  await expect.poll(() => titles()).toEqual(['Hearth shapes', 'Hearth tiny'])
  await picker.getByRole('button', { name: 'Packs', exact: true }).click()
  await picker.getByRole('button', { name: 'Move Hearth tiny up' }).click()
  await expect(picker.getByRole('list', { name: 'Packs' }).getByRole('listitem')).toContainText(['Hearth tiny', 'Hearth shapes'])
  // A name Telegram does not know: said in the pack's line; removable.
  await picker.getByLabel('Pack link').fill(`NoSuchPack_${tag}`)
  await picker.getByRole('button', { name: 'Add', exact: true }).click()
  await picker.getByRole('button', { name: 'Packs', exact: true }).click()
  const lost = picker.getByRole('list', { name: 'Packs' }).getByRole('listitem').filter({ hasText: 'Telegram has no pack of that name' })
  await expect(lost).toBeVisible({ timeout: 30_000 })
  await lost.scrollIntoViewIfNeeded()
  await shot(ada.page, info, 'sk9-not-there')
  await lost.getByRole('button', { name: /^Remove / }).click()
  await expect(lost).toHaveCount(0)
  // What is not a link or a name is refused in words.
  await picker.getByLabel('Pack link').fill('https://example.org/stickers')
  await picker.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(picker.getByRole('alert')).toContainText('Paste a pack')
  await picker.getByRole('button', { name: 'Back to stickers' }).click()
  await expect.poll(() => titles()).toEqual(['Hearth tiny', 'Hearth shapes'])
  // The order is kept: a new page shows it.
  await ada.page.reload()
  const again = await openPicker(ada.page)
  await expect.poll(() => titles(again)).toEqual(['Hearth tiny', 'Hearth shapes'])
  await ada.ctx.close()
})

// A pack for everyone: an admin adds it by its link in Administration,
// and a second person, who never added it, finds it in their picker;
// they hide it and show it again; the admin turns "for everyone" off and
// removes the pack. The pack is removed in any case at the end: while it
// is for everyone it is in every test person's picker.
test('talk stickers: a pack an admin adds for everyone', async ({ browser, baseURL }, info) => {
  test.setTimeout(300_000)
  const login = unique(info, 'se')
  await makeUser(baseURL!, login, { displayName: `Ben ${login}` })
  const name = `HearthTiny_x${unique(info, 'e')}`
  const ctx = await browser.newContext({ ...info.project.use })
  const admin = await ctx.newPage()
  watchPolicy(admin)
  try {
    await signIn(admin, 'admin', adminPassword())
    await signedIn(admin)
    await admin.goto('/admin/talk')
    await admin.getByLabel('Pack link').fill(`https://t.me/addstickers/${name}`)
    await shot(admin, info, 'sk10-admin-add-everyone')
    await admin.getByRole('button', { name: 'Add for everyone' }).click()
    const row = admin.getByRole('region', { name: 'Hearth tiny' }).filter({ hasText: 'added by admin' })
    await expect(row).toContainText(/2 stickers · \d+(\.\d)? (KB|MB) · For everyone/, { timeout: 120_000 })
    const on = row.getByRole('switch', { name: 'Hearth tiny for everyone' })
    await expect(on).toHaveAttribute('aria-checked', 'true')
    await row.scrollIntoViewIfNeeded()
    await shot(admin, info, 'sk11-admin-for-everyone')

    // Ben never added it: it is in his picker.
    const ben = await person(browser, info, login)
    await openTalk(ben.page)
    await ben.page.getByRole('button', { name: 'New', exact: true }).first().click()
    await ben.page.getByRole('menuitem', { name: 'Note to self' }).click()
    const picker = await openPicker(ben.page)
    await expect(picker.getByRole('region', { name: 'Hearth tiny' }).getByRole('button')).toHaveCount(2)
    await loaded(ben.page, '.talk-media')
    await shot(ben.page, info, 'sk12-picker-everyone')
    // Hidden from his picker, then shown again.
    await picker.getByRole('button', { name: 'Packs', exact: true }).click()
    await picker.getByRole('button', { name: 'Hide Hearth tiny' }).click()
    const hidden = picker.getByRole('list', { name: 'Hidden' })
    await expect(hidden.getByRole('listitem')).toHaveText(['Hearth tiny'])
    await expect(picker.getByRole('list', { name: 'Packs' }).getByRole('listitem')).toHaveCount(0)
    await shot(ben.page, info, 'sk13-hidden')
    await picker.getByRole('button', { name: 'Back to stickers' }).click()
    await expect(picker.getByRole('region', { name: 'Hearth tiny' })).toHaveCount(0)
    await picker.getByRole('button', { name: 'Packs', exact: true }).click()
    await picker.getByRole('list', { name: 'Hidden' }).getByRole('button', { name: 'Show Hearth tiny' }).click()
    await expect(picker.getByRole('region', { name: 'Hearth tiny' }).getByRole('button')).toHaveCount(2)
    await ben.ctx.close()

    // The admin turns it off (Ben, who showed it again, keeps his), then
    // removes it.
    await admin.reload()
    await on.click()
    await expect(on).toHaveAttribute('aria-checked', 'false')
    await expect(row).toContainText('1 person')
    await row.getByRole('button', { name: 'Remove Hearth tiny' }).click()
    await admin.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
    await expect(row).toHaveCount(0)
  } finally {
    const root = await api(baseURL!, 'admin', adminPassword())
    const { sets } = (await root.call('GET', '/admin/talk/sticker-sets')) as { sets: { id: number; name: string }[] }
    for (const p of sets.filter((p) => p.name === name.toLowerCase())) await root.call('DELETE', `/admin/talk/sticker-sets/${p.id}`)
    await root.dispose()
    await ctx.close()
  }
})

// Speed (docs/performance.md, "Talk: sticker packs"): a pack of 120
// opens fast on a phone, because the picker asks for the small stills of
// the stickers in sight only. On Chromium the phone is slowed as a
// mid-range one on a mobile network (4x processor, 1.6 Mbit/s, 150 ms),
// the profile appointments.spec uses.
test('talk stickers: a pack of 120 opens within its time', async ({ browser, baseURL }, info: TestInfo) => {
  test.setTimeout(600_000)
  const login = unique(info, 'sm')
  await makeUser(baseURL!, login, { displayName: `Ada ${login}` })
  const set = await bringIn(baseURL!, login, `HearthMany_x${unique(info, 'm')}`)
  expect(set.stickers.length).toBe(120)
  const ada = await person(browser, info, login)
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'Note to self' }).click()
  await expect(ada.page.getByRole('textbox', { name: 'Message' })).toBeVisible()
  // Stickers is the tab the button opens (used last).
  await ada.page.evaluate(() => localStorage.setItem('hearth-talk-media-tab', 'stickers'))
  const chromium = ada.page.context().browser()?.browserType().name() === 'chromium'
  if (chromium) {
    const cdp = await ada.ctx.newCDPSession(ada.page)
    await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 150, downloadThroughput: (1.6 * 1024 * 1024) / 8, uploadThroughput: (750 * 1024) / 8 })
    await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
  }
  const stills: string[] = []
  ada.page.on('request', (r) => {
    if (r.url().endsWith('/thumb')) stills.push(r.url())
  })
  const ms = await ada.page.evaluate(async () => {
    const began = performance.now()
    ;(document.querySelector('button[aria-label="GIFs and stickers"]') as HTMLElement).click()
    for (;;) {
      const pack = document.querySelector('section[aria-label="Hearth many"]')
      // In sight: inside the picker's scrolling box as it stands.
      const box = pack?.closest('.emoji-scroll')?.getBoundingClientRect()
      const seen = [...(pack?.querySelectorAll('button') ?? [])].filter((b) => {
        const r = b.getBoundingClientRect()
        return !!box && r.width > 0 && r.bottom > box.top + 4 && r.top < box.bottom - 4
      }).map((b) => b.querySelector('img'))
      if (pack?.querySelectorAll('button').length === 120 && seen.length >= 8 && seen.every((i) => i?.complete && i.naturalWidth > 0)) return Math.round(performance.now() - began)
      await new Promise((r) => requestAnimationFrame(r))
    }
  })
  console.log(`[talk-stickers] ${info.project.name}: a 120-sticker pack opened in ${ms} ms (${chromium ? 'phone profile: 4x processor, 1.6 Mbit/s, 150 ms' : 'unthrottled'}), ${stills.length} small stills fetched`)
  info.annotations.push({ type: 'opened-ms', description: String(ms) })
  // Only the stickers in sight (and the next rows the browser loads
  // ahead) are fetched, never the pack.
  expect(stills.length).toBeLessThan(60)
  expect(ms).toBeLessThan(chromium ? 4000 : 2500)
  await ada.ctx.close()
})
