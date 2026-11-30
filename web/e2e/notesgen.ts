// Generated notebooks in the Hearth under test: scripts/notes-gen's load
// command (the Go generator; package gen says what is in each preset),
// as the person named, through Hearth's API. Generated content only;
// the same seed always gives the same notebooks.
import { execFileSync } from 'node:child_process'
import { password } from './helpers'

export type Loaded = { notebooks: Record<string, { id: number; sections: Record<string, number> }> }

// loadNotebooks puts a preset's notebooks into username's account and
// says where each notebook and section went. extra are notes-gen's own
// flags (-long 50,5000, -pages 10000 ...).
export function loadNotebooks(baseURL: string, username: string, preset: string, extra: string[] = [], seed = 1): Loaded {
  // The salt is the username: page ids are unique per server, and each
  // test's account gets the same notebooks under ids of its own.
  const out = execFileSync('go', ['run', './scripts/notes-gen', 'load', '-preset', preset, '-seed', String(seed), '-salt', username, '-url', baseURL, '-user', username, ...extra], {
    cwd: '..', input: password + '\n', encoding: 'utf8', maxBuffer: 16 << 20, timeout: 30 * 60_000,
    env: { ...process.env, GOTOOLCHAIN: process.env.GOTOOLCHAIN ?? 'auto' },
    stdio: ['pipe', 'pipe', 'inherit'],
  })
  return JSON.parse(out) as Loaded
}
