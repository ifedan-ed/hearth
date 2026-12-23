// tagtext.ts: which words of a page are tags, as internal/notes/doc's
// Tags has it.
import { expect, test } from 'vitest'
import { tagsIn } from './tagtext'

const of = (s: string) => tagsIn(s).map((f) => f.tag)

test('tags: after the start, a space or a bracket', () => {
  expect(of('#a and #area/topic (#b) [#c] x#no #Übung-2')).toEqual(['a', 'area/topic', 'b', 'c', 'Übung-2'])
  expect(of('# heading, #2026, #, #/, ##two')).toEqual([])
  expect(of('#a #a')).toEqual(['a', 'a'])
  expect(of('#a/')).toEqual(['a'])
})

test('a tag\'s place has its # and nothing before it', () => {
  expect(tagsIn('go #home now', 5)).toEqual([{ tag: 'home', from: 8, to: 13 }])
})
