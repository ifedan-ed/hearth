// What the PDF print specs share: seeing what Hearth hands to the
// browser's print dialog, and reading a PDF made for it.
import { expect, type Page, type TestInfo } from '@playwright/test'
import { isPhone } from './helpers'
import { tool } from './pdfpage'

type Seen = { printed: number; pdfs: Blob[] }

// record keeps every PDF the page makes an address for, and stands in for
// print() (which would open the system's dialog) in the page and in its
// frames. framed: whether the browser says it shows PDFs in a frame, by
// which Hearth chooses its way to print; unset, the browser's own answer.
export async function record(page: Page, framed?: boolean) {
  await page.addInitScript((framed) => {
    const w = window as unknown as Seen
    w.printed = 0
    w.pdfs = []
    window.print = () => { (window.top as unknown as Seen).printed++ }
    if (framed !== undefined) Object.defineProperty(Navigator.prototype, 'pdfViewerEnabled', { get: () => framed })
    const make = URL.createObjectURL
    URL.createObjectURL = (b: Blob) => {
      if (b instanceof Blob && b.type === 'application/pdf') w.pdfs.push(b)
      return make.call(URL, b)
    }
  }, framed)
}

export const printed = (page: Page) => page.evaluate(() => (window as unknown as Seen).printed)

// pressPrint presses the workspace's Print, where the width keeps it.
export async function pressPrint(page: Page, info: TestInfo) {
  if (isPhone(info)) await tool(page, 'Print')
  else await page.getByRole('button', { name: 'Print', exact: true }).click()
}

export const dialog = (page: Page) => page.getByRole('dialog', { name: 'Print', exact: true })

// send presses the dialog's Print and waits until print() was called.
export async function send(page: Page) {
  const before = await printed(page)
  await dialog(page).getByRole('button', { name: 'Print', exact: true }).click()
  await expect.poll(() => printed(page), { timeout: 60_000 }).toBe(before + 1)
  await expect(dialog(page)).toBeHidden()
}

// lastPdf is the PDF made last.
export async function lastPdf(page: Page): Promise<Buffer> {
  const b64 = await page.evaluate(async () => {
    const bytes = new Uint8Array(await (window as unknown as Seen).pdfs.at(-1)!.arrayBuffer())
    let s = ''
    for (const b of bytes) s += String.fromCharCode(b)
    return btoa(s)
  })
  return Buffer.from(b64, 'base64')
}

// read is what a PDF holds, by pdf.js in Node: each page's text, size,
// and its annotations' kinds and values.
export async function read(pdf: Buffer) {
  const { getDocument } = await import('pdfjs-dist/legacy/build/pdf.mjs')
  const task = getDocument({ data: new Uint8Array(pdf), verbosity: 0 })
  const doc = await task.promise
  const pages = []
  for (let n = 1; n <= doc.numPages; n++) {
    const p = await doc.getPage(n)
    const text = (await p.getTextContent()).items.map((i) => ('str' in i ? i.str : '')).join(' ').trim()
    const { width, height } = p.getViewport({ scale: 1 })
    const notes = (await p.getAnnotations()).map((a) => ({ kind: a.subtype as string, value: a.fieldValue as unknown }))
    pages.push({ text, width, height, notes })
  }
  await task.destroy()
  return pages
}
