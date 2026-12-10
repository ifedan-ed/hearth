// A PDF's outline as entries (ui/outline/pdf.ts): read from pdf.js's
// document, and nothing (never an error) from one that cannot say.
import { expect, test } from 'vitest'
import { readOutline, type PdfDoc } from './pdf'

const doc = (getOutline: PdfDoc['getOutline']): PdfDoc => ({ getOutline, getDestination: async () => null, getPageIndex: async () => 0 })

test('the outline as entries, with those under each', async () => {
  const got = await readOutline(doc(async () => [{ title: 'One', dest: 'a', items: [{ title: 'One, a', dest: [1], items: [] }] }, { title: 'Two', dest: null, items: [] }]))
  expect(got).toEqual([{ title: 'One', dest: 'a', children: [{ title: 'One, a', dest: [1], children: undefined }] }, { title: 'Two', dest: null, children: undefined }])
})

test('no outline: none, a refusal, or a document closed meanwhile', async () => {
  expect(await readOutline(doc(async () => null))).toEqual([])
  expect(await readOutline(doc(() => Promise.reject(new Error('Transport destroyed'))))).toEqual([])
  // pdf.js after destroy() throws at the call itself (its worker's
  // channel is null), before there is a promise.
  expect(await readOutline(doc(() => { throw new TypeError("Cannot read properties of null (reading 'sendWithPromise')") }))).toEqual([])
})
