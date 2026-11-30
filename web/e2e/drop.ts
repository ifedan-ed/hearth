// Dropping files and folders from a script. A real DataTransfer holds
// files only (no folder entries), so a drop of folders carries a stand-in
// of the browser's own shape: items with webkitGetAsEntry, folder entries
// whose createReader().readEntries answers in batches of 100 (as Chromium
// does) and file entries with file(). Files alone go in a real
// DataTransfer (dropFiles), as the browser makes them.
import type { Locator, Page } from '@playwright/test'

// at: a CSS selector on the page, or a Playwright locator (its first match).
const el = (page: Page, at: string | Locator) => (typeof at === 'string' ? page.locator(at) : at).first()

/** A folder as the stand-in drop builds it. */
export type Tree = { name: string; files: string[]; dirs: Tree[] }

/** Drag over the element (dragenter, dragover), without dropping: the overlay shows. */
export async function dragOver(page: Page, at: string | Locator) {
  await el(page, at).evaluate((target) => {
    const dt = new DataTransfer()
    dt.items.add(new File(['x'], 'x.txt', { type: 'text/plain' }))
    for (const type of ['dragenter', 'dragover']) target.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: dt }))
  })
}

/** Keep dragging over the element (dragover every 50 ms, as a browser
 * sends while the pointer is held there), for a screenshot of the overlay;
 * stopDrag ends it. */
export async function holdDrag(page: Page, at: string | Locator) {
  await el(page, at).evaluate((target) => {
    const dt = new DataTransfer()
    dt.items.add(new File(['x'], 'x.txt', { type: 'text/plain' }))
    const w = window as unknown as { heldDrag?: number }
    w.heldDrag = window.setInterval(() => target.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt })), 50)
  })
}

export async function stopDrag(page: Page) {
  await page.evaluate(() => clearInterval((window as unknown as { heldDrag?: number }).heldDrag))
}

/** Drop the trees (folders) onto the element matched by selector. */
export async function dropTree(page: Page, at: string | Locator, trees: Tree[]) {
  await el(page, at).evaluate((target, trees) => {
    type T = { name: string; files: string[]; dirs: T[] }
    const fileEntry = (name: string, path: string) => ({
      isFile: true, isDirectory: false, name,
      file: (ok: (f: File) => void) => ok(new File([`content of ${path}`], name, { type: 'text/plain' })),
    })
    const dirEntry = (t: T, path: string): object => ({
      isFile: false, isDirectory: true, name: t.name,
      createReader: () => {
        const all = [...t.files.map((f) => fileEntry(f, `${path}/${f}`)), ...t.dirs.map((d) => dirEntry(d, `${path}/${d.name}`))]
        let at = 0
        return { readEntries: (ok: (e: object[]) => void) => { const b = all.slice(at, at + 100); at += 100; setTimeout(() => ok(b)) } }
      },
    })
    const items = trees.map((t) => ({ kind: 'file', webkitGetAsEntry: () => dirEntry(t, t.name), getAsFile: () => null }))
    const dt = { items, files: [], types: ['Files'], getData: () => '', dropEffect: 'copy', effectAllowed: 'all' }
    for (const type of ['dragenter', 'dragover', 'drop']) {
      const ev = new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: new DataTransfer() })
      Object.defineProperty(ev, 'dataTransfer', { value: dt })
      target.dispatchEvent(ev)
    }
  }, trees)
}


/** Drop files (name and text) onto the element, in a real DataTransfer. */
export async function dropFiles(page: Page, at: string | Locator, files: { name: string; text: string; type?: string }[]) {
  await el(page, at).evaluate((target, files) => {
    const dt = new DataTransfer()
    for (const f of files) dt.items.add(new File([f.text], f.name, { type: f.type ?? 'text/plain' }))
    for (const type of ['dragenter', 'dragover', 'drop']) target.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: dt }))
  }, files)
}
