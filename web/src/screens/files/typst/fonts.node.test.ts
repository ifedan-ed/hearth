// @vitest-environment node
// The preview's font list (fonts.json, written by
// scripts/typst-fonts.mjs) must name exactly the bundled fonts the
// server's typst uses (typst/fonts), byte for byte: the preview and the
// exported PDF are the same only with the same fonts.
import { createHash } from 'node:crypto'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, it } from 'vitest'
import fonts from './fonts.json'

// Tests run from web/ (jsdom has no file: module address).
const dir = join(process.cwd(), '..', 'typst', 'fonts')

it('names every bundled font with its checksum', () => {
  const onDisk = readdirSync(dir).filter((f) => /\.(otf|ttf)$/.test(f)).sort()
  expect(fonts.map((f) => f.file)).toEqual(onDisk)
  for (const f of fonts) {
    expect(createHash('sha256').update(readFileSync(join(dir, f.file))).digest('hex'), f.file).toBe(f.sha256)
    expect(f.font.info.length, f.file).toBeGreaterThan(0)
  }
  // SHA256SUMS (the fonts' address in the build) agrees too.
  const sums = readFileSync(join(dir, 'SHA256SUMS'), 'utf8')
  for (const f of fonts) expect(sums).toContain(`${f.sha256}  ${f.file}`)
})
