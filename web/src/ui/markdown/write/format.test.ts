// Writing Markdown in a plain field (format.tsx): what each button does to the
// field's text and selection. `|` marks the caret, `[` and `]` a
// selection, in the text before and after.
import { describe, expect, it } from 'vitest'
import { format, nextLine, type Kind } from './format'

// run applies a button to a marked text and gives the marked result.
function run(marked: string, kind: Kind): string {
  const caret = marked.indexOf('|')
  const a = caret >= 0 ? caret : marked.indexOf('[')
  const b = caret >= 0 ? caret : marked.indexOf(']') - 1
  const v = marked.replace(/[|[\]]/g, '')
  const e = format(v, a, b, kind)
  const out = v.slice(0, e.from) + e.text + v.slice(e.to)
  return e.a === e.b ? out.slice(0, e.a) + '|' + out.slice(e.a) : out.slice(0, e.a) + '[' + out.slice(e.a, e.b) + ']' + out.slice(e.b)
}

describe('format', () => {
  it('puts bold, italic and code around the selection, and takes them off again', () => {
    expect(run('a [word] b', 'bold')).toBe('a **[word]** b')
    expect(run('a **[word]** b', 'bold')).toBe('a [word] b')
    expect(run('a [**word**] b', 'bold')).toBe('a [word] b')
    expect(run('a [word] b', 'italic')).toBe('a *[word]* b')
    expect(run('a *[word]* b', 'italic')).toBe('a [word] b')
    expect(run('a [x = 1] b', 'code')).toBe('a `[x = 1]` b')
    expect(run('a `[x = 1]` b', 'code')).toBe('a [x = 1] b')
  })
  it('adds italic inside bold, and takes only italic off', () => {
    expect(run('**[word]**', 'italic')).toBe('***[word]***')
    expect(run('***[word]***', 'italic')).toBe('**[word]**')
  })
  it('keeps the selection\'s outer spaces outside the marks', () => {
    expect(run('a[ word ]b', 'bold')).toBe('a **[word]** b')
  })
  it('with nothing selected, leaves the caret between the marks', () => {
    expect(run('a |', 'bold')).toBe('a **|**')
    expect(run('|', 'code')).toBe('`|`')
  })
  it('fences several lines of code, on lines of their own', () => {
    expect(run('see [a\nb] ok', 'code')).toBe('see \n```\n[a\nb]\n```\n ok')
    expect(run('[a\nb]', 'code')).toBe('```\n[a\nb]\n```')
  })
  it('starts each selected line as a list or a quote, and takes that off again', () => {
    expect(run('on[e\ntw]o\nthree', 'list')).toBe('[- one\n- two]\nthree')
    expect(run('[- one\n- two]\nthree', 'list')).toBe('[one\ntwo]\nthree')
    expect(run('one\ntw|o', 'quote')).toBe('one\n> tw|o')
    expect(run('one\n> tw|o', 'quote')).toBe('one\ntw|o')
  })
  it('makes a link of words or of an address', () => {
    expect(run('see [the page] now', 'link')).toBe('see [the page](|) now')
    expect(run('see [https://x.org/a] now', 'link')).toBe('see [|](https://x.org/a) now')
    expect(run('see |', 'link')).toBe('see [|]()')
  })
})

// next presses Enter at the caret of a marked text and gives the marked
// result, or null where Enter is a plain new line.
function next(marked: string): string | null {
  const at = marked.indexOf('|')
  const v = marked.replace('|', '')
  const e = nextLine(v, at)
  if (!e) return null
  const out = v.slice(0, e.from) + e.text + v.slice(e.to)
  return out.slice(0, e.a) + '|' + out.slice(e.a)
}

describe('nextLine', () => {
  it('goes on with a list, a numbered list and a quote', () => {
    expect(next('- one|')).toBe('- one\n- |')
    expect(next('a\n  * one| more')).toBe('a\n  * one\n  * | more')
    expect(next('9. nine|')).toBe('9. nine\n10. |')
    expect(next('1) one|')).toBe('1) one\n2) |')
    expect(next('> said|')).toBe('> said\n> |')
    expect(next('> - said|')).toBe('> - said\n> - |')
  })
  it('ends it on an empty line, taking the mark away', () => {
    expect(next('- one\n- |')).toBe('- one\n|')
    expect(next('> said\n> |')).toBe('> said\n|')
    expect(next('3. |')).toBe('|')
  })
  it('leaves every other line alone, code too', () => {
    expect(next('words|')).toBeNull()
    expect(next('  indented|')).toBeNull()
    expect(next('|- one')).toBeNull()
    expect(next('-5 degrees|')).toBeNull()
    expect(next('```\n- one|\n```')).toBeNull()
    expect(next('```\ncode\n```\n- one|')).toBe('```\ncode\n```\n- one\n- |')
    expect(next('|')).toBeNull()
  })
})
