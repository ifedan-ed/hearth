// Unit tests for reading the path typed in Files' path field.
import { describe, expect, it } from 'vitest'
import { asPath, offered, splitTyped } from './pathtext'

describe('the path field', () => {
  it('reads a typed or pasted path', () => {
    expect(asPath('/A/B c/')).toBe('/A/B c')
    expect(asPath('  A//B ')).toBe('/A/B')
    expect(asPath('')).toBe('/')
    expect(asPath('/:shared/12/Lab')).toBe('/:shared/12/Lab')
    // An address of this Hearth's Files is its path; another site's is text.
    expect(asPath(`${location.origin}/files/all/Hand%20echo/Sub`)).toBe('/Hand echo/Sub')
    expect(asPath(`${location.origin}/files`)).toBe('/')
    expect(asPath('https://elsewhere.example/files/all/A')).toBe('/https:/elsewhere.example/files/all/A')
  })

  it('splits the folder typed in from the part being typed', () => {
    expect(splitTyped('/A/Rep')).toEqual({ dir: '/A', prefix: 'Rep' })
    expect(splitTyped('/A/')).toEqual({ dir: '/A', prefix: '' })
    expect(splitTyped('Rep')).toEqual({ dir: '/', prefix: 'Rep' })
    expect(splitTyped('/')).toEqual({ dir: '/', prefix: '' })
  })

  it('offers folders by their start, without case, the exact name first', () => {
    const names = [
      { name: 'reports 2024', isDir: true }, { name: 'Report.pdf', isDir: false },
      { name: 'Reports', isDir: true }, { name: 'Other', isDir: true },
    ]
    expect(offered(names, 'rep')).toEqual(['reports 2024', 'Reports'])
    expect(offered(names, 'Reports')).toEqual(['Reports', 'reports 2024'])
    expect(offered(names, '')).toEqual(['reports 2024', 'Reports', 'Other'])
    expect(offered(Array.from({ length: 20 }, (_, i) => ({ name: `F${i}`, isDir: true })), 'f')).toHaveLength(8)
  })
})
