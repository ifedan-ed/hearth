// Walking the way back (back-everywhere.spec.ts, back-everywhere-apps.spec.ts): from a
// place something is opened, and the app's own Back (or Close), the
// browser's, which on a phone is the back gesture, and Escape are each
// tried; where they lead is held to the place itself, and the place to how
// it was left.
import { expect, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique } from './helpers'

export type Leg = {
  // Where one is, its address, and what opens from there.
  place: string
  at: string
  opens: string
  // before sets the list (a filter, words); kept looks that it is still so.
  before?: () => Promise<void>
  kept?: () => Promise<void>
  // open is pressed; shown is what tells that it opened.
  open: () => Locator
  shown: () => Locator | RegExp
  // back is the app's own way out (none: only the browser's).
  back?: () => Promise<void>
  // scroll: the element that scrolls (the window: 'window').
  scroll?: string
  // to: where it leads when that is not the place itself.
  to?: RegExp
  // escape: what Escape does: closes what opened, as Back, or nothing (a
  // page of its own stays).
  escape?: 'back' | 'stays'
  // browser: false where the browser's Back is not a way out of it (a
  // conversation beside its list, a dialog on a computer).
  browser?: boolean
}

export const here = (page: Page) => page.evaluate(() => location.pathname + location.search)
const scrollOf = (page: Page, sel: string) => page.evaluate((s) => s === 'window' ? scrollY : document.querySelector(s)?.scrollTop ?? -1, sel)

export async function walk(page: Page, info: TestInfo, legs: Leg[]) {
  const rows: Record<string, string>[] = []
  const wrong: string[] = []
  for (const leg of legs) {
    for (const way of [...(leg.back ? ['app'] : []), ...(leg.browser === false ? [] : ['browser']), ...(leg.escape ? ['escape'] : [])]) {
      const row: Record<string, string> = { place: leg.place, opens: leg.opens, way, to: '', kept: '' }
      rows.push(row)
      try {
        await page.goto(leg.at)
        await leg.before?.()
        const target = leg.open()
        // A long list draws only the rows in view.
        if (leg.scroll) {
          await page.waitForFunction((s) => {
            const el = s === 'window' ? document.documentElement : document.querySelector(s)
            return !!el && el.scrollHeight > el.clientHeight
          }, leg.scroll)
          for (let i = 0; i < 40 && !(await target.isVisible()); i++) {
            await page.evaluate((s) => new Promise<void>((ready) => {
              const el = s === 'window' ? window : document.querySelector(s)!
              el.scrollBy(0, innerHeight / 2)
              requestAnimationFrame(() => requestAnimationFrame(() => ready()))
            }), leg.scroll)
          }
        }
        await expect(target).toBeVisible({ timeout: 15_000 })
        if (leg.scroll) {
          await target.evaluate((el) => el.scrollIntoView({ block: 'center' }))
          // The place is noted a moment after the scroll settles.
          await page.waitForTimeout(400)
        }
        const from = await here(page)
        const y = leg.scroll ? await scrollOf(page, leg.scroll) : 0
        if (leg.scroll) expect(y, 'the list is long enough to scroll').toBeGreaterThan(50)
        await target.click()
        const shown = leg.shown()
        if (shown instanceof RegExp) await expect(page).toHaveURL(shown, { timeout: 15_000 })
        else await expect(shown).toBeVisible({ timeout: 15_000 })
        await page.waitForTimeout(500)
        if (way === 'escape' && leg.escape === 'stays') {
          const open = await here(page)
          await page.keyboard.press('Escape')
          await page.waitForTimeout(500)
          row.to = await here(page)
          row.kept = row.to === open && (shown instanceof RegExp || await shown.isVisible()) ? 'yes (stays)' : 'no: it closed'
          if (row.kept.startsWith('no')) wrong.push(`${leg.place}, ${leg.opens} (escape): closed to ${row.to}`)
          continue
        }
        if (way === 'app') await leg.back!()
        else if (way === 'escape') await page.keyboard.press('Escape')
        else await page.goBack()
        const right = async () => leg.to ? leg.to.test(await here(page)) : (await here(page)) === from
        await expect.poll(right, { timeout: 5_000 }).toBe(true).catch(() => {})
        row.to = await here(page)
        if (!(await right())) { wrong.push(`${leg.place}, ${leg.opens} (${way}): led to ${row.to}, not ${leg.to ?? from}`); continue }
        try {
          if (!(shown instanceof RegExp)) await expect(shown).toBeHidden({ timeout: 5_000 })
          if (leg.scroll) await expect.poll(async () => Math.abs((await scrollOf(page, leg.scroll!)) - y), { timeout: 6_000 }).toBeLessThanOrEqual(3)
          await leg.kept?.()
          row.kept = 'yes'
        } catch (e) {
          row.kept = `no: ${String(e).split('\n')[0].slice(0, 90)}${leg.scroll ? ` (scroll ${await scrollOf(page, leg.scroll)}, was ${y})` : ''}`
          wrong.push(`${leg.place}, ${leg.opens} (${way}): ${row.kept}`)
        }
      } catch (e) {
        row.kept = `not walked: ${String(e).split('\n').slice(0, 2).join(' ').slice(0, 160)}`
        wrong.push(`${leg.place}, ${leg.opens} (${way}): ${row.kept}`)
      }
    }
  }
  console.log(rows.map((r) => `| ${info.project.name} | ${r.place} | ${r.opens} | ${r.way} | ${r.to} | ${r.kept} |`).join('\n'))
  if (!process.env.BACK_SURVEY) expect(wrong).toEqual([])
}

export async function person(page: Page, baseURL: string, info: TestInfo, tag: string) {
  const who = unique(info, tag)
  await makeUser(baseURL, who)
  const a = await api(baseURL, who, password)
  return { who, a, enter: async () => { await signIn(page, who, password); await signedIn(page) } }
}

export const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name, exact: true })
// The bar's back arrow, whatever its words ("Back", "Back to Files").
export const arrow = (page: Page) => () => button(page, /^Back/).first().click()
