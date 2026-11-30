// pdfjs-save.mjs: the browser's save path, run in Node for the fidelity
// harness. The PDF workspace lets pdf.js write form values and the
// annotations its editors make (text boxes, drawings, highlights) into the
// file (saveDocument) and stores the result as the next version; this
// does the same with the same pdf.js the web app ships, so the harness
// checks exactly what a person's Save writes.
//
//   node pdfjs-save.mjs WEB_DIR IN OUT < spec.json
//
// WEB_DIR is web/ (where pdfjs-dist is installed). spec.json:
//   {"fields": {"<field name>": "value" | true | false},
//    "editors": [{"type": "freetext" | "ink" | "highlight", "page": 1,
//                 "rect": [x0, y0, x1, y1], "text": "..."}]}
// rect is in points from the top-left of the page as displayed, like the
// engine's. Prints {"bytes": n, "rects": [[page, x0, y0, x1, y1], ...]}:
// the boxes written, for the harness's mask.
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'

const [webDir, inPath, outPath] = process.argv.slice(2)
const require = createRequire(webDir + '/package.json')
const pdfjsPath = require.resolve('pdfjs-dist/legacy/build/pdf.mjs')
const pdfjs = await import(pathToFileURL(pdfjsPath).href)
// The worker with the changes the web app's build makes
// (web/scripts/pdfjs-worker-patches.mjs), written to a folder of its own
// for this run, never into node_modules.
const { patchWorker } = await import(pathToFileURL(webDir + '/scripts/pdfjs-worker-patches.mjs').href)
const patched = join(mkdtempSync(join(tmpdir(), 'pdfjs-worker-')), 'pdf.worker.mjs')
writeFileSync(patched, patchWorker(readFileSync(require.resolve('pdfjs-dist/legacy/build/pdf.worker.mjs'), 'utf8'), 'legacy'))
pdfjs.GlobalWorkerOptions.workerSrc = pathToFileURL(patched).href

const spec = JSON.parse(readFileSync(0, 'utf8') || '{}')
const data = new Uint8Array(readFileSync(inPath))
// The standard fonts, character maps and decoders pdf.js ships, read from
// its package as the web app serves them.
const dist = pdfjsPath.slice(0, pdfjsPath.indexOf('/legacy/'))
const doc = await pdfjs.getDocument({
  data, isEvalSupported: false, disableFontFace: true, useSystemFonts: false,
  standardFontDataUrl: dist + '/standard_fonts/', cMapUrl: dist + '/cmaps/', wasmUrl: dist + '/wasm/',
}).promise
const store = doc.annotationStorage
const rects = []

// Form values, set as the viewer's form layer sets them: by the widget
// annotation's id, which is how the browser's form fields store a value
// (getFieldObjects is empty for hybrid XFA forms such as the IRS's, while
// their widgets fill normally). "auto" fills what a person filling the
// form would: the first three text fields on the first page that has
// any, and its first checkbox; otherwise fields maps names to values.
if (spec.fields) {
  const sample = ['Ada Lovelace', '12 Garden Lane', '2024-03-01']
  let texts = 0
  let box = false
  for (let p = 1; p <= doc.numPages; p++) {
    const page = await doc.getPage(p)
    const widgets = (await page.getAnnotations()).filter((a) => a.subtype === 'Widget' && !a.readOnly && !a.hidden)
    for (const w of widgets) {
      let value
      if (spec.fields === 'auto') {
        if (w.fieldType === 'Tx' && !w.multiLine && texts < sample.length) value = sample[texts++]
        else if (w.fieldType === 'Btn' && w.checkBox && !box) { value = true; box = true }
      } else {
        value = spec.fields[w.fieldName]
      }
      if (value === undefined) continue
      store.setValue(w.id, { value: typeof value === 'boolean' ? (value ? w.exportValue ?? 'Yes' : 'Off') : String(value) })
      rects.push([p, ...displayRect(page, w.rect)])
    }
    if (spec.fields === 'auto' && (texts > 0 || box)) break
  }
}

// Editors' annotations, in the shape each editor serialises to.
let n = 0
for (const e of spec.editors ?? []) {
  const page = await doc.getPage(e.page)
  const r = pdfRect(page, e.rect)
  const base = { pageIndex: e.page - 1, rect: r, rotation: 0, structTreeParentId: null, popupRef: '' }
  const key = `pdfjs_internal_editor_${n++}`
  const [x0, y0, x1, y1] = r
  if (e.type === 'freetext') {
    store.setValue(key, { ...base, annotationType: pdfjs.AnnotationEditorType.FREETEXT, color: [0, 0, 0], fontSize: 10, value: e.text ?? 'Note' })
  } else if (e.type === 'ink') {
    // A zigzag across the box, as a drawn line is stored: moves and lines.
    const pts = [x0, y0, (x0 + x1) / 2, y1, x1, y0]
    const line = new Float32Array([NaN, NaN, NaN, NaN, pts[0], pts[1], NaN, NaN, NaN, NaN, pts[2], pts[3], NaN, NaN, NaN, NaN, pts[4], pts[5]])
    store.setValue(key, { ...base, annotationType: pdfjs.AnnotationEditorType.INK, color: [0, 0, 255], opacity: 1, thickness: 1, paths: { lines: [line], points: [pts] } })
  } else if (e.type === 'highlight') {
    store.setValue(key, { ...base, annotationType: pdfjs.AnnotationEditorType.HIGHLIGHT, color: [255, 255, 0], opacity: 1, thickness: 12,
      quadPoints: new Float32Array([x0, y1, x1, y1, x0, y0, x1, y0]), outlines: [[x0, y1, x1, y1, x1, y0, x0, y0]] })
  } else {
    throw new Error('unknown editor ' + e.type)
  }
  rects.push([e.page, ...e.rect])
}

const bytes = await doc.saveDocument()
writeFileSync(outPath, bytes)

console.log(JSON.stringify({ bytes: bytes.length, rects }))
rmSync(dirname(patched), { recursive: true, force: true })
process.exit(0)

// pdfRect turns a box in displayed top-left points into PDF user space.
function pdfRect(page, [x0, y0, x1, y1]) {
  const vp = page.getViewport({ scale: 1 })
  const [ax, ay] = vp.convertToPdfPoint(x0, y0)
  const [bx, by] = vp.convertToPdfPoint(x1, y1)
  return [Math.min(ax, bx), Math.min(ay, by), Math.max(ax, bx), Math.max(ay, by)]
}

// displayRect turns a box in PDF user space into displayed top-left points.
function displayRect(page, r) {
  const vp = page.getViewport({ scale: 1 })
  const [a, b] = vp.convertToViewportPoint(r[0], r[1])
  const [c, d] = vp.convertToViewportPoint(r[2], r[3])
  return [Math.min(a, c), Math.min(b, d), Math.max(a, c), Math.max(b, d)]
}
