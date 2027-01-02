// The plain text and Markdown editors keep a draft and save with
// If-Match. Only the same file can be reloaded or replaced. Keep both
// saves a draft separately even after the original moved.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { ask, Button, ErrorText, toast } from '../../ui/ui'
import { filesApi, type Item } from './fapi'
import { encodeText } from './markdown/refs'
import { join, parent, TEXT_MAX } from './paths'
import { uniqueName } from './names'
import { fresher } from './ownSaves'
import { savedOwn } from './savedOwn'
import { TextReadAlert, downloadText, textUnavailable, useTextKeys, useTextRead, type TextSource } from './textRead'
import { holdPage } from '../../lib/stale'
import { useBackCloses } from '../../lib/viewport'

const moved = (e: unknown) => e instanceof ApiError && (e.status === 404 || e.code === 'moved_meanwhile')

export function useTextFile({ item, items, onOpen, mime, onClose, maxBytes = TEXT_MAX, editBytes = maxBytes, source }: {
  item: Item; items: Item[]; onOpen: (it: Item) => void; mime: string; onClose: () => void; maxBytes?: number; editBytes?: number; source?: TextSource
}) {
  // The folder's row may still name the version before this tab's own
  // last save (ownSaves.ts): read that save's version instead. Once per
  // opened item, so a save made here does not start a new read.
  const opened = useMemo(() => fresher(item), [item])
  const { file, setFile, error, setError, editing, setEditing, selection, load, reload } = useTextRead(opened, maxBytes, source)
  const [draft, setDraft] = useState('')
  const [saving, setSaving] = useState(false)
  const [conflict, setConflict] = useState<'version' | 'moved' | null>(null)
  const dirty = editing && draft !== file?.text
  // The latest draft can advance during a request to check a revision.
  const text = useRef(draft)
  text.current = draft
  useEffect(() => {
    setSaving(false)
    setConflict(null)
  }, [load, item.etag])

  // leave asks before unsaved changes are dropped.
  const leave = useCallback(async (then: () => void) => {
    if (dirty && !(await ask('Your changes are not saved.', 'Discard changes'))) return
    then()
  }, [dirty])

  const save = useCallback(async (opts: { replace?: boolean } = {}) => {
    const signal = selection.current?.signal
    if (!file?.etag || file.unreadable || !signal || signal.aborted || saving) return
    setSaving(true)
    setError(null)
    try {
      // Replacing still names a version: the one there now, so a third
      // change made meanwhile is not lost either.
      let etag = file.etag
      if (opts.replace) {
        const now = await filesApi.stat(item.path)
        if (signal.aborted) return
        if (now.id !== item.id || now.isDir) throw textUnavailable()
        etag = now.etag
      }
      const t = text.current
      const content = new Blob([encodeText(t, file) as BlobPart], { type: mime })
      const saved = await (source ? source.save(content, etag) : filesApi.save(item.path, content, etag, item.id))
      savedOwn(item.id, [file.etag, etag], saved.etag, saved.size)
      if (signal.aborted) return
      setFile({ ...file, text: t, etag: saved.etag, size: saved.size })
      setConflict(null)
    } catch (e) {
      if (signal.aborted) return
      if (moved(e)) setConflict('moved')
      else if (e instanceof ApiError && e.status === 412) setConflict('version')
      else setError(e)
    } finally {
      if (!signal.aborted) setSaving(false)
    }
  }, [file, item.id, item.path, mime, saving, source])

  // keepBoth saves this text as a new file beside the original and opens
  // it, leaving the other change in place.
  const keepBoth = useCallback(async () => {
    if (!file) return
    setSaving(true)
    setError(null)
    try {
      const taken = items.map((i) => i.name).concat(item.name)
      const content = new Blob([encodeText(text.current, file) as BlobPart], { type: mime })
      // A name taken since the folder was read: the next number.
      for (;;) {
        const name = uniqueName(item.name, taken)
        try {
          const copy = await (source ? source.create(name, content) : filesApi.create(join(parent(item.path), name), content))
          toast(`Saved as ${name}`)
          setEditing(false)
          return onOpen(copy)
        } catch (e) {
          if (!(e instanceof ApiError && e.code === 'exists')) throw e
          taken.push(name)
        }
      }
    } catch (e) {
      setError(e)
    } finally {
      setSaving(false)
    }
  }, [file, item, items, mime, onOpen, source])

  // takeTheirs drops this text for the version now in Files.
  const takeTheirs = useCallback(async () => {
    const signal = selection.current?.signal
    if (!signal || signal.aborted || saving) return
    setSaving(true)
    setError(null)
    try {
      const f = await load(signal)
      if (signal.aborted) return
      if (f.unreadable || f.size > editBytes) setEditing(false)
      setFile(f)
      setDraft(f.text)
      setConflict(null)
    } catch (e) {
      if (signal.aborted) return
      if (file && moved(e)) setConflict('moved')
      else setError(e)
    } finally {
      if (!signal.aborted) setSaving(false)
    }
  }, [load, setDraft, file, saving, editBytes])

  const startEditing = useCallback(() => {
    if (!file) return
    setDraft(file.text)
    setEditing(true)
  }, [file, setDraft])

  const close = useCallback(() => void leave(onClose), [leave, onClose])
  useTextKeys(close, editing, dirty && !saving ? save : undefined)
  // Keep the viewer's history entry while the person decides whether
  // to discard changes, so Back still works after Cancel.
  useBackCloses(true, () => {
    if (!dirty) return onClose()
    close()
    return false
  }, true)
  // Leaving the page with unsaved changes asks the browser's question.
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])

  const downloadFile = file && conflict !== 'moved' ? () => (source ? source.download() : downloadText(item, file.etag)) : undefined
  // While an answer to a conflict is carried out nothing is typed: Keep
  // both opens the copy, and what came after it was taken would be lost.
  const settling = saving && conflict !== null
  // The file as it is on the screen, with a save made here.
  const shown = file ? { ...item, etag: file.etag, size: file.size } : item
  return { file, shown, unreadable: !!file?.unreadable, error, reload, editing, setEditing, draft, setDraft, saving, settling, conflict, dirty, leave, save, keepBoth, takeTheirs, startEditing, download: downloadFile }
}

export type TextFile = ReturnType<typeof useTextFile>

export function TextFileAlert({ f }: { f: TextFile }) {
  if (!f.conflict) return <TextReadAlert error={f.error} reload={f.reload} />
  return (
    <div className="md-alert" role="alert">
      <span>{f.conflict === 'moved' ? 'The file moved or was replaced. You can save your changes as a separate file.' : 'The file changed meanwhile'}</span>
      <span className="md-alert-actions">
        <Button onClick={() => void f.keepBoth()} disabled={f.saving}>Keep both</Button>
        {f.conflict === 'version' && <>
          <Button onClick={() => void f.save({ replace: true })} disabled={f.saving}>Replace</Button>
          <Button kind="danger" onClick={() => void f.takeTheirs()} disabled={f.saving}>Discard mine</Button>
        </>}
      </span>
      <ErrorText error={f.error} />
    </div>
  )
}
