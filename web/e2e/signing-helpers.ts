// Helpers shared by the signing specs (signing.spec.ts,
// signing-legal.spec.ts).
import { expect, type Page } from '@playwright/test'
import { canvasOf, tool } from './pdfpage'

// signButton is the signer's Sign button: in the panel on wide screens,
// in the bar at the bottom on phones.
export function signButton(page: Page) {
  return page.locator('.sign-act-wide, .sign-act-bar .btn').filter({ visible: true }).getByText('Sign', { exact: true })
}

// A certificate signature opens the signed PDF. Check both ways to
// verify that file, including the permanent control after the toast.
export async function verifySigned(page: Page, id: number, via: 'toolbar' | 'toast' = 'toolbar') {
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`), { timeout: 60_000 })
  if (via === 'toast') {
    await page.locator('.toast').getByRole('button', { name: 'Verify', exact: true }).click()
  } else {
    await expect(page.locator(canvasOf(1)).first()).toBeVisible({ timeout: 30_000 })
    await expect(page.locator('.pdf-name')).not.toBeEmpty()
    const tools = page.getByRole('toolbar', { name: 'PDF tools' })
    if (await tools.getByRole('button', { name: 'More', exact: true }).isVisible()) {
      await tool(page, 'Verify signatures')
    } else {
      await tools.getByRole('button', { name: 'Signatures', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Verify signatures' }).click()
    }
  }
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/verify\\?file=${id}$`))
}
