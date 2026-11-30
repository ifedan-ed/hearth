// What the text editors Files opens share (the Markdown file's and the
// Typst document's): reading the file and the version it is at, editing a
// draft, saving through Files' ordinary write with If-Match, and the
// three ways out of a conflict. Kept in one place, so both editors save,
// warn and recover the same way.
//
// Saving is Files' ordinary write (a version of the old content kept,
// locks and quota honoured) with If-Match: if the file changed since it
// was opened, nothing is overwritten and the editor offers to keep both,
// replace, or take the other version.
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { ask, Button, ErrorText, toast } from '../../ui/ui'
import { filesApi, urls, type Item } from './fapi'
import { decodeText, encodeText, type FileText } from './markdown/refs'
import { join, parent, uniqueName } from './paths'

// Loaded is the file as last read or saved: its text and the version
// (ETag) a save must still find.
export type Loaded = FileText & { etag: string }

export function useTextFile({ item, items, onOpen, mime, onClose }: { item: Item; items: Item[]; onOpen: (it: Item) => void; mime: string; onClose: () => void }) {
  const [file, setFile] = useState<Loaded | null>(null)
  const [unreadable, setUnreadable] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [editing, setEditing] = useState(false)
  const [draft, setDraftState] = useState('')
  const [changed, setChanged] = useState(false)
  const [saving, setSaving] = useState(false)
  const [conflict, setConflict] = useState(false)
  const dirty = editing && changed
  // The newest text, for saving: an editor that keeps its own text
  // (the Typst editor) tells it here on every key without a render.
  const text = useRef('')
  const fileText = useRef<string | null>(null)
  fileText.current = file?.text ?? null
  // setDraft is for an editor drawn from React state (the Markdown text
  // area); setDraftQuiet for one that keeps its text itself: it renders
  // only when the file goes from unchanged to changed or back.
  const setDraftQuiet = useCallback((t: string) => {
    text.current = t
    setChanged(t !== fileText.current)
  }, [])
  const setDraft = useCallback((t: string) => {
    setDraftQuiet(t)
    setDraftState(t)
  }, [setDraftQuiet])

  // load reads the file and the version it is at.
  const load = useCallback(async (): Promise<Loaded> => {
    const res = await fetch(urls.content(item.path), { credentials: 'same-origin' })
    if (!res.ok) throw new ApiError(res.status, 'error', res.status === 404 ? 'The file is gone' : 'The file could not be read')
    const bytes = new Uint8Array(await res.arrayBuffer())
    const t = decodeText(bytes)
    if (!t) {
      // Not UTF-8: shown as well as it can be, never edited.
      setUnreadable(true)
      return { text: new TextDecoder().decode(bytes), bom: false, crlf: false, etag: '' }
    }
    return { ...t, etag: res.headers.get('ETag') ?? item.etag }
  }, [item.path, item.etag])

  useEffect(() => {
    let live = true
    setFile(null)
    setEditing(false)
    setConflict(false)
    load().then((f) => { if (live) setFile(f) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [load])

  // leave asks before unsaved changes are dropped.
  const leave = useCallback(async (then: () => void) => {
    if (dirty && !(await ask('Your changes are not saved.', 'Discard changes'))) return
    then()
  }, [dirty])

  const save = useCallback(async (opts: { replace?: boolean } = {}) => {
    if (!file) return
    setSaving(true)
    setError(null)
    try {
      // Replacing still names a version: the one there now, so a third
      // change made meanwhile is not lost either.
      const etag = opts.replace ? (await filesApi.stat(item.path)).etag : file.etag
      const t = text.current
      const saved = await filesApi.save(item.path, new Blob([encodeText(t, file) as BlobPart], { type: mime }), etag)
      setFile({ ...file, text: t, etag: saved.etag })
      setChanged(t !== text.current)
      setConflict(false)
    } catch (e) {
      if (e instanceof ApiError && e.status === 412) setConflict(true)
      else setError(e)
    } finally {
      setSaving(false)
    }
  }, [file, item.path, mime])

  // keepBoth saves this text as a new file beside the original and opens
  // it, leaving the other change in place.
  const keepBoth = useCallback(async () => {
    if (!file) return
    setSaving(true)
    setError(null)
    try {
      const name = uniqueName(item.name, items.map((i) => i.name).concat(item.name))
      const copy = await filesApi.create(join(parent(item.path), name), new Blob([encodeText(text.current, file) as BlobPart], { type: mime }))
      toast(`Saved as ${name}`)
      setEditing(false)
      onOpen(copy)
    } catch (e) {
      setError(e)
    } finally {
      setSaving(false)
    }
  }, [file, item, items, mime, onOpen])

  // takeTheirs drops this text for the version now in Files.
  const takeTheirs = useCallback(async () => {
    try {
      const f = await load()
      setFile(f)
      fileText.current = f.text
      setDraft(f.text)
      setConflict(false)
    } catch (e) {
      setError(e)
    }
  }, [load, setDraft])

  const startEditing = useCallback(() => {
    if (!file) return
    setDraft(file.text)
    setEditing(true)
  }, [file, setDraft])

  // Keys: Escape closes (asking first if there are changes), Ctrl/Cmd+S
  // saves while editing.
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !document.querySelector('dialog[open]')) {
        e.preventDefault()
        void leave(onClose)
      } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's' && editing) {
        e.preventDefault()
        if (dirty && !saving) void save()
      }
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [leave, onClose, editing, dirty, saving, save])
  useEffect(() => {
    document.body.style.overflow = 'hidden'
    return () => { document.body.style.overflow = '' }
  }, [])
  // Leaving the page with unsaved changes asks the browser's question.
  useEffect(() => {
    if (!dirty) return
    const k = (e: BeforeUnloadEvent) => e.preventDefault()
    addEventListener('beforeunload', k)
    return () => removeEventListener('beforeunload', k)
  }, [dirty])

  return { file, unreadable, error, setError, editing, setEditing, draft, setDraft, setDraftQuiet, saving, conflict, dirty, leave, save, keepBoth, takeTheirs, startEditing }
}

export type TextFile = ReturnType<typeof useTextFile>

// TextFileAlert is the bar over the editor when a save met a newer
// version, or something failed.
export function TextFileAlert({ f }: { f: TextFile }) {
  if (!f.conflict && f.error === null) return null
  return (
    <div className="md-alert" role="alert">
      {f.conflict ? (
        <>
          <span>The file changed meanwhile</span>
          <span className="md-alert-actions">
            <Button onClick={() => void f.keepBoth()} disabled={f.saving}>Keep both</Button>
            <Button onClick={() => void f.save({ replace: true })} disabled={f.saving}>Replace</Button>
            <Button kind="danger" onClick={() => void f.takeTheirs()} disabled={f.saving}>Discard mine</Button>
          </span>
        </>
      ) : <ErrorText error={f.error} />}
    </div>
  )
}
