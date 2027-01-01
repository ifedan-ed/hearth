import { describe, expect, it } from 'vitest'
import { countRows, type CountsInput } from './counts'

const base: CountsInput = {
  ready: 100, waiting: 60920, skipped: 3, failed: 1, queued: 0, parts: 900, withVectors: 0, partsToEmbed: 0,
  meaningPossible: false, ocrPossible: true, waitingFiles: 60900, waitingMail: 20, recognised: 12, toReread: 4,
  settings: { embedModel: '', ocr: true, ocrMail: true },
}
const labels = (d: CountsInput) => countRows(d).map(([k]) => k)

describe('countRows', () => {
  it('counts documents waiting for recognition as waiting while it is on', () => {
    expect(labels(base)).toEqual(['Indexed', 'Waiting', 'Not indexed', 'Failed', 'Queued', 'Parts', 'To recognise', 'Recognised', 'Pages to read again'])
  })
  it('says recognition is off instead of a backlog when an admin switched it off', () => {
    const rows = countRows({ ...base, settings: { embedModel: '', ocr: false, ocrMail: false } })
    expect(rows).toContainEqual(['Text recognition off', 60920])
    expect(rows.map(([k]) => k)).not.toContain('Waiting')
    expect(rows.map(([k]) => k)).not.toContain('To recognise')
    expect(rows.map(([k]) => k)).not.toContain('Pages to read again')
    expect(rows).toContainEqual(['Recognised', 12])
  })
  it('counts mail alone as waiting while only mail is read', () => {
    const rows = countRows({ ...base, settings: { embedModel: '', ocr: false, ocrMail: true } })
    expect(rows).toContainEqual(['Waiting', 20])
    expect(rows).toContainEqual(['Text recognition off', 60900])
    expect(rows).toContainEqual(['To recognise', 20])
  })
  it('says the same where the server cannot recognise text', () => {
    expect(labels({ ...base, ocrPossible: false })).toEqual(['Indexed', 'Text recognition off', 'Not indexed', 'Failed', 'Queued', 'Parts'])
  })
})
