import { beforeEach, describe, expect, it } from 'vitest'
import { closeOcr, ocrClosed } from './ocrClosed'

describe('ocrClosed', () => {
  beforeEach(() => localStorage.clear())
  it('remembers the bar closed per document and per person', () => {
    expect(ocrClosed(1, 10)).toBe(false)
    closeOcr(1, 10)
    expect(ocrClosed(1, 10)).toBe(true)
    expect(ocrClosed(1, 11)).toBe(false)
    expect(ocrClosed(2, 10)).toBe(false)
    expect(JSON.parse(localStorage.getItem('hearth.pdf.ocr-closed:1')!)).toEqual([10])
  })
})
