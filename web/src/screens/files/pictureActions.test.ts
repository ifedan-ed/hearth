// What Files offers for a selection of pictures, by what is in it and what
// the server has.
import { afterEach, expect, it, vi } from 'vitest'
import type { Item } from './fapi'

const boot = vi.hoisted(() => ({ value: {} as object }))
vi.mock('../../lib/boot', () => ({ currentBoot: () => boot.value }))
import { MOST } from './image/collage/layout'
import { editPictures, makeOfPictures } from './pictureActions'

const file = (name: string, mime: string, more: object = {}) => ({ id: 1, name, path: '/' + name, mime, isDir: false, ...more }) as unknown as Item
const jpg = file('a.jpg', 'image/jpeg')
const svg = file('a.svg', 'image/svg+xml')
const labels = (items: Item[]) => [...editPictures(items), ...makeOfPictures(items)].map((a) => a.label)

afterEach(() => { boot.value = {} })

it('offers what the server can do for pictures only', () => {
  expect(labels([jpg])).toEqual([])
  boot.value = { pictures: true, pdf: {} }
  expect(labels([jpg, jpg])).toContain('Edit pictures')
  expect(labels([jpg, jpg])).toContain('Make PDF')
  // A meme is made of one still picture.
  expect(labels([jpg])).toContain('Make a meme')
  expect(labels([jpg, jpg])).not.toContain('Make a meme')
  expect(labels([file('a.gif', 'image/gif')])).not.toContain('Make a meme')
  expect(labels([jpg])).toContain('Turn into SVG')
  expect(labels([svg])).not.toContain('Turn into SVG')
  // A collage is made of two to sixteen.
  expect(labels([jpg])).not.toContain('Make a collage')
  expect(labels([jpg, jpg])).toContain('Make a collage')
  expect(labels(Array(MOST + 1).fill(jpg))).not.toContain('Make a collage')
  expect(labels(Array(MOST).fill(jpg))).toContain('Make a collage')
  expect(labels([])).toEqual([])
  expect(labels([jpg, file('b.txt', 'text/plain')])).toEqual([])
  expect(labels([file('a.jpg', 'image/jpeg', { crypt: {} })])).toEqual([])
  // A drawing can be edited in a batch but is no photo.
  expect(labels([svg])).toEqual(['Edit pictures'])
})
