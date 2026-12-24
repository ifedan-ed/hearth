// The stylesheet of a copy knows a "make something new" button by the
// plus's drawing: the two are the same.
import { readFileSync } from 'node:fs'
import { mdiPlus } from '@mdi/js'
import { expect, test } from 'vitest'

test('the plus a copy hides is the one the app draws', () => {
  expect(readFileSync('src/shell/look-back.css', 'utf8')).toContain(`path[d='${mdiPlus}']`)
})
