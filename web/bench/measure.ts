// One measurement of opening a page: time from navigation start until the
// screen is usable (the caller's condition, checked in the page), and the
// requests and bytes it took (bytes as sent over the wire, compressed).
import type { Page } from '@playwright/test'

export type Result = { usableMs: number; requests: number; bytes: number; jsBytes: number }

// usable: at least min elements match selector.
export type Usable = { selector: string; min: number }

export async function measure(page: Page, url: string, usable: Usable): Promise<Result> {
  let requests = 0
  let bytes = 0
  let jsBytes = 0
  const onDone = async (req: import('@playwright/test').Request) => {
    const sizes = await req.sizes().catch(() => null)
    if (!sizes) return
    requests++
    // A response served from the cache reports -1: nothing came over the wire.
    const body = Math.max(0, sizes.responseBodySize)
    bytes += body + Math.max(0, sizes.responseHeadersSize)
    if (req.resourceType() === 'script') jsBytes += body
  }
  page.on('requestfinished', onDone)
  await page.goto(url, { waitUntil: 'commit' })
  // A function, not a string: the pages' CSP forbids evaluating strings.
  const usableMs = await page.waitForFunction(
    (u: Usable) => document.querySelectorAll(u.selector).length >= u.min && performance.now(), usable,
    { timeout: 60_000, polling: 16 }).then((h) => h.jsonValue() as Promise<number>)
  // Let what the screen still loads at that point finish, so bytes count it.
  await page.waitForLoadState('networkidle').catch(() => {})
  page.off('requestfinished', onDone)
  return { usableMs: Math.round(usableMs), requests, bytes, jsBytes }
}
