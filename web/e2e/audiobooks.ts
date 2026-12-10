// The browser tests' audiobooks, made once a run by scripts/audiogen
// (internal/audiometa/audiogen: tones and silence, the same bytes every
// time, no one's book): an .m4b of five minutes with five chapters, a
// cover, an author and a narrator, nearly 5 MB with its movie box at the
// end; and a folder book's three MP3 parts of a minute each with its
// cover picture.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

export type Audiobooks = { m4b: Buffer; tides: Record<string, Buffer> }

// The .m4b's chapters, a minute each.
export const CHAPTERS = ['Opening', 'The Stairs', 'The Lamp Room', 'Storm', 'Morning']

let made: Audiobooks | null = null

export function audiobooks(): Audiobooks {
  if (made) return made
  const dir = mkdtempSync(join(tmpdir(), 'audiobooks-'))
  try {
    execFileSync('go', ['run', './scripts/audiogen', dir], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'pipe' })
    made = {
      m4b: readFileSync(join(dir, 'lighthouse.m4b')),
      tides: Object.fromEntries(['Part 1.mp3', 'Part 2.mp3', 'Part 10.mp3', 'cover.png'].map((n) => [n, readFileSync(join(dir, 'tides', n))])),
    }
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
  return made
}
