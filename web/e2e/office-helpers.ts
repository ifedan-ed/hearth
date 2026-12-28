// Shared steps for the Office tests (office.spec.ts, references-office.spec.ts):
// an API session for set-up, the admins' Office settings, a .docx's text,
// waiting for the editor and finding its frame, closing first-run tips,
// typing into the canvas.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { crc32, deflateRawSync } from 'node:zlib'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, request, type Frame, type Page } from '@playwright/test'
import { adminPassword, password } from './helpers'

// session signs in through the API, for set-up and checks.
export async function session(baseURL: string, login: string, pw = password) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password: pw } })
  expect(res.status()).toBe(200)
  const csrf = (await res.json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  return {
    ctx,
    json: async (method: string, path: string, data?: unknown) => {
      const r = await ctx.fetch('/api/v1' + path, { method, data, headers: h })
      if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
      return r.status() === 204 ? null : r.json()
    },
    // bytes reads a file; an error answer fails (it is never taken for
    // the file's content).
    bytes: async (path: string) => {
      const r = await ctx.get('/api/v1/files/content?path=' + encodeURIComponent(path))
      if (r.status() >= 400) throw new Error(`GET ${path}: ${r.status()} ${await r.text()}`)
      return r.body()
    },
    // put uploads a file and returns its entry (its id opens it in Office).
    put: async (path: string, data: Buffer) => {
      const r = await ctx.put('/api/v1/files/content?path=' + encodeURIComponent(path), { data, headers: h })
      if (r.status() >= 400) throw new Error(`PUT ${path}: ${r.status()} ${await r.text()}`)
      return r.json() as Promise<{ id: number }>
    },
  }
}

// setOffice changes the admins' Office settings (the password confirmed
// just before: the test server's confirmation lasts one minute).
export async function setOffice(admin: Awaited<ReturnType<typeof session>>, settings: unknown) {
  await admin.json('POST', '/auth/confirm', { password: adminPassword() })
  await admin.json('PUT', '/admin/office', settings)
  // The server keeps its settings for two seconds.
  await new Promise((r) => setTimeout(r, 2500))
}

// zipPart is one part of an Office file (a zip), as text. A file read
// while the engine's save is still writing it can be cut short: with no
// zip end record yet it is "nothing saved yet" (''), so a test polling
// with until() reads again instead of failing (the co-edit test failed so
// under load, 2026-11-27); a part the file lacks is '' too. Any other
// unzip error still throws.
export function zipPart(b: Buffer, part: string): string {
  if (!wholeZip(b)) return ''
  const dir = mkdtempSync(join(tmpdir(), 'office-e2e-'))
  try {
    writeFileSync(join(dir, 'f.zip'), b)
    return execFileSync('unzip', ['-p', join(dir, 'f.zip'), part], { maxBuffer: 1 << 26, stdio: ['ignore', 'pipe', 'ignore'] }).toString()
  } catch (e) {
    // unzip's 11: no such part in the file.
    if ((e as { status?: number }).status === 11) return ''
    throw e
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

// docText is the text of a .docx (its document.xml without the markup).
export const docText = (b: Buffer): string => zipPart(b, 'word/document.xml').replace(/<[^>]+>/g, '')

// wholeZip says whether b ends with a zip's end-of-central-directory
// record (signature PK\x05\x06, within the last 22 bytes plus the
// longest comment), which a zip writer puts down last.
function wholeZip(b: Buffer): boolean {
  const from = Math.max(0, b.length - 22 - 0xffff)
  return b.length >= 22 && b.subarray(from).lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06])) >= 0
}

