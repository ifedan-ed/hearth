// Character references (&amp;, &copy;, &#169;) in Markdown text and raw
// HTML, turned into the characters they name. The Markdown lexer leaves
// most of them as written (its own renderer hands them to the browser's
// HTML parser); Hearth draws text through React, which would show
// "&amp;" literally, so they are decoded here.
//
// Only the references people actually type are known by name; the full
// HTML table is 2,000 entries (tens of kilobytes) for characters nobody
// writes as names. An unknown name stays as written, which is what a
// reader would see in the file anyway.

const named: Record<string, string> = {
  amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ',
  copy: '©', reg: '®', trade: '™', hellip: '…', mdash: '—', ndash: '–',
  lsquo: '‘', rsquo: '’', ldquo: '“', rdquo: '”', laquo: '«', raquo: '»',
  times: '×', divide: '÷', deg: '°', plusmn: '±', middot: '·', bull: '•',
  euro: '€', pound: '£', yen: '¥', cent: '¢', sect: '§', para: '¶',
  larr: '←', rarr: '→', uarr: '↑', darr: '↓', harr: '↔', rArr: '⇒', lArr: '⇐',
  le: '≤', ge: '≥', ne: '≠', asymp: '≈', infin: '∞', micro: 'µ', frac12: '½',
  frac14: '¼', frac34: '¾', sup2: '²', sup3: '³', ensp: ' ', emsp: ' ',
  thinsp: ' ', zwj: '‍', zwnj: '‌', shy: '­', iexcl: '¡', iquest: '¿',
}

const reference = /&(?:#[xX]([0-9a-fA-F]{1,6})|#([0-9]{1,7})|([A-Za-z][A-Za-z0-9]{1,31}));/g

// codePoint keeps a numeric reference only when it names a character a
// page may show: never NUL, a surrogate half or beyond Unicode, which
// browsers replace with U+FFFD as well.
function codePoint(n: number): string {
  if (n === 0 || n > 0x10ffff || (n >= 0xd800 && n <= 0xdfff)) return '�'
  return String.fromCodePoint(n)
}

// decodeEntities replaces every known character reference in s.
export function decodeEntities(s: string): string {
  if (!s.includes('&')) return s
  return s.replace(reference, (whole, hex: string | undefined, dec: string | undefined, name: string | undefined) => {
    if (hex) return codePoint(parseInt(hex, 16))
    if (dec) return codePoint(parseInt(dec, 10))
    return name && Object.hasOwn(named, name) ? named[name] : whole
  })
}
