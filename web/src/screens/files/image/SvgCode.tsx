// The SVG code view: the drawing's text beside a live preview of it (on a
// phone, two tabs). The preview is always the sanitised form, drawn as an
// image: what the server would draw and serve, never the text as typed
// inlined into Hearth's page. Save writes the text as a new version (only
// if the file is still the one opened); Clean saves the sanitised form;
// Export draws it as a picture at a chosen width, saved beside it.
import { useEffect, useState } from 'react'
import { useMedia } from '../../../lib/media'
import { useBackCloses } from '../../../lib/viewport'
import { ask, Button, ErrorText, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { filesApi, fileText, type Item } from '../fapi'
import { picturesApi } from './api'
import './editor.css'

export default function SvgCode({ item, writable, onClose, onSaved }: { item: Item; writable: boolean; onClose: () => void; onSaved: (it: Item) => void }) {
  const phone = useMedia('(max-width: 720px)')
  const [text, setText] = useState<string | null>(null)
  const [unread, setUnread] = useState<unknown>(null)
  const [orig, setOrig] = useState('')
  const [preview, setPreview] = useState<{ url: string; removed: string[] } | null>(null)
  const [bad, setBad] = useState<string | null>(null)
  const [pane, setPane] = useState<'code' | 'preview'>('code')
  const [width, setWidth] = useState(1024)
  useEffect(() => {
    setUnread(null)
    fileText(item.path).then((t) => { setText(t); setOrig(t) }, setUnread)
  }, [item.path, item.etag])
  // The preview follows the text after a short pause.
  useEffect(() => {
    if (text === null) return
    let live = true
    const t = setTimeout(() => {
      picturesApi.cleanText(text).then((r) => {
        if (!live) return
        setBad(null)
        setPreview((old) => {
          if (old) URL.revokeObjectURL(old.url)
          return { url: URL.createObjectURL(new Blob([r.svg], { type: 'image/svg+xml' })), removed: r.removed }
        })
      }, (e) => live && setBad(e instanceof Error ? e.message : 'Not a valid SVG'))
    }, 300)
    return () => { live = false; clearTimeout(t) }
  }, [text])
  const save = useAction(async () => {
    const it = await filesApi.save(item.path, new Blob([text ?? ''], { type: 'image/svg+xml' }), item.etag)
    toast('Saved')
    onSaved(it)
  })
  const clean = useAction(async () => {
    const r = await picturesApi.cleanFile(item.id, item.etag)
    toast(r.count ? `Removed: ${r.removed.join(', ')}` : 'Nothing to remove')
    onSaved(r.file)
  })
  const exp = useAction(async () => {
    const it = await picturesApi.exportSvg(item.id, width, 'png')
    toast(`Saved as ${it.name}`)
  })
  const dirty = text !== null && text !== orig
  const close = async () => {
    if (dirty && !(await ask('Your changes have not been saved.', 'Discard changes'))) return
    onClose()
  }
  useBackCloses(true, () => {
    if (!dirty) return onClose()
    void close()
    return false
  }, true)
  return (
    <div className="ed svg-code" role="dialog" aria-modal="true" aria-label={`Code of ${item.name}`}>
      <header className="ed-bar">
        <IconButton icon="x" label="Close" onClick={() => void close()} />
        <span className="ed-name">{item.name}</span>
        <span className="ed-spacer" />
        {writable && preview && preview.removed.length > 0 && !dirty && <Button onClick={() => void clean.run()} busy={clean.busy}>Clean</Button>}
        {writable && <Button kind="primary" icon="save" disabled={!dirty || !!bad} busy={save.busy} onClick={() => void save.run()}>Save</Button>}
      </header>
      <ErrorText error={unread || save.error || clean.error || exp.error} />
      {phone && (
        <nav className="ed-tabs svg-tabs" role="tablist">
          <button type="button" role="tab" aria-selected={pane === 'code'} className={pane === 'code' ? 'on' : ''} onClick={() => setPane('code')}>Code</button>
          <button type="button" role="tab" aria-selected={pane === 'preview'} className={pane === 'preview' ? 'on' : ''} onClick={() => setPane('preview')}>Preview</button>
        </nav>
      )}
      <div className="svg-panes">
        {(!phone || pane === 'code') && (text === null ? !unread && <Loading /> : (
          <textarea className="svg-text" aria-label="SVG code" spellCheck={false} value={text} readOnly={!writable} onChange={(e) => setText(e.target.value)} />
        ))}
        {(!phone || pane === 'preview') && (
          <div className="svg-preview">
            {bad ? <p className="svg-bad" role="alert">{bad}</p> : preview ? <img src={preview.url} alt="Preview" data-testid="svg-preview" /> : <Loading />}
            {preview && preview.removed.length > 0 && <p className="svg-removed" data-testid="svg-removed">Not drawn: {preview.removed.join(', ')}</p>}
            <div className="ed-row svg-export">
              <label>PNG width<input className="ed-input" type="number" min={1} max={16384} inputMode="numeric" value={width} onChange={(e) => setWidth(Number(e.target.value))} /></label>
              <Button onClick={() => void exp.run()} busy={exp.busy} disabled={dirty || width < 1}>Export</Button>
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
