// A plain text file opened from Files (.txt, .csv, .log, .json, .yaml,
// .xml, source code: ../Viewer.tsx isPlainText): its text in the viewer's
// frame, with Edit for people who may change it. Editing is the file's
// text in a plain monospace text area, lines wrapped or not, and Save.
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
// hands it plain text files; isPlainText there says which).
import { useState } from 'react'
import type { OpenWithProps } from '../../../shell/modules'
import { useBackCloses } from '../../../lib/viewport'
import { Button, IconButton, Loading } from '../../../ui/ui'
import { can, P } from '../fapi'
import { TextFileAlert, useTextFile } from '../textfile'
import '../markdown/markdown.css'
import './plaintext.css'

// Large text areas are slow to edit, even when the file can be read.
const TEXT_EDIT_MAX = 5 * 1024 * 1024

export function PlainTextFile({ item, items, onOpen, onClose, onDetails, maxBytes }: OpenWithProps & { maxBytes: number }) {
  const f = useTextFile({ item, items, onOpen, onClose, mime: item.mime || 'text/plain', maxBytes, editBytes: TEXT_EDIT_MAX })
  const { file, editing, draft, setDraft } = f
  const [wrap, setWrap] = useState(wrapped)
  const big = (file?.size ?? item.size) > TEXT_EDIT_MAX
  // Why the file is shown but not edited (nothing for a read-only
  // share: it simply has no Edit, as a Markdown file).
  const note = f.unreadable ? 'Not UTF-8 text: shown read-only.' : big ? `Over ${TEXT_EDIT_MAX / 1024 / 1024} MB: shown read-only.` : null
  const editable = can(item, P.update) && !f.unreadable && !big && !item.crypt
  // A phone's back gesture closes, asking first when there are changes.
  useBackCloses(true, () => {
    if (!f.dirty) return onClose()
    void f.leave(onClose)
    return false
  })
  const toggleWrap = () => {
    setWrap(!wrap)
    rememberWrap(!wrap)
  }

  return (
    <div className={`viewer md-viewer text-viewer${editing ? ' editing' : ''}`} role="dialog" aria-modal="true" aria-label={item.name}>
      <div className="viewer-bar">
        <IconButton icon="x" label="Close" onClick={() => void f.leave(onClose)} />
        <span className="vname">{item.name}</span>
        {editing ? (
          <>
            <Button kind="primary" icon="save" className="md-save" busy={f.saving} disabled={!f.dirty} onClick={() => void f.save()}>Save</Button>
            <IconButton icon="eye" label="View" onClick={() => void f.leave(() => f.setEditing(false))} />
          </>
        ) : (
          editable && file && <IconButton icon="pencil" label="Edit" onClick={f.startEditing} />
        )}
        <IconButton icon="wrap" label="Wrap lines" aria-pressed={wrap} onClick={toggleWrap} />
        {/* The details sidebar sits under the viewer: close it to show
            them. Not while editing, which it would end (and on a phone the
            bar keeps room for the name). */}
        {!editing && <IconButton icon="info" label="Details" onClick={() => { onClose(); onDetails(item) }} />}
        <IconButton icon="download" label="Download" disabled={!f.download} onClick={f.download} />
      </div>
      <div className="viewer-stage text-stage">
        <TextFileAlert f={f} />
        {note && <p className="text-note" role="note">{note}</p>}
        {!file ? (f.error === null && <Loading />) : !editing ? (
          <pre className={`viewer-text text-body${wrap ? '' : ' nowrap'}`} tabIndex={0}>{file.text}</pre>
        ) : (
          <textarea className={`text-source${wrap ? '' : ' nowrap'}`} wrap={wrap ? 'soft' : 'off'} value={draft}
            onChange={(e) => setDraft(e.target.value)} aria-label="Text" spellCheck={false}
            autoCapitalize="off" autoCorrect="off" autoFocus={!matchMedia('(pointer: coarse)').matches} />
        )}
      </div>
    </div>
  )
}

// Wrapping long lines is on unless turned off; remembered per browser,
// as it belongs to the screen (a narrow phone, a wide monitor), not to
// the file.
const WRAP_KEY = 'hearth.text.nowrap'
function wrapped(): boolean {
  try {
    return localStorage.getItem(WRAP_KEY) !== '1'
  } catch {
    return true
  }
}
function rememberWrap(on: boolean) {
  try {
    if (on) localStorage.removeItem(WRAP_KEY)
    else localStorage.setItem(WRAP_KEY, '1')
  } catch {
    /* private mode */
  }
}