// withParts is an Office file (a zip) with some parts' text replaced,
// the rest copied byte for byte: a test's documents start from the blank
// file Office makes (POST /office/new) and get their words this way. The
// zip is written whole here (deflated entries, one central directory):
// no zip tool is on the test machines, only unzip.
export function withParts(b: Buffer, change: Record<string, (text: string) => string>): Buffer {
  const dir = mkdtempSync(join(tmpdir(), 'office-e2e-'))
  try {
    writeFileSync(join(dir, 'f.zip'), b)
    const names = execFileSync('unzip', ['-Z1', join(dir, 'f.zip')]).toString().split('\n').filter((n) => n && !n.endsWith('/'))
    execFileSync('unzip', ['-q', join(dir, 'f.zip'), '-d', join(dir, 'x')])
    const files = names.map((name) => {
      let data = readFileSync(join(dir, 'x', name))
      if (change[name]) data = Buffer.from(change[name](data.toString()))
      return { name, data }
    })
    return zip(files)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

// zip writes files as a zip: each entry's local header and deflated
// bytes, then the central directory and its end record.
export function zip(files: { name: string; data: Buffer }[]): Buffer {
  const parts: Buffer[] = [], central: Buffer[] = []
  let offset = 0
  for (const f of files) {
    const name = Buffer.from(f.name), body = deflateRawSync(f.data), crc = crc32(f.data)
    const local = Buffer.alloc(30)
    local.writeUInt32LE(0x04034b50, 0); local.writeUInt16LE(20, 4); local.writeUInt16LE(8, 8)
    local.writeUInt32LE(crc, 14); local.writeUInt32LE(body.length, 18); local.writeUInt32LE(f.data.length, 22); local.writeUInt16LE(name.length, 26)
    const dirEntry = Buffer.alloc(46)
    dirEntry.writeUInt32LE(0x02014b50, 0); dirEntry.writeUInt16LE(20, 4); dirEntry.writeUInt16LE(20, 6); dirEntry.writeUInt16LE(8, 10)
    dirEntry.writeUInt32LE(crc, 16); dirEntry.writeUInt32LE(body.length, 20); dirEntry.writeUInt32LE(f.data.length, 24); dirEntry.writeUInt16LE(name.length, 28)
    dirEntry.writeUInt32LE(offset, 42)
    parts.push(local, name, body)
    central.push(dirEntry, name)
    offset += 30 + name.length + body.length
  }
  const dirBytes = Buffer.concat(central), end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(files.length, 8); end.writeUInt16LE(files.length, 10)
  end.writeUInt32LE(dirBytes.length, 12); end.writeUInt32LE(offset, 16)
  return Buffer.concat([...parts, dirBytes, end])
}

// loaded waits until the editor says the document is drawn, and returns
// how long the editor took from the open request (the frame's own count).
export async function loaded(page: Page): Promise<number> {
  const stage = page.locator('.office-stage[data-loaded-ms]')
  await expect(stage).toBeVisible({ timeout: 90_000 })
  return Number(await stage.getAttribute('data-loaded-ms'))
}

// editor is the frame holding the document's canvas (the engine nests
// its editor in a frame of its own page).
export async function editor(page: Page): Promise<Frame> {
  for (let i = 0; i < 100; i++) {
    let best: Frame | null = null
    let area = 0
    for (const f of page.frames()) {
      const a = await f.evaluate(() => Math.max(0, ...[...document.querySelectorAll('canvas')].map((c) => c.width * c.height))).catch(() => 0)
      if (a > area) { best = f; area = a }
    }
    if (best && area > 100_000) {
      const busy = await best.evaluate(() => [...document.querySelectorAll('#loading-mask, .asc-loadmask')].some((e) => (e as HTMLElement).offsetParent !== null)).catch(() => true)
      if (!busy) return best
    }
    await page.waitForTimeout(200)
  }
  throw new Error('no editor canvas')
}

// dismiss closes the editor's first-run tips, if any (the proof kit's
// list: hearth-office private/proof/lib.mjs).
export async function dismiss(page: Page) {
  const closers = ['button:has-text("Got it")', 'button:has-text("Skip")', '.ui-dialog-titlebar-close', 'button[aria-label="Close dialog"]']
  for (let round = 0; round < 6; round++) {
    let closed = false
    for (const f of page.frames()) {
      for (const sel of closers) {
        const el = f.locator(sel).first()
        if (await el.isVisible().catch(() => false)) {
          await el.click({ timeout: 2000 }).catch(() => {})
          closed = true
        }
      }
    }
    if (!closed) break
    await page.waitForTimeout(700)
  }
}

// canvasHash changes when what the editor draws changes.
export const canvasHash = (f: Frame) => f.evaluate(() => {
  let h = 0
  for (const c of document.querySelectorAll('canvas')) {
    if (c.width * c.height < 10000) continue
    const d = (c as HTMLCanvasElement).getContext('2d')!.getImageData(0, 0, c.width, c.height).data
    for (let i = 0; i < d.length; i += 16) h = (h * 31 + d[i] + d[i + 1] + d[i + 2]) | 0
  }
  return h
})

// type puts text at the start of the document.
export async function type(page: Page, text: string) {
  const box = await page.locator('.office-frame').boundingBox()
  await page.mouse.click(box!.x + box!.width / 2, box!.y + box!.height * 0.55)
  await page.keyboard.press('Control+Home')
  await page.keyboard.type(text, { delay: 30 })
  await page.keyboard.press('Enter')
}

// until polls fn until it is true.
export async function until(fn: () => Promise<boolean>, ms = 60_000) {
  const t0 = Date.now()
  while (Date.now() - t0 < ms) {
    if (await fn()) return true
    await new Promise((r) => setTimeout(r, 1000))
  }
  return false
}

