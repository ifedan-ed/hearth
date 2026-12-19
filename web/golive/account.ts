import type { Page } from '@playwright/test'

// Sign in through each browser's own cookie jar. A failed request must
// never print a password, session headers, response body or document URL.
export async function account(page: Page, origin: string, login: string) {
  let csrf = ''
  const call = async (method: string, path: string, data?: unknown) => {
    const response = await page.request.fetch('/api/v1' + path, {
      method, data, maxRedirects: 0, headers: { Origin: origin, ...(csrf ? { 'X-CSRF-Token': csrf } : {}) },
    }).catch(() => { throw new Error('Go-live request failed') })
    if (!response.ok()) throw new Error(`${method} request returned HTTP ${response.status()}`)
    if (response.status() === 204) return
    return response.json().catch(() => { throw new Error('Expected a Hearth API response') })
  }
  const boot = await call('POST', '/auth/signin', { login, password: process.env.GOLIVE_PASSWORD })
  if (!boot?.signedIn || !boot.csrf || !boot.user?.id || boot.user.isAdmin !== false || boot.user.kind !== 'user') {
    throw new Error('The live check requires ordinary temporary accounts')
  }
  csrf = boot.csrf
  return { id: boot.user.id as number, call }
}
