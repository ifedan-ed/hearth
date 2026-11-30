// The build's browser-target check (scripts/compat.mjs) on small made-up
// builds: a newer built-in passes only behind the compat chunk, and the
// compat chunk may not be on the first page.
//
// @vitest-environment node
import { spawnSync } from 'node:child_process'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { afterAll, describe, expect, it } from 'vitest'

// A folder of the checkout's .work (never /tmp: AGENTS.md).
const root = fileURLToPath(new URL(`../../../../.work/compat-check-${process.pid}/`, import.meta.url))
afterAll(() => rmSync(root, { recursive: true, force: true }))

let n = 0
function check(files: Record<string, string>, html = '<script type="module" src="/assets/entry.js"></script>') {
  const dir = `${root}${n++}/`
  mkdirSync(`${dir}assets`, { recursive: true })
  writeFileSync(`${dir}index.html`, html)
  writeFileSync(`${dir}assets/compat-a.js`, 'globalThis[Symbol.for(`hearth.compat`)]=!0;')
  for (const [name, body] of Object.entries(files)) writeFileSync(`${dir}assets/${name}`, body)
  const r = spawnSync(process.execPath, [fileURLToPath(new URL('../../../scripts/compat.mjs', import.meta.url)), '--dist', dir], { encoding: 'utf8' })
  return { ok: r.status === 0, out: r.stdout + r.stderr }
}

describe('scripts/compat.mjs', () => {
  it('fails a newer built-in on the first page', () => {
    const r = check({ 'entry.js': 'Promise.try(()=>1);' })
    expect(r.ok).toBe(false)
    expect(r.out).toContain('Promise.try')
  })
  it('passes it in a screen that imports compat first, and in what that screen loads', () => {
    const r = check({
      'entry.js': 'import("./screen.js");',
      'screen.js': 'import"./compat-a.js";import{a}from"./lib.js";new Map().getOrInsertComputed(1,()=>2);',
      'lib.js': 'export const a=Promise.try(()=>1);',
    })
    expect(r.out).toContain('each filled in or reviewed')
    expect(r.ok).toBe(true)
  })
  it('fails it when the same chunk is also reached another way', () => {
    const r = check({
      'entry.js': 'import("./screen.js");import("./lib.js");',
      'screen.js': 'import"./compat-a.js";import{a}from"./lib.js";',
      'lib.js': 'export const a=Promise.try(()=>1);',
    })
    expect(r.ok).toBe(false)
    expect(r.out).toContain('lib.js')
  })
  it('fails an unfilled built-in anywhere', () => {
    const r = check({ 'entry.js': 'import("./screen.js");', 'screen.js': 'import"./compat-a.js";Object.groupBy([],x=>x);' })
    expect(r.ok).toBe(false)
    expect(r.out).toContain('Object.groupBy')
  })
  it('fails compat on the first page', () => {
    const r = check({ 'entry.js': 'import"./compat-a.js";' })
    expect(r.ok).toBe(false)
    expect(r.out).toContain('first page')
  })
})
