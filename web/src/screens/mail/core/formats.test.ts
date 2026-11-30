import { describe, expect, it } from 'vitest'
import { fontOfStack, formatRules, hexOf, paletteColour, sizeOf, styleValue } from './formats'

describe('formats', () => {
  it('reads colours in the forms mail and editors write them', () => {
    expect(hexOf('#CC0000')).toBe('cc0000')
    expect(hexOf('#c00')).toBe('cc0000')
    expect(hexOf('rgb(204, 0, 0)')).toBe('cc0000')
    expect(hexOf('rgba(0,0,0,0)')).toBeNull()
    expect(paletteColour('#123456')).toBeNull()
  })
  it('reads fonts: our own list exactly, else by the first family', () => {
    expect(fontOfStack("'Times New Roman', serif")).toBe('times')
    expect(fontOfStack("'Times New Roman', Times, serif")).toBe('serif')
    expect(fontOfStack('"Times New Roman"')).toBe('serif')
    expect(fontOfStack('Verdana')).toBe('verdana')
    expect(fontOfStack('Wingdings')).toBeNull()
  })
  it('reads sizes in points or pixels, only on the list', () => {
    expect(sizeOf('14pt')).toBe(14)
    expect(sizeOf('16px')).toBe(12)
    expect(sizeOf('13pt')).toBeNull()
  })
  it('reads one property of a style attribute', () => {
    expect(styleValue('color: red; FONT-SIZE:12pt !important', 'font-size')).toBe('12pt')
  })
  it('makes a rule for every class, scoped to the editor', () => {
    const rules = formatRules()
    expect(rules).toContain('.mail-rich .mc-cc0000{color:#cc0000}')
    expect(rules.filter((r) => !r.startsWith('.mail-rich') && !r.startsWith('@media') && !r.startsWith(':root'))).toEqual([])
  })
})
