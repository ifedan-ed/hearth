// @vitest-environment node
// The sign-in page's collage is a picture of the app, so it must be made
// again when the app's look changes: its manifest's hash is checked here
// against today's sources (scripts/signin-collage/look.mjs says which).
import { existsSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { look } from '../../../scripts/signin-collage/look.mjs'

const here = dirname(fileURLToPath(import.meta.url))
const web = join(here, '../../..')
const manifest = JSON.parse(readFileSync(join(here, 'collage/manifest.json'), 'utf8')) as { look: string; width: number; height: number; widths: number[] }

describe('the sign-in collage', () => {
  it('was made from the app as it looks now (else: scripts/signin-collage.sh)', () => {
    expect(manifest.look).toBe(look(web))
  })
  it('has every picture its manifest names, and a box to hold their place', () => {
    for (const theme of ['light', 'dark']) for (const w of manifest.widths) for (const ext of ['avif', 'webp']) {
      expect(existsSync(join(here, `collage/${theme}-${w}.${ext}`)), `${theme}-${w}.${ext}`).toBe(true)
    }
    expect(manifest.width).toBeGreaterThan(0)
    expect(manifest.height).toBeGreaterThan(0)
  })
})
