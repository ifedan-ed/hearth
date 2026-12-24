import { expect, test } from 'vitest'
import { withFolders } from './folders'

const item = (path: string, more = {}) => ({ path, name: path, dir: false, size: 1, mtime: '', encrypted: false, skipped: false, ...more })
const shown = (...items: ReturnType<typeof item>[]) => withFolders(items).map((r) => r.path + (r.dir ? '/' : ''))

test('folders without an entry of their own get a row before what is in them', () => {
  expect(shown(item('a/b/one.txt'), item('a/b/two.txt'), item('a/three.txt'), item('four.txt')))
    .toEqual(['a/', 'a/b/', 'a/b/one.txt', 'a/b/two.txt', 'a/three.txt', 'four.txt'])
})

test('folders with an entry, and paths outside the archive, bring none', () => {
  expect(shown(item('a', { dir: true }), item('a/one.txt'))).toEqual(['a/', 'a/one.txt'])
  expect(shown(item('../up/two.txt', { skipped: true }))).toEqual(['../up/two.txt'])
})
