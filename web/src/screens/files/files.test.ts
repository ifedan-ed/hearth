// Unit tests for the Files app's paths and upload planning.
import { describe, expect, it } from 'vitest'
import { archiveBase, basename, crumbs, isArchive, iconOf, join, kindOf, parent, pathOf, placeOf, routeOf, size } from './paths'
import { splitExt, uniqueName, validName } from './names'
import { chunksOf, missing, resumeKey } from './upload'
import { downloadItems, urls } from './fapi'

describe('paths', () => {
  it('knows the archives Files extracts, as the server does (archive.KindOf)', () => {
    for (const n of ['a.zip', 'A.TAR.GZ', 'b.tgz', 'c.tar.bz2', 'd.tar.xz', 'e.tar', 'f.rar']) expect(isArchive(n)).toBe(true)
    for (const n of ['a.gz', 'a.7z', '.zip', 'zip', 'a.xz']) expect(isArchive(n)).toBe(false)
    expect(archiveBase('Photos.tar.gz')).toBe('Photos')
    expect(archiveBase('a.zip')).toBe('a')
    expect(archiveBase('notes.txt')).toBe('notes.txt')
  })

  it('joins and splits', () => {
    expect(join('/', 'a')).toBe('/a')
    expect(join('/a/', 'b')).toBe('/a/b')
    expect(parent('/a/b')).toBe('/a')
    expect(parent('/a')).toBe('/')
    expect(basename('/a/b.txt')).toBe('b.txt')
    expect(splitExt('a.tar.gz')).toEqual(['a.tar', '.gz'])
    expect(splitExt('.bashrc')).toEqual(['.bashrc', ''])
  })
  it('round-trips routes, with spaces and accents', () => {
    for (const p of ['/', '/Docs', '/My files/été 2026/x#1?.pdf']) expect(pathOf(routeOf(p))).toBe(p)
    expect(pathOf('/files')).toBe('/')
    expect(pathOf('/files/all')).toBe('/')
    expect(routeOf('/a b')).toBe('/files/all/a%20b')
  })
  it('makes unique names', () => {
    expect(uniqueName('a.txt', ['b.txt'])).toBe('a.txt')
    expect(uniqueName('a.txt', ['A.TXT', 'a (2).txt'])).toBe('a (3).txt')
    expect(uniqueName('Folder', ['folder'])).toBe('Folder (2)')
  })
  it('names the place of a share not added "Shared with you", never its number', () => {
    expect(crumbs('/:shared/12/Lab/sub').map((c) => [c.name, c.path])).toEqual([
      ['Files', '/'], ['Shared with you', '/:shared'], ['Lab', '/:shared/12/Lab'], ['sub', '/:shared/12/Lab/sub']])
    expect(placeOf('/:shared/12/budget.txt')).toBe('Shared with you')
    expect(placeOf('/:shared/12/Lab/a.txt')).toBe('Shared with you › Lab')
    expect(placeOf('/Docs/Taxes/a.pdf')).toBe('Docs › Taxes')
    expect(placeOf('/a.pdf')).toBe('My files')
  })

  it('breadcrumbs, names, sizes, kinds', () => {
    expect(crumbs('/a/b').map((c) => c.path)).toEqual(['/', '/a', '/a/b'])
    expect(validName('a/b')).toBe(false)
    expect(validName(' ')).toBe(false)
    expect(size(1536)).toBe('1.5 KB')
    expect(size(10 * 1024 * 1024)).toBe('10 MB')
    expect(kindOf('application/pdf')).toBe('pdf')
    expect(kindOf('text/x-go')).toBe('code')
    expect(kindOf('text/plain')).toBe('text')
    expect(kindOf('application/json')).toBe('code')
    expect(kindOf('application/ld+json; charset=UTF-8')).toBe('code')
    expect(kindOf('application/atom+xml')).toBe('code')
    expect(kindOf('application/msword')).toBe('doc')
    expect(kindOf('application/vnd.oasis.opendocument.text')).toBe('doc')
    expect(kindOf('application/x-compress')).toBe('archive')
    expect(kindOf('application/vnd.openxmlformats-officedocument.spreadsheetml.sheet')).toBe('sheet')
    expect(kindOf('application/vnd.oasis.opendocument.spreadsheet')).toBe('sheet')
    expect(kindOf('text/csv')).toBe('sheet')
    expect(kindOf('application/vnd.openxmlformats-officedocument.presentationml.presentation')).toBe('slides')
    expect(kindOf('application/vnd.openxmlformats-officedocument.wordprocessingml.document')).toBe('doc')
    expect(kindOf('application/octet-stream')).toBe('file')
    expect(kindOf('', true)).toBe('folder')
  })
  it('gives every type its own icon', () => {
    expect(iconOf('application/pdf')).toBe('pdf')
    expect(iconOf('video/webm')).toBe('film')
    expect(iconOf('audio/ogg')).toBe('music')
    expect(iconOf('text/plain')).toBe('doc')
    expect(iconOf('text/csv')).toBe('sheet')
    expect(iconOf('application/json')).toBe('code')
    expect(iconOf('image/png')).toBe('image')
    expect(iconOf('application/vnd.ms-powerpoint')).toBe('slides')
    expect(iconOf('', true)).toBe('folder')
    expect(iconOf('application/zip')).toBe('archive')
    expect(iconOf('application/octet-stream')).toBe('file')
  })
})

