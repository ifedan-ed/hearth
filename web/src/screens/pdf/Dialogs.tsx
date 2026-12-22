// The PDF tools that start outside a document: a new PDF (blank, typed
// text, or pictures a page each), a PDF of pictures chosen in Files, a
// new PDF form (opened in Prepare
// form), merging PDFs, and turning an office file into a PDF. Files' New
// menu and the PDF home open them.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { currentBoot } from '../../lib/boot'
import { navigate } from '../../lib/router'
import type { NewFileDialogProps, SelectionDialogProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import type { Item } from '../files/fapi'
import { convertible, folderOf, pdfApi } from './api'
import { PickFiles } from '../files/pick'
import { PickFolder } from '../files/PickFolder'
import { basename, splitExt } from '../files/paths'
import { isPagePicture, isPdfItem } from './Pick'
import { PAPER, PaperFields, PicturePages } from './PicturePages'

/** The New menu's "New PDF". */
export function NewPdf({ folder, onDone, onClose }: NewFileDialogProps) {
  const [name, setName] = useState('Document')
  const [from, setFrom] = useState<'blank' | 'text' | 'images'>('blank')
  const [pages, setPages] = useState('1')
  const [text, setText] = useState('')
  const [images, setImages] = useState<Item[]>([])
  const [paper, setPaper] = useState(PAPER)
  const [picking, setPicking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try {
      const n = await pdfApi.create({ folder, name: name.trim(), from, pages: Number(pages) || 1, text, images: images.map((i) => i.id), ...(from === 'images' ? paper : {}) })
      onDone(n as unknown as Item)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  const ok = name.trim() && (from === 'blank' || (from === 'text' ? text.trim() : images.length > 0))
  return (
    <Dialog open title="New PDF" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field label="Name" value={name} required maxLength={240} autoFocus onChange={(e) => setName(e.target.value)} onFocus={(e) => e.target.select()} />
        <fieldset className="choice block">
          <label><input type="radio" checked={from === 'blank'} onChange={() => setFrom('blank')} /> Blank pages</label>
          <label><input type="radio" checked={from === 'text'} onChange={() => setFrom('text')} /> From text</label>
          <label><input type="radio" checked={from === 'images'} onChange={() => setFrom('images')} /> From pictures, a page each</label>
        </fieldset>
        {from === 'blank' && <Field label="Pages" inputMode="numeric" value={pages} onChange={(e) => setPages(e.target.value)} />}
        {from === 'text' && (
          <div className="field">
            <label htmlFor="pdf-new-text">Text</label>
            <textarea id="pdf-new-text" dir="auto" rows={6} value={text} onChange={(e) => setText(e.target.value)} />
          </div>
        )}
        {from === 'images' && (
          <>
            {images.length > 0 && <PicturePages items={images} onChange={setImages} paper={paper} />}
            {images.length > 0 && <PaperFields value={paper} onChange={setPaper} />}
            <Button icon="image" onClick={() => setPicking(true)}>{images.length ? 'Choose other pictures…' : 'Choose pictures…'}</Button>
          </>
        )}
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={!ok}>Create</Button>
        </div>
      </form>
      {picking && <PickFiles title="Pictures" action="Use" multiple accept={isPagePicture} start={folder} onClose={() => setPicking(false)} onPick={(l) => { setImages(l); setPicking(false) }} />}
    </Dialog>
  )
}

/** "Make PDF" on pictures chosen in Files: a page each, in this order,
 * saved beside them. Closing it stops the making. */
export function PicturesToPdf({ items, onDone, onClose }: SelectionDialogProps) {
  const [pages, setPages] = useState(items)
  const [paper, setPaper] = useState(PAPER)
  const folder = folderOf(items[0].path)
  const [name, setName] = useState(items.length === 1 ? splitExt(items[0].name)[0] : basename(folder) || 'Pictures')
  const stop = useRef<AbortController>(undefined)
  useEffect(() => () => stop.current?.abort(), [])
  const make = useAction(async () => {
    stop.current = new AbortController()
    const n = await pdfApi.create({ folder, name: name.trim(), from: 'images', images: pages.map((p) => p.id), ...paper }, stop.current.signal)
    toast(`Made ${n.name}`, { label: 'Open', run: () => navigate(`/pdf/${n.id}`) })
    onDone()
    onClose()
  })
  return (
    <Dialog open title="Make PDF" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void make.run() }}>
        <PicturePages items={pages} onChange={setPages} paper={paper} />
        <PaperFields value={paper} onChange={setPaper} />
        <Field label="Name" value={name} required maxLength={240} onChange={(e) => setName(e.target.value)} />
        <ErrorText error={make.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={make.busy} disabled={!name.trim()}>Make PDF</Button>
        </div>
      </form>
    </Dialog>
  )
}

/** The New menu's "New PDF form": a blank page, or a PDF or office file
 * (an office file is converted to a new PDF beside it), opened in
 * Prepare form, which looks for the fields a printed form has
 * (docs/plans/prepare-form.md). A PDF chosen is prepared itself: its
 * versions keep it as it was. */
export function NewPdfForm({ folder, onClose }: NewFileDialogProps) {
  const [name, setName] = useState('Form')
  const [from, setFrom] = useState<'blank' | 'file'>('blank')
  const [file, setFile] = useState<Item | null>(null)
  const [picking, setPicking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try {
      let id: number
      if (from === 'blank') id = (await pdfApi.create({ folder, name: name.trim(), from: 'blank', pages: 1 })).id
      else if (file && isPdfItem(file)) id = file.id
      else id = (await pdfApi.convert(file!.id)).id
      onClose()
      navigate(`/pdf/${id}?prepare=1`)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  const ok = from === 'blank' ? !!name.trim() : !!file
  return (
    <Dialog open title="New PDF form" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <fieldset className="choice block">
          <label><input type="radio" checked={from === 'blank'} onChange={() => setFrom('blank')} /> Blank page</label>
          <label><input type="radio" checked={from === 'file'} onChange={() => { setFrom('file'); if (!file) setPicking(true) }} /> From a PDF or document</label>
        </fieldset>
        {from === 'blank' && <Field label="Name" value={name} required maxLength={240} autoFocus onChange={(e) => setName(e.target.value)} onFocus={(e) => e.target.select()} />}
        {from === 'file' && (
          <>
            {file && <ul className="pdf-list"><li><span>{file.name}</span></li></ul>}
            <Button icon="file" onClick={() => setPicking(true)}>{file ? 'Choose another…' : 'Choose…'}</Button>
          </>
        )}
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={!ok}>Create</Button>
        </div>
      </form>
      {picking && <PickFiles title="PDF or document" action="Use" accept={(it) => isPdfItem(it) || (!!currentBoot()?.pdf?.convert && convertible.test(it.name))} start={folder}
        onClose={() => setPicking(false)} onPick={(l) => { setFile(l[0] ?? null); setPicking(false) }} />}
    </Dialog>
  )
}

/** Merge PDFs, in the order shown, into a new one. */
export function MergeDialog({ onDone, onClose }: { onDone: (id: number) => void; onClose: () => void }) {
  const [files, setFiles] = useState<Item[]>([])
  // The picker opens once this dialog is up, so it lies on top of it
  // (a modal shown later is above one shown earlier).
  const [picking, setPicking] = useState(false)
  useEffect(() => setPicking(true), [])
  const [name, setName] = useState('Merged')
  const [folder, setFolder] = useState('')
  const [choosingFolder, setChoosingFolder] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const where = folder || (files[0] ? folderOf(files[0].path) : '/')
  const move = (i: number, d: number) => {
    const next = [...files]
    ;[next[i], next[i + d]] = [next[i + d], next[i]]
    setFiles(next)
  }
  return (
    <Dialog open title="Merge PDFs" onClose={onClose}>
      <form className="stack" onSubmit={async (e) => {
        e.preventDefault()
        setBusy(true)
        try { onDone((await pdfApi.merge(files.map((f) => f.id), where, name.trim())).id) } catch (err) { setError(err) } finally { setBusy(false) }
      }}>
        <ol className="pdf-list pdf-order" aria-label="PDFs in order">
          {files.map((f, i) => (
            <li key={f.id}>
              <span><Icon name="pdf" size={18} /> {f.name}</span>
              <span>
                <IconButton icon="chevronUp" label={`Move ${f.name} up`} disabled={i === 0} onClick={() => move(i, -1)} />
                <IconButton icon="chevronDown" label={`Move ${f.name} down`} disabled={i === files.length - 1} onClick={() => move(i, 1)} />
                <IconButton icon="x" label={`Leave out ${f.name}`} onClick={() => setFiles(files.filter((x) => x.id !== f.id))} />
              </span>
            </li>
          ))}
        </ol>
        <Button icon="plus" onClick={() => setPicking(true)}>Add PDFs…</Button>
        <Field label="Name of the new PDF" value={name} onChange={(e) => setName(e.target.value)} />
        <p className="pdf-row">In {where} <Button kind="ghost" onClick={() => setChoosingFolder(true)}>Change…</Button></p>
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={files.length < 2 || !name.trim()}>Merge</Button>
        </div>
      </form>
      {picking && <PickFiles title="PDFs to merge" action="Add" multiple accept={isPdfItem} onClose={() => setPicking(false)}
        onPick={(l) => { setFiles([...files, ...l.filter((x) => !files.some((f) => f.id === x.id))]); setPicking(false) }} />}
      {choosingFolder && <PickFolder title="Save in" action="Save here" start={where} onClose={() => setChoosingFolder(false)} onPick={(f) => { setFolder(f); setChoosingFolder(false) }} />}
    </Dialog>
  )
}

/** Turn a document, spreadsheet or presentation into a PDF next to it. */
export function ConvertDialog({ onDone, onClose }: { onDone: (id: number) => void; onClose: () => void }) {
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState('')
  if (busy || error) {
    return (
      <Dialog open title="Convert to PDF" onClose={onClose}>
        {busy && <p>Converting {busy}…</p>}
        <ErrorText error={error} />
        {!!error && <div className="actions"><Button onClick={onClose}>Close</Button></div>}
      </Dialog>
    )
  }
  return <PickFiles title="Convert to PDF" action="Convert" accept={(it) => convertible.test(it.name)} onClose={onClose} onPick={async ([it]) => {
    setBusy(it.name)
    try { onDone((await pdfApi.convert(it.id)).id) } catch (e) { setError(e); setBusy('') }
  }} />
}
