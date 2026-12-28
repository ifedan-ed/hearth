// "From Hearth" in the editor (its picture menus, Insert's Hearth file
// button, mail merge and Compare): Hearth's own file picker over the
// editor, and what the editor is then handed. The engine holds no session of the person, so
// this page reads a picture through the ordinary API (which converts what
// office programs do not show, and refuses what may not leave Hearth) and
// hands over its bytes. The list of a mail merge and a document to compare
// with are fetched by the engine, from an address signed for that one file
// and a few minutes. Any other file goes in as a link to it, which opens
// only for people who may open the file. Loaded when first asked for
// (Frame.tsx).
import { useEffect, useRef, useState } from 'react'
import type { Item } from '../files/fapi'
import { isPicture } from '../files/image/kinds'
import { PickFiles } from '../files/pick'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import { officeApi } from './api'

type Kind = 'spreadsheet' | 'document'

/** What the editor asked for: pictures (several where it takes several), a
 *  link to a file, or a file to read (use: the editor's word for what for). */
export type Asked = { what: 'picture'; multiple?: boolean } | { what: 'link' } | { what: 'file'; kind: Kind; use: string }

// The files the engine reads for each kind (internal/office source.go).
const KINDS: Record<Kind, RegExp> = { spreadsheet: /\.(xlsx|xls|ods|csv)$/i, document: /\.(docx|doc|odt|rtf)$/i }
const USES: Record<string, string> = { mailmerge: 'Mail merge list', compare: 'Compare with', combine: 'Combine with', 'insert-text': 'Text from a file' }

const titleOf = (asked: Asked) =>
  asked.what === 'picture' ? 'Image from Hearth' : asked.what === 'link' ? 'Link to a file' : USES[asked.use] ?? 'File from Hearth'

// TOGETHER is the most the pictures of one answer may weigh as sent: the
// engine closes a connection that sends it over 100 MB at once.
const TOGETHER = 95_000_000

export function FromHearth({ asked, answer, onClose }: { asked: Asked; answer: (message: string, values: Record<string, unknown>) => void; onClose: () => void }) {
  const [reading, setReading] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const ctl = useRef<AbortController | null>(null)
  useEffect(() => () => ctl.current?.abort(), [])

  const insert = async (items: Item[]) => {
    const { signal } = (ctl.current = new AbortController())
    setReading(true)
    try {
      const pictures: string[] = []
      let size = 0
      for (const it of items) {
        const { url } = await officeApi.picture(it.id, signal)
        size += url.length
        if (size > TOGETHER) throw new Error('These pictures are too large to insert together')
        pictures.push(url)
      }
      // One goes as every WOPI host sends it, which each engine takes.
      answer('Action_InsertGraphic', pictures.length === 1 ? { url: pictures[0] } : { urls: pictures })
      onClose()
    } catch (e) {
      if (!signal.aborted) setError(e)
    }
  }
  const link = ([it]: Item[]) => {
    answer('Hearth_InsertFileLink', { url: `${location.origin}/files/id/${it.id}`, text: it.name })
    onClose()
  }

  const read = async ([it]: Item[], kind: Kind) => {
    const { signal } = (ctl.current = new AbortController())
    setReading(true)
    try {
      const source = await officeApi.source(it.id, kind, signal)
      answer('Hearth_SetFile', { ...source })
      onClose()
    } catch (e) {
      if (!signal.aborted) setError(e)
    }
  }

  const title = titleOf(asked)
  if (reading) {
    return (
      <Dialog open title={title} onClose={onClose}>
        <div className="stack" aria-live="polite">
          {error ? <ErrorText error={error} /> : <div className="office-repair-busy"><Loading /></div>}
          <div className="actions"><Button onClick={onClose}>{error ? 'Done' : 'Cancel'}</Button></div>
        </div>
      </Dialog>
    )
  }
  if (asked.what === 'picture') return <PickFiles title={title} action="Insert" multiple={asked.multiple} accept={isPicture} onClose={onClose} onPick={(items) => void insert(items)} />
  if (asked.what === 'link') return <PickFiles title={title} action="Insert" accept={(it) => !it.isDir} onClose={onClose} onPick={link} />
  // An end-to-end encrypted file is sealed to the server and the engine.
  const reads = (it: Item) => !it.isDir && it.crypt?.mode !== 'e2ee' && KINDS[asked.kind].test(it.name)
  return <PickFiles title={title} action="Choose" accept={reads} onClose={onClose} onPick={(items) => void read(items, asked.kind)} />
}
