// Helpers shared by the signing specs (signing.spec.ts,
// signing-legal.spec.ts).
import type { Page } from '@playwright/test'

// signButton is the signer's Sign button: in the panel on wide screens,
// in the bar at the bottom on phones.
export function signButton(page: Page) {
  return page.locator('.sign-act-wide, .sign-act-bar .btn').filter({ visible: true }).getByText('Sign', { exact: true })
}
