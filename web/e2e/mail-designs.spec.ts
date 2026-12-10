// Every mail Hearth writes, in its one design (internal/mail/letter.go),
// as mail clients draw it: each golden HTML file of the Go tests
// (internal/**/testdata/mail) at a phone's and a computer's width, light,
// and the code and invitation mails dark too (Apple Mail and Outlook on
// the Mac and iPhone draw the mail's own dark palette). Pictures in
// screenshots/mail-designs. Each must fit the width, have its heading and
// at most one button that reads on its colour (WCAG AA), and a code must
// copy as the digits alone.
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test } from '@playwright/test'

const shots = 'screenshots/mail-designs'
const root = fileURLToPath(new URL('../../internal', import.meta.url))
const logo = 'data:image/png;base64,' + readFileSync(join(root, 'mail', 'logo.png')).toString('base64')

// mails lists every golden HTML file: its name and its path.
function mails(dir = root, out: { name: string; path: string }[] = []) {
  for (const e of readdirSync(dir)) {
    const p = join(dir, e)
    if (statSync(p).isDirectory()) mails(p, out)
    else if (p.endsWith('.html') && p.includes(join('testdata', 'mail'))) out.push({ name: e.replace(/\.html$/, ''), path: p })
  }
  return out
}

const dark = /^(signin-code|signing-code|signing-invite|event-invite|share)$/

test('every mail Hearth writes, at a phone\'s and a computer\'s width', async ({ page }, info) => {
  test.skip(info.project.name !== 'desktop' && info.project.name !== 'desktop-webkit', 'renderings are taken once per engine')
  const all = mails()
  expect(all.length).toBeGreaterThan(30)
  for (const m of all) {
    const html = readFileSync(m.path, 'utf8').replaceAll('cid:hearth-logo', logo)
    for (const width of [390, 900]) {
      for (const scheme of ['light', 'dark'] as const) {
        if (scheme === 'dark' && !dark.test(m.name)) continue
        await page.setViewportSize({ width, height: 800 })
        await page.emulateMedia({ colorScheme: scheme })
        await page.setContent(html)
        await expect(page.locator('h1'), m.name).toBeVisible()
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), `${m.name} at ${width}`).toBe(true)
        expect(await page.locator('img').evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth > 0), `${m.name}: the mark`).toBe(true)
        await page.screenshot({ path: `${shots}/${info.project.name}-${width}-${m.name}${scheme === 'dark' ? '-dark' : ''}.png`, fullPage: true })
      }
    }
    await page.emulateMedia({ colorScheme: 'light' })
    const buttons = page.locator('td[bgcolor] > a')
    expect(await buttons.count(), m.name).toBeLessThanOrEqual(1)
    if (await buttons.count()) {
      const ratio = await buttons.first().evaluate((el) => {
        const rgb = (c: string) => c.match(/\d+/g)!.slice(0, 3).map(Number)
        const lum = (c: number[]) => { const l = c.map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }); return 0.2126 * l[0] + 0.7152 * l[1] + 0.0722 * l[2] }
        const fg = lum(rgb(getComputedStyle(el).color)), bg = lum(rgb(getComputedStyle(el.parentElement!).backgroundColor))
        return (Math.max(fg, bg) + 0.05) / (Math.min(fg, bg) + 0.05)
      })
      expect(ratio, m.name).toBeGreaterThanOrEqual(4.5)
    }
    // A code selects and copies as its digits alone, however it is spaced.
    const code = page.locator('.hx-code')
    if (await code.count()) {
      const copied = await code.evaluate((el) => {
        const r = document.createRange()
        r.selectNodeContents(el)
        const s = getSelection()!
        s.removeAllRanges()
        s.addRange(r)
        return s.toString()
      })
      expect(copied, m.name).toMatch(/^\d{6}$/)
    }
  }
})
