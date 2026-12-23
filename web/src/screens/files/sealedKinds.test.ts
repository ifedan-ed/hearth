import { describe, expect, it } from 'vitest'
import { drawsMarkdown, sealedKind } from './sealedKinds'

describe('sealedKind', () => {
  it.each([
    ['Report.PDF', '', 'pdf'],
    ['scan', 'application/pdf', 'pdf'],
    ['Notes.md', 'application/octet-stream', 'markdown'],
    ['main.go', '', 'text'],
    ['app.ts', 'video/mp2t', 'text'],
    ['Makefile', '', 'text'],
    ['.env', '', 'text'],
    ['page.html', 'text/html', 'text'],
    ['table.csv', 'application/vnd.ms-excel', 'text'],
    ['odd', 'application/json', 'text'],
    ['a.png', 'image/png', 'image'],
    ['logo.svg', 'image/svg+xml', 'image'],
    ['a.mp4', 'video/mp4', 'video'],
    ['a.mp3', 'audio/mpeg', 'audio'],
    ['Letter.docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', null],
    ['Sums.xlsx', 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', null],
    ['a.zip', 'application/zip', null],
    ['unknown', 'application/octet-stream', null],
  ])('%s (%s) is %s', (name, mime, kind) => expect(sealedKind(name, mime)).toBe(kind))

  it('draws Markdown only up to its limit', () => {
    expect(drawsMarkdown('markdown', 1000)).toBe(true)
    expect(drawsMarkdown('markdown', 3 * 1024 * 1024)).toBe(false)
    expect(drawsMarkdown('text', 1000)).toBe(false)
  })
})
