// The PDF workspace's panels laid out cleanly (Maintainer, 2026-11-25: "Replace
// all" sat on top of "Replace with", with no space between): every panel
// (Pages, Search, Edit, Prepare form, Redact, Document, More tools), on a
// computer (beside the page), on phones (the sheet at the bottom) and on an
// iPhone in WebKit, light and dark. No control may overlap another, nothing
// may stick out of the panel sideways, and the panels carry no hint text
// (AGENTS.md: label and control only). Screenshots of each go to
// screenshots/pdf-panels/.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test } from '@playwright/test'
import { isPhone } from './helpers'
import { open, panelOverlaps as overlaps, person } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(180_000)

// The panels, by their buttons in the tool row.
const panels = ['Pages', 'Search', 'Edit text and pictures', 'Prepare form', 'Redact', 'Document', 'More tools']

// Hint sentences that once stood in the panels and the bar above the page.
const hints = [/Click into/i, /Click a page, then/i, /Click where it goes/i, /Drag a box/i, /Text keeps its font/i,
  /Scanned pages have no text/i, /Click pages to pick/i, /Fill in fields on the page/i, /Drag over the page/i,
  /Makes scanned pages searchable/i, /The new files go next/i]

for (const scheme of ['light', 'dark'] as const) {
  test(`the PDF workspace's panels: no overlaps, nothing outside, no hints (${scheme})`, async ({ page, baseURL }, info) => {
    await page.emulateMedia({ colorScheme: scheme })
    const s = await person(page, info, baseURL!, `panels${scheme}`)
    const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
    await open(page, id)
    const tools = page.getByRole('toolbar', { name: 'PDF tools' })
    for (const label of panels) {
      await tools.getByRole('button', { name: label, exact: true }).click()
      const panel = page.locator('aside.pdf-panel')
      await expect(panel).toBeVisible()
      // The panel's code loads when it opens.
      await expect(panel.locator('.pdf-panel-head h2')).toBeVisible()
      await page.waitForTimeout(300)
      // (The Edit panel's other states, a picture selected, cropping and
      // new text: pdf-edit.spec.ts.)
      // The sheet on a phone scrolls: its whole content is checked, top
      // and bottom.
      for (const end of ['top', 'bottom'] as const) {
        await panel.evaluate((p, end) => { p.scrollTop = end === 'top' ? 0 : p.scrollHeight }, end)
        expect(await overlaps(page), `${label} (${end})`).toEqual([])
      }
      const where = label.replace(/\W+/g, '-').toLowerCase()
      await page.screenshot({ path: `screenshots/pdf-panels/${info.project.name}-${scheme}-${where}.png` })
      const text = (await page.locator('main').innerText()).replace(/\s+/g, ' ')
      for (const h of hints) expect(text, `${label}: hint text ${h}`).not.toMatch(h)
      // Closing it on a phone gives the page back; on a computer the next
      // tool replaces it.
      if (isPhone(info)) await panel.getByRole('button', { name: 'Close panel' }).click()
    }
  })
}
