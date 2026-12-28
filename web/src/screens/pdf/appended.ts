// What a save sends: pdf.js saves a document as an incremental update
// (the file's bytes as they were, then the objects it changed), so only
// the part after the file's own bytes needs to go to the server
// (pdfops Save, appendAt). A highlight on a 60 MB book is then a few
// kilobytes up, not 60 MB.

// appended answers the part of saved that follows original, or null when
// saved does not begin with original byte for byte (a file pdf.js had to
// write anew), which is then sent whole.
export function appended(original: Uint8Array, saved: Uint8Array): Uint8Array | null {
  const n = original.length
  if (saved.length <= n || !samePrefix(original, saved)) return null
  return saved.subarray(n)
}

// samePrefix says whether b begins with a, comparing four bytes at a time
// where both are aligned for it (a 60 MB book is compared in tens of
// milliseconds).
function samePrefix(a: Uint8Array, b: Uint8Array): boolean {
  const n = a.length
  let i = 0
  if (a.byteOffset % 4 === 0 && b.byteOffset % 4 === 0) {
    const words = Math.floor(n / 4)
    const wa = new Uint32Array(a.buffer, a.byteOffset, words)
    const wb = new Uint32Array(b.buffer, b.byteOffset, words)
    for (let k = 0; k < words; k++) if (wa[k] !== wb[k]) return false
    i = words * 4
  }
  for (; i < n; i++) if (a[i] !== b[i]) return false
  return true
}

// beyondLatin says whether a typed text box or field value among held
// (what pdf.js's editors and form hold) has a letter past Western European
// ones: pdf.js stores such text without drawing it, and the server draws
// it (pdfops Save, letters). Plain text costs nothing.
export function beyondLatin(held: Iterable<unknown> | undefined): boolean {
  for (const v of held ?? []) {
    const value = (v as { value?: unknown } | null)?.value
    if ([value].flat().some((s) => typeof s === 'string' && /[\u0100-\uffff]/.test(s))) return true
  }
  return false
}
