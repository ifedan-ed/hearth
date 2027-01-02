// A plain text file opened from Files (.txt, .csv, .log, .json, .yaml,
// .xml, source code: ../Viewer.tsx isPlainText): its text in the viewer's
// frame, with Edit for people who may change it. Editing is the file's
// text in a plain text area, lines wrapped or not, and Save.
//
// Reading, saving and conflicts are the text editors' shared hook
// (../textfile.tsx), as for Markdown and Typst: Files' ordinary write
// with If-Match (a version of the old content kept, locks and quota
// honoured, a lock's refusal shown in the bar), the file's byte-order
// mark and line endings written back as they were, and the three ways
// out of a conflict.
//
// A file that is not UTF-8, or larger than TEXT_EDIT_MAX, is shown
// read-only with a note saying why; a read-only share has no Edit.
// This file loads only when a text file opens (the viewer, ../Viewer.tsx,
// hands it plain text files; isPlainText in ../viewerKinds says which).
import { useEffect, useState } from 'react'
import type { OpenWithProps } from '../../../shell/modules'
import { Button, Loading } from '../../../ui/ui'
import { can, P } from '../fapi'
import { TextEditorBar } from '../TextEditorBar'
import type { TextSource } from '../textRead'
import { TextFileAlert, useTextFile } from '../textfile'
import { isCsv } from './csv'
import { CsvTable } from './CsvTable'
import '../markdown/markdown.css'
import './plaintext.css'

// Large text areas are slow to edit, even when the file can be read.
const TEXT_EDIT_MAX = 5 * 1024 * 1024

export function PlainTextFile({ item, items, onOpen, onClose, onDetails, maxBytes, source }: OpenWithProps & { maxBytes: number; source?: TextSource }) {
  const f = useTextFile({ item, items, onOpen, onClose, mime: item.mime || 'text/plain', maxBytes, editBytes: TEXT_EDIT_MAX, source })
  const { file, editing, draft, setDraft } = f
  const [nowrap, toggleWrap] = useDisplayChoice('hearth.text.nowrap')
  const [fixed, toggleFixed] = useDisplayChoice('hearth.text.fixed')
  const [asText, toggleTable] = useDisplayChoice('hearth.csv.text')
  const wrap = !nowrap
  // A .csv is read as a table, and edited as the text it is.
  const csv = isCsv(item.name) && !editing
  const table = csv && !asText
  const big = (file?.size ?? item.size) > TEXT_EDIT_MAX
  // Why the file is shown but not edited (nothing for a read-only
  // share: it simply has no Edit, as a Markdown file).
  const note = f.unreadable ? 'Not UTF-8 text: shown read-only.' : big ? `Over ${TEXT_EDIT_MAX / 1024 / 1024} MB: shown read-only.` : null
  const editable = can(item, P.update) && !f.unreadable && !big && !item.crypt
  // An empty file, as one just made is, has nothing to read: it opens to
  // be written.
  useEffect(() => { if (file?.text === '' && editable) f.startEditing() }, [!file])
  // Use the reader's preferred face for notes. Column-based
  // files and code always stay fixed-width.
  const prose = /\.txt$/i.test(item.name)
  const kind = prose && !fixed ? ' prose' : ''
  return (
    <div className={`viewer writing text-viewer${editing ? ' editing' : ''}`} role="dialog" aria-modal="true" aria-label={item.name}>
      <TextEditorBar name={item.name} f={f} onClose={onClose} edit={editable && file ? f.startEditing : undefined}
        details={source ? undefined : () => onDetails(f.shown)}>
        {csv && <Button kind="ghost" icon="table" aria-pressed={table} onClick={toggleTable}>Table</Button>}
        {!table && <Button kind="ghost" icon="wrap" aria-pressed={wrap} onClick={toggleWrap}>Wrap lines</Button>}
        {prose && <Button kind="ghost" icon="codeBlock" aria-pressed={fixed} onClick={toggleFixed}>Fixed width</Button>}
      </TextEditorBar>
      <div className="viewer-stage text-stage">
        <TextFileAlert f={f} />
        {note && <p className="text-note" role="note">{note}</p>}
        {!file ? (f.error === null && <Loading />) : table ? <CsvTable text={file.text} /> : !editing ? (
          <pre className={`viewer-text text-body writing-paper${kind}${wrap ? '' : ' nowrap'}`} tabIndex={0}>{file.text}</pre>
        ) : (
          <textarea className={`text-source writing-paper${kind}${wrap ? '' : ' nowrap'}`} wrap={wrap ? 'soft' : 'off'} value={draft}
            onChange={(e) => setDraft(e.target.value)} readOnly={f.settling} aria-label="Text" spellCheck={false}
            autoCapitalize="off" autoCorrect="off" autoFocus={!matchMedia('(pointer: coarse)').matches} />
        )}
      </div>
    </div>
  )
}

// Display settings belong to the browser. Neither changes the file.
function useDisplayChoice(key: string) {
  const [on, setOn] = useState(() => {
    try {
      return localStorage.getItem(key) === '1'
    } catch {
      return false
    }
  })
  const toggle = () => {
    setOn(!on)
    try {
      if (on) localStorage.removeItem(key)
      else localStorage.setItem(key, '1')
    } catch {
      /* Private mode still allows a change until the viewer closes. */
    }
  }
  return [on, toggle] as const
}
