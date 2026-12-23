// A message without its marks (md/plain.ts; docs/talk-markdown.md,
// "The plain version"), on the cases the server's PlainText
// (internal/plaintext) is held to as well: one file, read by both tests.
//
// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import plainText from './md/plain'

const cases = JSON.parse(readFileSync(new URL('../../../../internal/plaintext/testdata/plaintext.json', import.meta.url), 'utf8')) as Array<{ text: string; plain: string }>

describe('plainText', () => {
  it('leaves the marks out and joins the lines, as the server does for search', () => {
    expect(cases.length).toBeGreaterThan(10)
    for (const c of cases) expect(plainText(c.text), c.text).toBe(c.plain)
  })
})
