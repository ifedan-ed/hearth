// Reading the Word and PowerPoint files a test gets back (they are zip
// archives of XML parts), without a package for it: the zip's central
// directory names every part, and each part is stored or deflated
// (node:zlib's inflateRawSync). Only what the export tests need: the
// parts by name, and the text of an XML part in document order.
import { inflateRawSync } from 'node:zlib'

/** unzip returns every file of a zip archive by its name. It throws on
 * anything that is not a well-formed zip (no end record, a part whose
 * header is not where the directory says, a compression other than
 * stored or deflate): the same faults that make Word refuse a file. */
export function unzip(zip: Buffer): Map<string, Buffer> {
  // The end of central directory record: its signature within the last
  // 64 KB + 22 bytes (a comment may follow it).
  let end = -1
  for (let i = zip.length - 22; i >= Math.max(0, zip.length - 65_557); i--) {
    if (zip.readUInt32LE(i) === 0x06054b50) { end = i; break }
  }
  if (end < 0) throw new Error('not a zip: no end of central directory')
  const count = zip.readUInt16LE(end + 10)
  let at = zip.readUInt32LE(end + 16)
  const files = new Map<string, Buffer>()
  for (let n = 0; n < count; n++) {
    if (zip.readUInt32LE(at) !== 0x02014b50) throw new Error(`zip: bad directory entry ${n}`)
    const method = zip.readUInt16LE(at + 10)
    const size = zip.readUInt32LE(at + 20)
    const nameLen = zip.readUInt16LE(at + 28), extraLen = zip.readUInt16LE(at + 30), commentLen = zip.readUInt16LE(at + 32)
    const local = zip.readUInt32LE(at + 42)
    const name = zip.toString('utf8', at + 46, at + 46 + nameLen)
    if (zip.readUInt32LE(local) !== 0x04034b50) throw new Error(`zip: ${name}: no local header`)
    const start = local + 30 + zip.readUInt16LE(local + 26) + zip.readUInt16LE(local + 28)
    const data = zip.subarray(start, start + size)
    if (method === 0) files.set(name, Buffer.from(data))
    else if (method === 8) files.set(name, inflateRawSync(data))
    else throw new Error(`zip: ${name}: compression ${method}`)
    at += 46 + nameLen + extraLen + commentLen
  }
  return files
}

const entities: Record<string, string> = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" }
const unescape = (s: string) => s.replace(/&(#x[0-9a-f]+|#\d+|\w+);/gi, (m, e: string) =>
  e[0] === '#' ? String.fromCodePoint(e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10)) : entities[e] ?? m)

/** xmlText is the text of an Office XML part's text elements (Word's
 * w:t, DrawingML's a:t) in document order, joined by spaces and with
 * runs of white space evened out: what a reader of the file reads, in
 * its order. */
export function xmlText(xml: string): string {
  const parts = [...xml.matchAll(/<(w|a):t(?:\s[^>]*)?>([^<]*)<\/\1:t>/g)].map((m) => unescape(m[2]))
  return parts.join(' ').replace(/\s+/g, ' ').trim()
}

/** inOrder says where the reading order breaks: the first phrase not
 * found after the one before it, or null when every phrase comes in
 * order. White space is left out on both sides, so a line break or a
 * run split inside a phrase does not count, only the order of words. */
export function inOrder(text: string, phrases: string[]): string | null {
  const bare = (s: string) => s.replace(/\s+/g, '')
  const all = bare(text)
  let from = 0
  for (const p of phrases) {
    const at = all.indexOf(bare(p), from)
    if (at < 0) return all.includes(bare(p)) ? `"${p}" out of order` : `"${p}" missing`
    from = at + bare(p).length
  }
  return null
}

/** rtfText is an RTF file's text in order, for the same checks: groups
 * that hold no text a reader sees (the font and colour tables, a
 * picture, anything marked {\*...}) are left out, control words are
 * dropped (\par and \cell as a space), and \'hh and \uN become their
 * characters. It also throws when the braces do not balance, which no
 * reader opens. */
export function rtfText(rtf: string): string {
  let out = '', depth = 0, skipAt = 0
  const hidden = /^\{\\(\*|fonttbl|colortbl|stylesheet|info|pict)/
  for (let i = 0; i < rtf.length; i++) {
    const c = rtf[i]
    if (c === '{') {
      depth++
      if (!skipAt && hidden.test(rtf.slice(i, i + 12))) skipAt = depth
      continue
    }
    if (c === '}') {
      if (skipAt === depth) skipAt = 0
      if (--depth < 0) throw new Error(`rtf: an extra } at ${i}`)
      continue
    }
    if (c === '\\') {
      const m = /^\\(?:'([0-9a-f]{2})|u(-?\d+) ?\??|([a-z]+)(-?\d+)? ?|([\\{}]))/i.exec(rtf.slice(i, i + 40))
      if (!m) continue
      i += m[0].length - 1
      if (skipAt) continue
      if (m[1]) out += String.fromCharCode(parseInt(m[1], 16))
      else if (m[2]) out += String.fromCharCode((Number(m[2]) + 65536) % 65536)
      else if (m[3] === 'par' || m[3] === 'cell' || m[3] === 'line' || m[3] === 'tab') out += ' '
      else if (m[5]) out += m[5]
      continue
    }
    if (!skipAt && c !== '\n' && c !== '\r') out += c
  }
  if (depth !== 0) throw new Error(`rtf: ${depth} groups left open`)
  return out.replace(/\s+/g, ' ').trim()
}
