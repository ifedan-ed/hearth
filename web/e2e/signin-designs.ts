// Shared steps for the signed-out pages' tests: the three sign-in designs
// (Theming, "Sign-in design"; web/src/screens/signin), set through the
// admins' API, and how each stages the way to the password.
import { expect, type Page } from '@playwright/test'
import { adminPassword, api } from './helpers'

export const designs = ['split', 'card', 'photo'] as const
export type Design = (typeof designs)[number]

// What each design calls its card (the surface the form stands on).
export const surface: Record<Design, string> = { split: '.sx-split-pane', card: '.sx-card-box', photo: '.sx-photo-card' }

// theme changes the instance's theming as an admin would in Theming:
// the given fields over the stored ones.
export async function theme(baseURL: string, patch: Record<string, unknown>, background?: Buffer) {
  const admin = await api(baseURL, 'admin', adminPassword())
  if (background) await admin.raw('PUT', '/theming/images/background', background, 'image/jpeg')
  const { images: _, ...now } = await admin.call('GET', '/theming')
  await admin.call('PUT', '/theming', { ...now, ...patch })
  await admin.dispose()
}

// plain puts the instance back as the other tests expect it: the default
// design, no slogan, links, background or logo of an admin's.
export async function plain(baseURL: string) {
  const admin = await api(baseURL, 'admin', adminPassword())
  const { images, ...now } = await admin.call('GET', '/theming')
  await admin.call('PUT', '/theming', { ...now, name: 'Hearth', slogan: '', primary: '#0082c9', imprintUrl: '', privacyUrl: '', backgroundKind: 'default', backgroundColor: '#0082c9', signinDesign: 'split' })
  for (const kind of Object.keys(images ?? {})) await admin.call('DELETE', `/theming/images/${kind}`)
  await admin.dispose()
}

// open loads the sign-in page and waits for the design's own page.
export async function open(page: Page, design: Design) {
  await page.goto('/')
  await expect(page.locator(`.sx-${design}`)).toBeVisible()
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
}

// toPassword brings the page to where the password is asked, however the
// design stages it, with the username typed.
export async function toPassword(page: Page, design: Design, login: string) {
  if (design === 'photo' && await page.getByRole('button', { name: 'Use a password' }).isVisible()) await page.getByRole('button', { name: 'Use a password' }).click()
  await page.getByLabel('Username or email').fill(login)
  if (design === 'card') await page.getByRole('button', { name: 'Next' }).click()
  const pw = page.getByLabel('Password', { exact: true })
  await expect(pw).toBeVisible()
  return pw
}

// signInWith goes through the first step of any design.
export async function signInWith(page: Page, design: Design, login: string, pw: string) {
  await (await toPassword(page, design, login)).fill(pw)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}

