import { expect, it } from 'vitest'
import { serverOrder } from './fontorder'

it('follows the server and keeps fonts it does not name after', () => {
  const fonts = ['a.otf', 'b.otf', 'c.otf', 'd.otf'].map((file) => ({ file }))
  expect(serverOrder(fonts, ['c.otf', 'a.otf']).map((f) => f.file)).toEqual(['c.otf', 'a.otf', 'b.otf', 'd.otf'])
  expect(serverOrder(fonts, []).map((f) => f.file)).toEqual(['a.otf', 'b.otf', 'c.otf', 'd.otf'])
})
