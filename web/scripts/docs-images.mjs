// Copies the manual's screenshots, as web/e2e/docs-shots.spec.ts took
// them (screenshots/docs, or the folder given), into docs/manual/images:
// only the pictures some page shows, so the folder holds nothing unused.
// It prints the pictures the pages show that the run did not take.
//
//   node scripts/docs-images.mjs [screenshots/docs]
import { copyFileSync, existsSync, mkdirSync } from 'node:fs'
import { basename, join, resolve } from 'node:path'
import { images, manualRoot, readManual } from './manual.mjs'

const from = resolve(process.argv[2] ?? 'screenshots/docs')
const to = join(manualRoot, 'images')
mkdirSync(to, { recursive: true })
const wanted = new Set(readManual().flatMap((part) => [part.index, ...part.pages]).filter((p) => p.md).flatMap((p) => images(p.md).map((src) => basename(src))))
const missing = []
let copied = 0
for (const name of [...wanted].sort()) {
  if (existsSync(join(from, name))) {
    copyFileSync(join(from, name), join(to, name))
    copied++
  } else if (!existsSync(join(to, name))) missing.push(name)
}
console.log(`docs images: ${copied} copied to ${to}`)
if (missing.length) console.log(`not taken: ${missing.join(', ')}`)
