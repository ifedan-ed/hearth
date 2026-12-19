// A Markdown file opened from Files: drawn formatted (ui/markdown), with
// an Edit toggle for people who may change it. Its code, and the
// renderer's, load only when a Markdown file is opened (modules/files.ts
// registers it as a lazy opener).
//
// The editor is the file's own text in a plain text area, beside a live
// preview on a wide screen and behind a Preview tab on a phone. Not the
// Notes editor: that rewrites a file into its own document and back,
// which changes Markdown it does not model (reference links, raw HTML,
// spacing, list markers); a file someone else wrote must come back
// exactly as it was except where it was edited (docs/decisions.md,
// "Markdown files").
//
// Reading, saving and conflicts are the text editors' shared hook
// (../textfile.tsx). Export PDF sets the file on Hearth's Markdown page
// through Typst on the server (internal/docpdf), when it is set up.
import { focusViewerClose } from '../viewerFocus'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useMedia } from '../../../lib/media'
import { navigate } from '../../../lib/router'
import type { OpenWithProps } from '../../../shell/modules'
import { DictateButton } from '../../../ui/dictate/Dictate'
import { MarkdownDocument } from '../../../ui/markdown'
import { Button, IconButton, Loading } from '../../../ui/ui'
import { ExportPDF } from '../ExportPDF'
import { can, P, urls } from '../fapi'
import { parent, routeOf } from '../paths'
import { TextFileAlert, useTextFile } from '../textfile'
import { resolveIn } from './refs'
import './markdown.css'
import '../../../ui/shared.css'

// wide: the editor shows its preview beside the text.
const WIDE = '(min-width: 900px)'

export function MarkdownFile({ item, items, onOpen, onClose, onDetails }: OpenWithProps) {
  const f = useTextFile({ item, items, onOpen, onClose, mime: 'text/markdown' })
  const { file, editing, draft, setDraft } = f
  const [tab, setTab] = useState<'write' | 'preview'>('write')
  const wide = useMedia(WIDE)
  const source = useRef<HTMLTextAreaElement>(null)
  const editable = can(item, P.update) && !f.unreadable && !item.crypt

  // A rendered file's pictures and links, read against its folder.
  const dir = parent(item.path)
  const image = useMemo(() => (ref: string) => {
    const p = resolveIn(dir, ref)
    return p ? urls.content(p) : null
  }, [dir])
  const link = useMemo(() => (ref: string) => {
    const p = resolveIn(dir, ref)
    if (!p) return null
    const sibling = parent(p) === dir ? items.find((i) => i.path === p && !i.isDir) : undefined
    return {
      href: routeOf(parent(p)),
      // A file in the same folder opens here; elsewhere, its folder.
      open: () => (sibling ? onOpen(sibling) : navigate(routeOf(parent(p)))),
    }
  }, [dir, items, onOpen])

  const startEditing = () => {
    setTab('write')
    f.startEditing()
  }

  // The preview follows the text after a pause (longer for long files,
  // which take longer to draw).
  const preview = useDebounced(draft, draft.length > 200_000 ? 800 : 150)
  const showPreview = editing && (wide || tab === 'preview')

  return (
    <div className="viewer md-viewer" role="dialog" aria-modal="true" aria-label={item.name}>
      <div className="viewer-bar">
        <IconButton icon="x" label="Close" ref={focusViewerClose} onClick={() => void f.leave(onClose)} />
        <span className="vname">{item.name}</span>
        {editing ? (
          <>
            <Button kind="primary" icon="save" className="md-save" busy={f.saving} disabled={!f.dirty} onClick={() => void f.save()}>Save</Button>
            <IconButton icon="eye" label="View" onClick={() => void f.leave(() => f.setEditing(false))} />
          </>
        ) : (
          editable && file && <IconButton icon="pencil" label="Edit" onClick={startEditing} />
        )}
        <ExportPDF item={item} dirty={f.dirty} />
        <IconButton icon="info" label="Details" onClick={() => void f.leave(() => onDetails(item))} />
        <IconButton icon="download" label="Download" disabled={!f.download} onClick={f.download} />
      </div>
      <div className={`viewer-stage md-stage${editing ? ' editing' : ''}`}>
        <TextFileAlert f={f} />
        {!file ? (f.error === null && <Loading />) : !editing ? (
          <article className="md-paper">
            <MarkdownDocument text={file.text} top={1} image={image} link={link} className="md-file" />
          </article>
        ) : (
          <div className={`md-edit${wide ? ' wide' : ''}`}>
            {!wide && (
              <div className="segmented" role="tablist" aria-label="Editor">
                <button role="tab" aria-selected={tab === 'write'} onClick={() => setTab('write')}>Write</button>
                <button role="tab" aria-selected={tab === 'preview'} onClick={() => setTab('preview')}>Preview</button>
              </div>
            )}
            {(wide || tab === 'write') && (
              <div className="md-source-wrap">
                <textarea ref={source} className="md-source" value={draft} onChange={(e) => setDraft(e.target.value)}
                  aria-label="Markdown" spellCheck autoFocus={wide} />
                <span className="md-dictate"><DictateButton target={source} /></span>
              </div>
            )}
            {showPreview && (
              <article className="md-paper md-preview" aria-label="Preview">
                <MarkdownDocument text={preview} top={1} image={image} link={link} className="md-file" />
              </article>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

// useDebounced is value once it has stopped changing for ms.
function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}
