// What a Markdown file in Files needs besides the renderer: where a picture or link written in the file points in
// Files, and reading and writing the file's text without changing what
// the editor did not touch (its byte-order mark and line endings).

// resolveIn turns a reference written in a file in folder dir into a
// path in the same Files: "pic.png", "./img/a.png", "../a.png" against
// the folder, "/Photos/a.png" from the top. Its "?query" and "#part" are
// dropped and %20 and the like decoded, as a browser would. null when it
// climbs above the top or is not a path at all.
export function resolveIn(dir: string, ref: string): string | null {
  let r = ref.trim().replace(/[?#].*$/, '')
  if (!r) return null
  try {
    r = decodeURIComponent(r)
  } catch {
    /* a stray "%": the reference as written */
  }
  if (/[\u0000-\u001f\\]/.test(r)) return null
  const parts = r.startsWith('/') ? [] : dir.split('/').filter(Boolean)
  for (const seg of r.split('/')) {
    if (seg === '' || seg === '.') continue
    if (seg === '..') {
      if (!parts.length) return null
      parts.pop()
    } else parts.push(seg)
  }
  return parts.length ? '/' + parts.join('/') : null
}

// FileText is a file's text as the editor shows it, with what it needs to
// write the file back the way it was: a UTF-8 byte-order mark and CRLF
// line endings (a textarea turns every line ending into "\n").
export type FileText = { text: string; bom: boolean; crlf: boolean }

const BOM = [0xef, 0xbb, 0xbf]

// decodeText reads a file's bytes. Text that is not valid UTF-8 comes
// back null: shown, it would be guessed at, and saved, mangled.
export function decodeText(bytes: Uint8Array): FileText | null {
  const bom = bytes.length >= 3 && BOM.every((b, i) => bytes[i] === b)
  let raw: string
  try {
    raw = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bom ? bytes.subarray(3) : bytes)
  } catch {
    return null
  }
  // The editor sees "\n" only (a text area would change any other ending
  // itself, and then an untouched file would look changed). A file whose
  // every line ends in CRLF is written back so; one that mixes endings
  // is written with "\n" throughout once it is edited.
  const crlf = raw.includes('\r\n') && !/(^|[^\r])\n/.test(raw)
  return { text: raw.replace(/\r\n?/g, '\n'), bom, crlf }
}

// encodeText writes the editor's text back with the file's own byte-order
// mark and line endings.
export function encodeText(text: string, like: Omit<FileText, 'text'>): Uint8Array {
  const body = new TextEncoder().encode(like.crlf ? text.replace(/\r?\n/g, '\r\n') : text)
  if (!like.bom) return body
  const out = new Uint8Array(body.length + 3)
  out.set(BOM)
  out.set(body, 3)
  return out
}
