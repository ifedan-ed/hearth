// Preparing the editor: which files name which editor, when the download
// is held back, and that the page's report is taken from the engine's
// frame only.
import { afterEach, expect, test, vi } from 'vitest'
import { affordable, kindOf, prime } from './prime'

afterEach(() => {
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

test('kinds by extension', () => {
  expect(kindOf('Report.DOCX')).toBe('word')
  expect(kindOf('sheet.ods')).toBe('cell')
  expect(kindOf('deck.pptx')).toBe('slide')
  expect(kindOf('scan.pdf')).toBeUndefined()
  expect(kindOf('docx')).toBeUndefined()
})

test('held back on costly or unknown connections', () => {
  const c = (o: object) => Object.assign(new EventTarget(), o)
  expect(affordable(c({ effectiveType: '4g' }), false)).toBe(true)
  expect(affordable(c({ effectiveType: '4g', saveData: true }), false)).toBe(false)
  expect(affordable(c({ effectiveType: '3g' }), false)).toBe(false)
  expect(affordable(c({ effectiveType: '4g', type: 'cellular' }), false)).toBe(false)
  // No Network Information API (Safari): a computer yes, a phone no.
  expect(affordable(undefined, false)).toBe(true)
  expect(affordable(undefined, true)).toBe(false)
})

test('one frame per engine and kind; done only from that frame', async () => {
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  const office = { enabled: true, prime: true, origin: 'https://office.example', extensions: [], edit: [], format: 'ooxml' } as never
  prime(office, ['a.docx', 'b.docx', 'c.pdf'], false)
  prime(office, ['d.docx'], false)
  const frames = document.querySelectorAll('iframe')
  expect(frames.length).toBe(1)
  const src = new URL(frames[0].src)
  expect(src.origin + src.pathname).toBe('https://office.example/web-apps/apps/api/documents/hearth-prime.html')
  expect(src.searchParams.get('kinds')).toBe('word')
  expect(src.searchParams.get('ui')).toBe('main')
  // A message from elsewhere is ignored; the frame's own ends it.
  dispatchEvent(new MessageEvent('message', { origin: 'https://evil.example', data: '{"hearthPrime":"done"}', source: frames[0].contentWindow }))
  expect(document.querySelector('iframe')).not.toBeNull()
  dispatchEvent(new MessageEvent('message', { origin: 'https://office.example', data: '{"hearthPrime":"done"}', source: frames[0].contentWindow }))
  expect(document.querySelector('iframe')).toBeNull()
  expect(performance.getEntriesByName('hearth-office-primed').length).toBe(1)
  // Off by the admins' switch: nothing.
  prime({ ...(office as object), prime: false } as never, ['x.xlsx'], false)
  expect(document.querySelector('iframe')).toBeNull()
})
