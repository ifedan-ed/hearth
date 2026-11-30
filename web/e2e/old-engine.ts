// Older engines, simulated: the built-ins web/src/lib/compat fills in
// (scripts/compat-list.mjs, `filled`) are deleted before any of the
// page's scripts runs, and at the head of pdf.js's worker, so the page
// and the worker see what Chrome 109, Android WebView 124, Firefox ESR
// 128 or iOS 18.0 see, and only Hearth's own fills can make them work.
// Without them, pdf.js stops at its first line (`Iterator.prototype`)
// or at its first getOrInsertComputed: the blank page Android WebView 124
// drew on 2026-11-30.
//
// The old-* projects (playwright.config.ts) run e2e/old-engine.spec.ts
// so; with E2E_OLD_ENGINE=1 they run the PDF workspace's, the reader's
// and the PDF editor's whole specs too, which call oldEngine(test).
import type { BrowserContext, Page, TestInfo, test as base } from '@playwright/test'
import { builtins } from '../scripts/compat-list.mjs'

const filled: string[] = (builtins as { filled?: string[] }[]).flatMap((b) => b.filled ?? [])

// strip deletes the given built-ins. It runs as an init script (a page)
// and as the worker's first line, so it is written for both: no closure,
// its list passed in. Owners are found before anything is deleted, since
// Iterator.from lives on the global Iterator that goes too.
function strip(paths: string[]) {
  const g = globalThis as unknown as Record<string, Record<string, unknown>>
  const found = paths.map((p) => {
    const parts = p.split('.')
    const key = parts.pop()!
    let owner: Record<string, unknown> | undefined = g as unknown as Record<string, unknown>
    for (const k of parts) owner = owner?.[k] as Record<string, unknown> | undefined
    return { owner, key }
  })
  for (const { owner, key } of found) if (owner) delete owner[key]
}
const stripSource = `(${strip.toString()})(${JSON.stringify(filled)});\n`

// isOld says whether this run plays an older engine (an old-* project).
export const isOld = (info: TestInfo) => info.project.name.startsWith('old-')

// simulateOldEngine sets a context up as an older engine: the page's
// built-ins taken away before its scripts run, and pdf.js's worker
// served with the same taken away first.
export async function simulateOldEngine(context: BrowserContext) {
  await context.addInitScript(stripSource)
  await context.route(/\/assets\/pdf\.worker-[\w-]+\.mjs$/, async (route) => {
    const res = await route.fetch()
    await route.fulfill({ response: res, body: stripSource + (await res.text()) })
  })
}

// oldEngine makes a spec play an older engine in the old-* projects.
export function oldEngine(test: typeof base) {
  test.beforeEach(async ({ context }, info) => {
    if (isOld(info)) await simulateOldEngine(context)
  })
}

// filledHere checks, on the page and in pdf.js's worker (which must be
// running: the page has opened a PDF), that the built-ins are Hearth's
// fills and not the engine's (so the run really played an older engine),
// and names any that are missing or native.
export async function filledHere(page: Page): Promise<string[]> {
  const check = (paths: string[]) => {
    const bad: string[] = []
    for (const p of paths) {
      let v: unknown = globalThis
      for (const k of p.split('.')) v = (v as Record<string, unknown> | undefined)?.[k]
      if (typeof v !== 'function') bad.push(`${p} missing`)
      else if (p !== 'Iterator' && /\[native code\]/.test(Function.prototype.toString.call(v))) bad.push(`${p} native`)
    }
    return bad
  }
  const out = (await page.evaluate(check, filled)).map((b) => `page: ${b}`)
  const workers = page.workers().filter((w) => /pdf\.worker-/.test(w.url()))
  if (!workers.length) out.push('no pdf.js worker to check')
  for (const w of workers) out.push(...(await w.evaluate(check, filled)).map((b) => `pdf.js worker: ${b}`))
  return out
}
