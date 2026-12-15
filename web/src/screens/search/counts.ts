// The tiles of Administration, Search index's counts. Documents waiting
// for text recognition while an admin has it switched off are not a
// backlog: nothing will read them until it is on. "Waiting 60,920" read
// like a stuck queue (review 2026-12-15, B4), so with recognition off
// those documents are counted under "Text recognition off" instead, and
// the recognition backlog ("To recognise", the same documents) is not
// shown.
import type { Schemas } from '../../api/client'

type Status = Schemas['IndexStatus']

// What countRows and recognitionOn read of the status.
export type CountsInput = Pick<Status, 'ready' | 'waiting' | 'skipped' | 'failed' | 'queued' | 'parts' | 'withVectors' | 'partsToEmbed' |
  'meaningPossible' | 'ocrPossible' | 'toRecognise' | 'recognised' | 'toReread'> & { settings: Pick<Status['settings'], 'embedModel' | 'ocr'> }

// recognitionOn: this server can recognise text and an admin has it on.
export const recognitionOn = (d: Pick<CountsInput, 'ocrPossible'> & { settings: Pick<Status['settings'], 'ocr'> }) => d.ocrPossible && d.settings.ocr

// The off state's label: shown for the tile and for each document's
// state in the list of those not indexed.
export const recognitionOff = 'Text recognition off'

// countRows: [label, count] for each tile, in order.
export function countRows(d: CountsInput): [string, number][] {
  const on = recognitionOn(d)
  const rows: [string, number][] = [
    ['Indexed', d.ready], [on ? 'Waiting' : recognitionOff, d.waiting], ['Not indexed', d.skipped], ['Failed', d.failed],
    ['Queued', d.queued], ['Parts', d.parts],
  ]
  if (d.settings.embedModel) rows.push(['With meaning', d.withVectors], ['Parts to embed', d.partsToEmbed])
  else if (d.meaningPossible) rows.push(['Parts to embed', d.parts])
  if (on) rows.push(['To recognise', d.toRecognise])
  if (d.ocrPossible) rows.push(['Recognised', d.recognised])
  if (on && d.toReread > 0) rows.push(['Pages to read again', d.toReread])
  return rows
}
