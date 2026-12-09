// A small EPUB writer for the reader's tests: chapters of XHTML given in
// the test, a navigation document listing them, packed as an EPUB (the
// mimetype first, every entry stored), so no book file is needed in git.
import { crc32 } from 'node:zlib'

// Chapter is one chapter: its file name (ch1.xhtml), its title in the
// contents, and its body's XHTML.
export type Chapter = { file: string; title: string; body: string }

// makeEpub writes the chapters as an EPUB 3 book.
export function makeEpub(title: string, chapters: Chapter[]): Buffer {
  const xhtml = (t: string, body: string) => `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>${t}</title></head><body>${body}</body></html>`
  const files: { name: string; data: string }[] = [
    { name: 'mimetype', data: 'application/epub+zip' },
    { name: 'META-INF/container.xml', data: `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/package.opf" media-type="application/oebps-package+xml"/></rootfiles></container>` },
    { name: 'OEBPS/package.opf', data: `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="id">urn:uuid:7d1f6a52-3c0e-4c55-9d0a-epubgen</dc:identifier><dc:title>${title}</dc:title><dc:language>en</dc:language></metadata>
<manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
${chapters.map((c, i) => `<item id="c${i}" href="${c.file}" media-type="application/xhtml+xml"/>`).join('\n')}</manifest>
<spine>${chapters.map((_, i) => `<itemref idref="c${i}"/>`).join('')}</spine></package>` },
    { name: 'OEBPS/nav.xhtml', data: xhtml('Contents', `<nav epub:type="toc"><ol>${chapters.map((c) => `<li><a href="${c.file}">${c.title}</a></li>`).join('')}</ol></nav>`) },
    ...chapters.map((c) => ({ name: `OEBPS/${c.file}`, data: xhtml(c.title, c.body) })),
  ]
  return stored(files.map((f) => ({ name: f.name, data: Buffer.from(f.data, 'utf8') })))
}

// stored packs files as a zip with every entry stored (not compressed),
// as an EPUB's mimetype must be.
function stored(files: { name: string; data: Buffer }[]): Buffer {
  const parts: Buffer[] = [], central: Buffer[] = []
  let offset = 0
  for (const f of files) {
    const name = Buffer.from(f.name), crc = crc32(f.data)
    const local = Buffer.alloc(30)
    local.writeUInt32LE(0x04034b50, 0); local.writeUInt16LE(20, 4)
    local.writeUInt32LE(crc, 14); local.writeUInt32LE(f.data.length, 18); local.writeUInt32LE(f.data.length, 22); local.writeUInt16LE(name.length, 26)
    const dir = Buffer.alloc(46)
    dir.writeUInt32LE(0x02014b50, 0); dir.writeUInt16LE(20, 4); dir.writeUInt16LE(20, 6)
    dir.writeUInt32LE(crc, 16); dir.writeUInt32LE(f.data.length, 20); dir.writeUInt32LE(f.data.length, 24); dir.writeUInt16LE(name.length, 28)
    dir.writeUInt32LE(offset, 42)
    parts.push(local, name, f.data)
    central.push(dir, name)
    offset += 30 + name.length + f.data.length
  }
  const dirBytes = Buffer.concat(central), end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(files.length, 8); end.writeUInt16LE(files.length, 10)
  end.writeUInt32LE(dirBytes.length, 12); end.writeUInt32LE(offset, 16)
  return Buffer.concat([...parts, dirBytes, end])
}
