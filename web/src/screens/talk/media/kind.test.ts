import { describe, expect, it } from 'vitest'
import { byBytes, kindOfFile, safeType, typeOf } from './kind'

const b = (s: string) => Uint8Array.from(s, (c) => c.charCodeAt(0))

describe('what a chat\'s file is', () => {
  it.each([
    ['a.png', 'image/png', undefined, 'image/png'],
    ['a.jpg', '', undefined, 'image/jpeg'],
    ['A.HEIC', 'application/octet-stream', undefined, 'image/heic'],
    ['a.bmp', 'image/x-ms-bmp', undefined, 'image/bmp'],
    ['photo', '', '\xff\xd8\xff\xe0', 'image/jpeg'],
    ['drawing', '', '<?xml version="1.0"?>\n<!-- x --><svg xmlns="a">', 'image/svg+xml'],
    ['page', '', '<!doctype html><svg>', ''],
    ['x', '', '\0\0\0\x18ftypheic', 'image/heic'],
    ['x', '', '\0\0\0\x18ftypisom', 'video/mp4'],
    ['BMWs', '', 'BMW models by year, a list', ''],
    ['a.png', 'text/plain', undefined, 'text/plain'],
  ])('%s (%s) is %s', (name, mime, head, type) => expect(typeOf(name, mime, head === undefined ? undefined : b(head))).toBe(type))

  it.each([
    ['notes.txt', 'text/plain', 'text'], ['main.go', '', 'text'], ['plan.md', '', 'markdown'], ['page.html', 'text/html', 'text'],
    ['a.svg', '', 'image'], ['a.heic', '', 'image'], ['song.mp3', '', 'audio'], ['a.pdf', '', 'pdf'],
    ['Letter.docx', '', null], ['a.zip', 'application/zip', null], ['thing', '', 'unknown'], ['data.bin', 'application/octet-stream', 'unknown'],
  ])('%s (%s) opens as %s', (name, mime, kind) => expect(kindOfFile(name, mime)).toBe(kind))

  it('says so when the bytes say nothing', () => expect(kindOfFile('thing', '', b('....'))).toBe(null))
  it('knows no type in few bytes', () => expect(byBytes(b('B'))).toBe(''))
  it('puts only media on an address', () => {
    expect(safeType('image/png')).toBe('image/png')
    for (const m of ['text/html', 'application/xhtml+xml', 'image/png;x=text/html', 'IMAGE']) expect(safeType(m)).toBe('application/octet-stream')
  })
})
