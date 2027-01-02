// What of a sketch still has to be saved after another person's save.
import { expect, it } from 'vitest'
import { heldBy, sameHeld, takenOut } from './sketchheld'

const el = (id: string, version = 1, more = {}) => ({ id, version, versionNonce: 7, isDeleted: false, ...more })

it('a stroke the file does not have is not saved', () => {
  const file = [el('theirs')]
  expect(sameHeld(heldBy([el('theirs'), el('mine')]), heldBy(file))).toBe(false)
  expect(sameHeld(heldBy([el('theirs', 1, { versionNonce: 8 })]), heldBy(file))).toBe(false)
  expect(sameHeld(heldBy([el('theirs', 2)]), heldBy(file))).toBe(false)
})

it('the same elements in another order, and deleted ones, are no change', () => {
  expect(sameHeld(heldBy([el('b'), el('a'), el('gone', 3, { isDeleted: true })]), heldBy([el('a'), el('b')]))).toBe(true)
})

it('what another person deleted goes here too, unless it was changed or new here', () => {
  const before = heldBy([el('gone'), el('changed'), el('kept')])
  expect([...takenOut([el('gone'), el('changed', 2), el('kept'), el('new')], [el('kept')], before)]).toEqual(['gone'])
})