// The least contrast (WCAG 2) of any text on the signed-out page as it
// now stands, measured on what is drawn: every element with text of its
// own is made transparent, the page is photographed, and each element's
// colour is compared with the pixels behind it. The figure for an
// element is the 5th percentile of its pixels' ratios (the worst part of
// what is behind it, while a few stray pixels do not decide). Dimmed,
// disabled controls are left out, as WCAG leaves them.
export async function leastContrast(page: Page): Promise<{ ratio: number; text: string }> {
  // The page at rest: a view still fading in, or colours still changing
  // with the theme, would be measured half way.
  await page.evaluate(() => Promise.race([
    Promise.all(document.getAnimations().filter((x) => x.effect?.getComputedTiming().iterations !== Infinity).map((x) => x.finished.catch(() => {}))),
    new Promise((r) => setTimeout(r, 2000)),
  ]))
  const found = await page.evaluate(() => {
    const out: { text: string; ink: string; box: { x: number; y: number; width: number; height: number } }[] = []
    for (const el of document.querySelectorAll<HTMLElement>('.sx *')) {
      const own = [...el.childNodes].some((c) => c.nodeType === 3 && c.textContent!.trim())
      if (!own || el.closest(':disabled, [aria-hidden="true"]')) continue
      const r = el.getBoundingClientRect()
      const s = getComputedStyle(el)
      if (r.width < 2 || r.height < 2 || s.visibility === 'hidden' || r.bottom <= 0 || r.top >= innerHeight) continue
      el.dataset.measured = '1'
      out.push({ text: el.textContent!.trim().slice(0, 40), ink: s.color, box: { x: r.x, y: r.y, width: r.width, height: r.height } })
    }
    // Through the CSSOM: the page's policy refuses injected style sheets.
    for (const el of document.querySelectorAll<HTMLElement>('[data-measured]')) {
      for (const p of ['color', '-webkit-text-fill-color', 'text-decoration-color']) el.style.setProperty(p, 'transparent', 'important')
      el.style.setProperty('text-shadow', 'none', 'important')
    }
    return out
  })
  const png = (await page.screenshot({ scale: 'css' })).toString('base64')
  return page.evaluate(async ({ png, found }) => {
    for (const el of document.querySelectorAll<HTMLElement>('[data-measured]')) {
      for (const p of ['color', '-webkit-text-fill-color', 'text-decoration-color', 'text-shadow']) el.style.removeProperty(p)
      delete el.dataset.measured
    }
    const img = new Image()
    img.src = 'data:image/png;base64,' + png
    await img.decode()
    const c = document.createElement('canvas')
    c.width = img.width
    c.height = img.height
    const g = c.getContext('2d')!
    g.drawImage(img, 0, 0)
    const lin = (v: number) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)
    const lum = (r: number, gg: number, b: number) => 0.2126 * lin(r) + 0.7152 * lin(gg) + 0.0722 * lin(b)
    let least = { ratio: Infinity, text: '' }
    for (const { text, ink, box } of found) {
      const m = /^rgba?\((\d+(?:\.\d+)?), (\d+(?:\.\d+)?), (\d+(?:\.\d+)?)/.exec(ink)
      if (!m) throw new Error(`a colour this measure cannot read: ${ink} (${text})`)
      const li = lum(+m[1], +m[2], +m[3])
      const x = Math.max(0, Math.floor(box.x)), y = Math.max(0, Math.floor(box.y))
      const w = Math.min(c.width - x, Math.ceil(box.width)), h = Math.min(c.height - y, Math.ceil(box.height))
      if (w < 1 || h < 1) continue
      const d = g.getImageData(x, y, w, h).data
      const ratios: number[] = []
      for (let i = 0; i < d.length; i += 4) {
        const l = lum(d[i], d[i + 1], d[i + 2])
        ratios.push((Math.max(l, li) + 0.05) / (Math.min(l, li) + 0.05))
      }
      ratios.sort((p, q) => p - q)
      const p5 = ratios[Math.floor(ratios.length * 0.05)]
      if (p5 < least.ratio) least = { ratio: p5, text }
    }
    return least
  }, { png, found })
}

// pressable is the size of a control as a finger finds it: how far from
// its centre a press still lands on it, each way (a drawn disc may be
// smaller than its press area).
export async function smallTargets(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const reach = (el: Element, dx: number, dy: number) => {
      const r = el.getBoundingClientRect()
      const cx = r.x + r.width / 2, cy = r.y + r.height / 2
      let n = 0
      while (n < 60) {
        const hit = document.elementFromPoint(cx + dx * (n + 1), cy + dy * (n + 1))
        if (!hit || !(hit === el || el.contains(hit))) break
        n++
      }
      return n
    }
    return [...document.querySelectorAll<HTMLElement>('.sx a, .sx button, .sx input:not(.sx-offstage)')].filter((e) => e.offsetParent && e.getBoundingClientRect().bottom <= innerHeight).map((e) => {
      const w = reach(e, -1, 0) + reach(e, 1, 0) + 1, h = reach(e, 0, -1) + reach(e, 0, 1) + 1
      return w < 44 || h < 44 ? `${(e.getAttribute('aria-label') || e.textContent || (e as HTMLInputElement).name).trim().slice(0, 24)} ${w}x${h}` : ''
    }).filter(Boolean)
  })
}
