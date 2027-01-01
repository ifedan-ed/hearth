// The tiles of Administration, Search index's counts. Documents waiting
// for text recognition while an admin has it switched off are not a
// backlog: nothing will read them until it is on. "Waiting 60,920" read
// like a stuck queue (review 2026-12-15, B4), so those documents are
// counted under "Text recognition off" instead. Files and mail's
// attachments have a switch each, so there can be some of both.
import type { Schemas } from '../../api/client'

type Status = Schemas['IndexStatus']

// What countRows and recognitionOn read of the status.
export type CountsInput = Pick<Status, 'ready' | 'waiting' | 'skipped' | 'failed' | 'queued' | 'parts' | 'withVectors' | 'partsToEmbed' |
  'meaningPossible' | 'ocrPossible' | 'waitingFiles' | 'waitingMail' | 'recognised' | 'toReread'> & { settings: Pick<Status['settings'], 'embedModel' | 'ocr' | 'ocrMail'> }

type Switches = Pick<CountsInput, 'ocrPossible'> & { settings: Pick<Status['settings'], 'ocr' | 'ocrMail'> }

// recognitionOn: this server can recognise text and an admin has it on
// for documents of this kind.
export const recognitionOn = (d: Switches, kind: string) => d.ocrPossible && !!(kind === 'mail' ? d.settings.ocrMail : d.settings.ocr)

// recognising: how many documents wait for a recognition that is on.
export const recognising = (d: Switches & Pick<CountsInput, 'waitingFiles' | 'waitingMail'>) =>
  (recognitionOn(d, 'file') ? d.waitingFiles : 0) + (recognitionOn(d, 'mail') ? d.waitingMail : 0)

// The off state's label: shown for the tile and for each document's
// state in the list of those not indexed.
export const recognitionOff = 'Text recognition off'

// countRows: [label, count] for each tile, in order.
export function countRows(d: CountsInput): [string, number][] {
  const on = recognitionOn(d, 'file') || recognitionOn(d, 'mail')
  const left = d.waitingFiles + d.waitingMail - recognising(d)
  const rows: [string, number][] = [['Indexed', d.ready]]
  if (on) rows.push(['Waiting', Math.max(0, d.waiting - left)])
  if (!on || left > 0) rows.push([recognitionOff, on ? left : d.waiting])
  rows.push(['Not indexed', d.skipped], ['Failed', d.failed], ['Queued', d.queued], ['Parts', d.parts])
  if (d.settings.embedModel) rows.push(['With meaning', d.withVectors], ['Parts to embed', d.partsToEmbed])
  else if (d.meaningPossible) rows.push(['Parts to embed', d.parts])
  if (on) rows.push(['To recognise', recognising(d)])
  if (d.ocrPossible) rows.push(['Recognised', d.recognised])
  if (on && d.toReread > 0) rows.push(['Pages to read again', d.toReread])
  return rows
}
