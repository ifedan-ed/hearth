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
//
// With a source (a file of an end-to-end folder) nothing written in the
// file reaches the server: no Export PDF, no dictation, and paths written
// in it are not followed (they would ask Hearth for a name it must not
// see), so its pictures show their description.
import { TextEditorBar } from '../TextEditorBar'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useMedia } from '../../../lib/media'
import { navigate } from '../../../lib/router'
import type { OpenWithProps } from '../../../shell/modules'
import { DictateButton } from '../../../ui/dictate/Dictate'
import { MarkdownDocument } from '../../../ui/markdown'
import { Icon } from '../../../ui/icons'
import { Button, Loading } from '../../../ui/ui'
import { ExportPDF } from '../ExportPDF'
import { can, P, urls } from '../fapi'
import { parent, routeOf } from '../paths'
import type { TextSource } from '../textRead'
import { TextFileAlert, useTextFile } from '../textfile'
import { resolveIn } from './refs'
import './markdown.css'
import '../../../ui/shared.css'

// wide: the editor shows its preview beside the text.
const WIDE = '(min-width: 900px)'

export function MarkdownFile({ item, items, onOpen, onClose, onDetails, source: sealed }: OpenWithProps & { source?: TextSource }) {
  const f = useTextFile({ item, items, onOpen, onClose, mime: 'text/markdown', source: sealed })
  const { file, editing, draft, setDraft } = f
  const [tab, setTab] = useState<'write' | 'preview'>('write')
  const wide = useMedia(WIDE)
  const labelActions = !editing && !wide
  const [split, setSplit] = useState(true)
  const source = useRef<HTMLTextAreaElement>(null)
  const editable = can(item, P.update) && !f.unreadable && !item.crypt

  // A rendered file's pictures and links, read against its folder.
  const dir = parent(item.path)
  const image = useMemo(() => (ref: string) => {
    const p = sealed ? null : resolveIn(dir, ref)
    return p ? urls.content(p) : null
  }, [dir, sealed])
  const link = useMemo(() => (ref: string) => {
    const p = sealed ? null : resolveIn(dir, ref)
    if (!p) return null
    const sibling = parent(p) === dir ? items.find((i) => i.path === p && !i.isDir) : undefined
    return {
      href: routeOf(parent(p)),
      // A file in the same folder opens here; elsewhere, its folder.
      open: () => (sibling ? onOpen(sibling) : navigate(routeOf(parent(p)))),
    }
  }, [dir, items, onOpen, sealed])

  const startEditing = () => {
    setTab('write')
    f.startEditing()
  }

  // The preview follows the text after a pause (longer for long files,
  // which take longer to draw).
  const preview = useDebounced(draft, draft.length > 200_000 ? 800 : 150)
  const showPreview = editing && (wide ? split : tab === 'preview')

  return (
    <div className={`viewer writing md-viewer${editing ? ' editing' : ''}`} role="dialog" aria-modal="true" aria-label={item.name}>
      <TextEditorBar name={item.name} f={f} onClose={onClose} edit={editable && file ? startEditing : undefined} details={sealed ? undefined : () => onDetails(f.shown)} labelActions={labelActions}>
        {editing && (wide ? (
          <Button kind="ghost" icon="columns" aria-pressed={split} onClick={() => setSplit((shown) => !shown)}>Split view</Button>
        ) : (
          <div className="segmented" role="tablist" aria-label="Editor" onKeyDown={(e) => {
            if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return
            e.preventDefault()
            const write = e.key === 'Home' || (e.key !== 'End' && tab === 'preview')
            setTab(write ? 'write' : 'preview')
            e.currentTarget.querySelectorAll('button')[write ? 0 : 1].focus()
          }}>
            <button role="tab" aria-selected={tab === 'write'} tabIndex={tab === 'write' ? 0 : -1} onClick={() => setTab('write')}>Write</button>
            <button role="tab" aria-selected={tab === 'preview'} tabIndex={tab === 'preview' ? 0 : -1} onClick={() => setTab('preview')}>Preview</button>
          </div>
        ))}
        {editing && !sealed && (wide || tab === 'write') && <DictateButton target={source} />}
        {!sealed && <ExportPDF item={item} dirty={f.dirty} labeled={labelActions} />}
      </TextEditorBar>
      <div className={`viewer-stage md-stage${editing ? ' editing' : ''}`}>
        <TextFileAlert f={f} />
        {!file ? (f.error === null && <Loading />) : !editing ? (
          <article className="md-paper writing-paper">
            <MarkdownDocument text={file.text} top={1} image={image} link={link} className="md-file" />
          </article>
        ) : (
          <div className={`md-edit writing-paper${wide && split ? ' wide' : ''}`}>
            {/* Keep the source mounted between tabs so scrolling,
                selection and the browser's undo history survive. */}
            <div className="md-source-wrap" hidden={!wide && tab !== 'write'}>
              {wide && split && <div className="md-caption"><Icon name="codeBlock" size={16} />Markdown</div>}
              <textarea ref={source} className="md-source" value={draft} onChange={(e) => setDraft(e.target.value)} readOnly={f.settling}
                aria-label="Markdown" spellCheck={!sealed} autoFocus={wide} />
            </div>
            {showPreview && (
              <div className="md-preview-wrap">
                {wide && <div className="md-caption"><Icon name="eye" size={16} />Preview</div>}
                <article className="md-paper md-preview" aria-label="Preview">
                  <MarkdownDocument text={preview} top={1} image={image} link={link} className="md-file" />
                </article>
              </div>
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
