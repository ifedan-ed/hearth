// The files the phone apps take (callIcons) are what the web draws.
import { expect, it } from 'vitest'
import { lines } from './lineIcons'

const files = import.meta.glob<string>('./callIcons/*.svg', { query: '?raw', import: 'default', eager: true })

it('has one file for each icon, with the same path', () => {
  const drawn = Object.fromEntries(Object.entries(files).map(([path, svg]) => [path.slice('./callIcons/'.length, -'.svg'.length), / d="([^"]+)"/.exec(svg)?.[1]]))
  expect(drawn).toEqual(lines)
})
