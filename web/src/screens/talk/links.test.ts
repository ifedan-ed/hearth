import { expect, it } from 'vitest'
import { firstLink } from './links'

it.each([
  ['see https://example.com/a, then', 'https://example.com/a'],
  ['(HTTPS://Example.com/x).', 'HTTPS://Example.com/x'],
  ['http://example.com only', ''],
  ['[words](https://example.org/b) and https://c.org', 'https://example.org/b'],
  ['https://', ''],
  ['no link', ''],
])('%s', (text, link) => expect(firstLink(text)).toBe(link))
