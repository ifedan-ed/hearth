import { test, type Browser, type Page, type TestInfo } from '@playwright/test'

// Check the destination before sending even the temporary password. Permit
// a trailing slash but no path, URL credentials, query or fragment.
export function liveOrigin(value: string | undefined) {
  const url = value && URL.canParse(value) ? new URL(value) : null
  if (!url || url.protocol !== 'https:' || url.href !== url.origin + '/') {
    throw new Error('Go-live checks require a dedicated HTTPS origin')
  }
  return url.origin
}

// Keep the second browser on the same emulated device, without inheriting
// sign-in state or pre-granted permissions from the owner.
export function secondBrowser(browser: Browser, info: TestInfo, baseURL: string, timezoneId?: string) {
  const { viewport, screen, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  return browser.newContext({ baseURL, viewport, screen, userAgent, deviceScaleFactor, isMobile, hasTouch, locale: 'en-US', timezoneId })
}

// Browser errors can echo document URLs, meeting tickets and account
// identifiers. Give the reporter a specific step without its private data.
export async function privateStep<T>(name: string, work: () => Promise<T>): Promise<T> {
  return test.step(name, async () => {
    try { return await work() } catch { throw new Error(name + ' failed') }
  })
}

// Sign in through each browser's own cookie jar. A failed request must
// never print a password, session headers, response body or document URL.
export async function account(page: Page, origin: string, login: string) {
  if (liveOrigin(origin) !== origin || !login || !process.env.GOLIVE_PASSWORD) throw new Error('Missing temporary account settings')
  let csrf = ''
  const call = async (method: string, path: string, data?: unknown) => {
    const response = await page.request.fetch(origin + '/api/v1' + path, {
      method, data, maxRedirects: 0, timeout: 20_000, headers: { Origin: origin, ...(csrf ? { 'X-CSRF-Token': csrf } : {}) },
    }).catch(() => { throw new Error('Go-live request failed') })
    if (!response.ok()) throw new Error(`${method} request returned HTTP ${response.status()}`)
    if (response.status() === 204) return
    return response.json().catch(() => { throw new Error('Expected a Hearth API response') })
  }
  const boot = await call('POST', '/auth/signin', { login, password: process.env.GOLIVE_PASSWORD })
  if (!boot?.signedIn || !boot.csrf || !Number.isSafeInteger(boot.user?.id) || boot.user.id <= 0 ||
      boot.user.isAdmin !== false || boot.user.kind !== 'user') {
    throw new Error('The live check requires ordinary temporary accounts')
  }
  csrf = boot.csrf
  return { id: boot.user.id as number, call }
}
