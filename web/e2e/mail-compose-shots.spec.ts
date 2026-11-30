// Screenshots of the composer for comparing one build with another: the
// composer, its toolbar, a table, an inline picture, full window and the
// signature settings, light and dark, at desktop, phone and iPhone
// (WebKit). It runs only when MAIL_COMPOSE_SHOTS names the folder to fill
// (docs/progress.md, 2026-11-27 composer), and it works against the
// composer before and after the 2026-11-27 rebuild: where a control is not
// there, it shows what that build does instead (a pasted table, a dropped
// picture becoming an attachment, the larger window, the settings page).
import { expect, test, type Locator, type Page } from '@playwright/test'
import { isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'
import { boxes, connect, openMail } from './mail'

const dir = process.env.MAIL_COMPOSE_SHOTS ?? ''

/** Saves a picture as <dir>/<project>-<name>-<scheme>.png. */
async function snap(target: Page | Locator, project: string, name: string, scheme: string) {
  await (target as Page).waitForTimeout?.(150)
  await target.screenshot({ path: `${dir}/${project}-${name}-${scheme}.png` })
}

/** Drops a 320x180 picture onto the editor, as from the desktop. */
async function dropPicture(page: Page, area: Locator) {
  await area.evaluate(async (el) => {
    const c = document.createElement('canvas')
    c.width = 320
    c.height = 180
    const g = c.getContext('2d')!
    const grad = g.createLinearGradient(0, 0, 320, 180)
    grad.addColorStop(0, '#2f6fde')
    grad.addColorStop(1, '#25b38a')
    g.fillStyle = grad
    g.fillRect(0, 0, 320, 180)
    g.fillStyle = '#fff'
    g.font = 'bold 28px sans-serif'
    g.fillText('Space plan', 24, 100)
    const blob: Blob = await new Promise((r) => c.toBlob((b) => r(b!), 'image/png'))
    const dt = new DataTransfer()
    dt.items.add(new File([blob], 'space-plan.png', { type: 'image/png' }))
    const r = el.getBoundingClientRect()
    const at = { clientX: r.left + 20, clientY: r.bottom - 6, bubbles: true, cancelable: true, dataTransfer: dt }
    el.dispatchEvent(new DragEvent('dragover', at))
    el.dispatchEvent(new DragEvent('drop', at))
  })
  await page.waitForTimeout(800)
}

test('composer screenshots', async ({ page, baseURL }, info) => {
  test.skip(!dir, 'MAIL_COMPOSE_SHOTS not set')
  test.setTimeout(240_000)
  const [one] = boxes()
  const who = unique(info, 'shots')
  await makeUser(baseURL!, who, { displayName: 'Sam Shots' })
  await connect(baseURL!, who, password, [one])
  const project = info.project.name
  await signIn(page, who, password)
  await signedIn(page)
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await openMail(page)
    await page.getByRole('button', { name: 'New message' }).first().click()
    const compose = page.getByRole('dialog', { name: 'New message' })
    await compose.getByRole('combobox', { name: 'To' }).fill('ann@example.org')
    await compose.getByRole('combobox', { name: 'To' }).press('Enter')
    await compose.getByLabel('Subject').fill('Space visit on Thursday')
    const area = compose.getByRole('textbox', { name: 'Message' })
    await area.click()
    await page.keyboard.type('Hello Ann,')
    await page.keyboard.press('Enter')
    await page.keyboard.type('Here are the plans for Thursday. The table has the times; the picture is the space.')
    await page.keyboard.press('Enter')
    await snap(page, project, 'composer', scheme)
    const bar = compose.getByRole('toolbar', { name: 'Formatting' })
    await snap(bar, project, 'toolbar', scheme)

    // A table: the new composer's Insert table; before it, what a pasted
    // table becomes in the old editor (its only way to have one).
    // On a phone, Table is in the More sheet.
    const moreButton = bar.getByRole('button', { name: 'More formatting' })
    if (await moreButton.count()) await moreButton.click()
    const tableButton = compose.getByRole('button', { name: 'Table' })
    if (await tableButton.count()) {
      await tableButton.click()
      await page.getByRole('menu', { name: 'Table' }).getByRole('menuitem', { name: '3 by 3' }).click()
      const cells = ['Time', 'What', 'Where', '09:00', 'Arrive', 'Gate A', '10:30', 'Walk round', 'North side']
      for (const [i, cell] of cells.entries()) {
        await page.keyboard.type(cell)
        // Tab in the last cell would add a row.
        if (i < cells.length - 1) await page.keyboard.press('Tab')
      }
      if (await bar.getByRole('dialog', { name: 'More formatting' }).count()) {
        await snap(page, project, 'more', scheme)
        await bar.getByRole('button', { name: 'Done' }).click()
      }
    } else {
      // Built from nodes: the page's Trusted Types rule refuses HTML strings.
      await area.evaluate((el) => {
        const table = document.createElement('table')
        table.setAttribute('border', '1')
        for (const cells of [['Time', 'What', 'Where'], ['09:00', 'Arrive', 'Gate A'], ['10:30', 'Walk round', 'North side']]) {
          const tr = table.insertRow()
          for (const c of cells) tr.insertCell().textContent = c
        }
        el.append(table)
        el.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    await snap(compose, project, 'table', scheme)

    // A picture dropped into the text.
    await dropPicture(page, area)
    await snap(compose, project, 'picture', scheme)

    // Full window (on a phone the composer is the whole screen already).
    if (!isPhone(info)) {
      const full = compose.getByRole('button', { name: /^(Full window|Larger)$/ })
      await full.click()
      await snap(page, project, 'fullwindow', scheme)
      await compose.getByRole('button', { name: /^(Smaller|Exit full window)$/ }).click()
    }
    await compose.getByRole('button', { name: 'Discard' }).click()
    await expect(compose).toHaveCount(0)

    // Signature settings, or the settings page where they would be.
    await page.goto('/mail/settings/signatures')
    await page.waitForTimeout(600)
    if (!(await page.getByRole('heading', { name: 'Signatures' }).count())) await page.goto('/mail/settings')
    await page.waitForTimeout(600)
    await snap(page, project, 'signatures', scheme)
  }
})