describe('upload planning', () => {
  it('numbers the chunks a file was cut into', () => {
    expect(chunksOf([10, 20, 25])).toEqual([{ n: 1, start: 0, end: 10 }, { n: 2, start: 10, end: 20 }, { n: 3, start: 20, end: 25 }])
    expect(chunksOf([])).toEqual([])
  })
  it('resumes with only the chunks the server lacks', () => {
    const p = chunksOf([10, 20, 25])
    // Chunk 2 arrived whole, chunk 1 only partly.
    expect(missing(p, [{ n: 2, size: 10 }, { n: 1, size: 4 }]).map((c) => c.n)).toEqual([1, 3])
    expect(missing(p, [{ n: 1, size: 10 }, { n: 2, size: 10 }, { n: 3, size: 5 }])).toEqual([])
  })
  it('remembers per file and target', () => {
    const f = { name: 'a', size: 3, lastModified: 9 }
    expect(resumeKey(f, '/x/a')).not.toBe(resumeKey(f, '/y/a'))
    expect(resumeKey(f, '/x/a')).toBe(resumeKey({ ...f }, '/x/a'))
  })
})

import { windowFor } from './virtual'

describe('windowing', () => {
  it('draws only the rows near the screen', () => {
    // 5000 rows of 52 px, list starts at 100, screen 800 high at the top.
    const w = windowFor(5000, 52, 1, 100, 0, 800)
    expect(w.start).toBe(0)
    expect(w.end).toBeLessThan(40)
    expect(w.padTop + (w.end - w.start) * 52 + w.padBottom).toBe(5000 * 52)
    // Scrolled far down.
    const d = windowFor(5000, 52, 1, 100, 100 + 52 * 3000, 800)
    expect(d.start).toBe(3000 - 8)
    expect(d.padTop).toBe((3000 - 8) * 52)
    expect(d.end - d.start).toBeLessThan(40)
  })
  it('works in lines for a grid', () => {
    const w = windowFor(1000, 200, 5, 0, 2000, 800)
    expect(w.start % 5).toBe(0)
    expect(w.padTop).toBe(Math.max(0, 10 - 8) * 200)
  })
})

describe('a download of many', () => {
  const many = (n: number) => Array.from({ length: n }, (_, i) => ({ id: 1_000_000 + i, path: `/Family photos/2026 summer/IMG_${i}.jpg` }))
  it('names them by path, and by id when the address would be too long', () => {
    expect(urls.zip(many(2), 'x')).toContain('path=%2FFamily%20photos')
    const long = urls.zip(many(1000), 'x')
    expect(long).toContain('&id=1000999')
    expect(long.length).toBeLessThan(16_000)
  })
  it('says when there are more than a zip takes', () => {
    expect(downloadItems(many(1001), 'x')).toBe(false)
  })
})
