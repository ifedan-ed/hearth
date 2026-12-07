// The Recognise text bar's × remembered per document, in this browser,
// for the person signed in (FillSign.tsx): a scan someone chose not to
// recognise does not ask again each time it is opened. A convenience of
// this device, not something to keep with the account; a private window,
// or storage refused, remembers it for as long as the page lasts.

// KEEP bounds the list: the oldest closings are forgotten first.
const KEEP = 500
const key = (userId: number) => `hearth.pdf.ocr-closed:${userId}`
// shown holds closings this page made when storage refused them.
const shown = new Set<string>()

function read(userId: number): number[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(key(userId)) ?? '[]')
    return Array.isArray(v) ? v.filter((x): x is number => typeof x === 'number') : []
  } catch {
    return [] // storage refused, or not a list: nothing closed
  }
}

/** ocrClosed says whether the person closed the bar for the file. */
export function ocrClosed(userId: number, fileId: number): boolean {
  return shown.has(`${userId}:${fileId}`) || read(userId).includes(fileId)
}

/** closeOcr remembers that the person closed the bar for the file. */
export function closeOcr(userId: number, fileId: number) {
  shown.add(`${userId}:${fileId}`)
  const ids = [...read(userId).filter((x) => x !== fileId), fileId].slice(-KEEP)
  try {
    localStorage.setItem(key(userId), JSON.stringify(ids))
  } catch {
    // Storage refused: remembered for this page only (shown).
  }
}
