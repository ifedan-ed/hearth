// A library's file opened as Files opens it: the same viewers and editors
// (shell/modules openWith), full page where they have a page of their own
// (Office, the PDF workspace, a book), over the list otherwise. The file is
// asked for by its id, so what one may do with it is the server's answer
// now: read only for readers, for a file someone else checked out and where
// a check-out comes first; the approved version for readers under content
// approval. Closing returns to the library.
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useRegistry } from '../../shell/registry'
import { Loading, toast } from '../../ui/ui'
import { filesApi, type Item } from '../files/fapi'
import { parent } from '../files/paths'
import { openerFor } from '../files/LinkedFile'
import { NotNow, refused, steady } from './steady'
import type { Doc } from './sapi'
import { useTitle } from '../../lib/title'

// strict: the file is under review, so only the revision selected opens.
// onNone: nothing here shows the file; its details do.
// onClose and onDetails name the file shown last (a picture's Next moves
// on) and the version shown or saved.
export default function OpenDoc({ doc, docs, strict, onNone, onClose, onDetails, onChanged }: {
  doc: Doc; docs: Doc[]; strict: boolean
  onNone: () => void; onClose: (id: number) => void; onDetails: (id: number, etag: string) => void; onChanged: () => void
}) {
  const registry = useRegistry()
  const [item, setItem] = useState<Item | null>(null)
  const [error, setError] = useState<unknown>(null)
  const told = useRef({ onNone, onClose, onChanged })
  told.current = { onNone, onClose, onChanged }

  const load = useCallback(async () => {
    const it = await steady(() => filesApi.byId(doc.id))
    if (strict && it.etag !== doc.etag) return told.current.onChanged()
    const opener = openerFor(registry, it)
    if (!opener) return told.current.onNone()
    opener.prepare?.(it, 'open')
    setError(null)
    setItem(it)
  }, [doc.id, doc.etag, strict, registry])
  useEffect(() => {
    load().catch((e) => {
      if (!refused(e)) return setError(e)
      toast('Document unavailable')
      told.current.onClose(doc.id)
    })
  }, [load, doc.id])

  // The files beside it, for a picture's Next and a Markdown file's links.
  // They are drawn from the list at once; what one may do with the next
  // one is asked as it opens (next).
  const beside = useMemo(() => {
    if (!item) return []
    const dir = parent(item.path).replace(/\/$/, '')
    return docs.filter((d) => !d.isDir).map((d): Item => d.id === item.id ? item : {
      ...item, id: d.id, name: d.name, path: dir + '/' + d.name, size: d.size, mtime: d.mtime, mime: d.mime, etag: d.etag ?? '',
      tags: [], favourite: false, comments: 0, virus: undefined, shared: undefined,
    })
  }, [item, docs])
  const next = useCallback((to: Item) => {
    setItem(to)
    filesApi.byId(to.id).then((it) => setItem((now) => now?.id === it.id ? it : now), () => {})
  }, [])

  useTitle(item?.name)
  if (error) return createPortal(<div className="viewer"><NotNow retry={load} /></div>, document.body)
  const Opener = item && openerFor(registry, item)?.component
  if (!Opener) return null
  return createPortal(
    <Suspense fallback={<Loading />}>
      <Opener item={item} items={beside} onOpen={next} onClose={() => onClose(item.id)}
        onDetails={(it) => onDetails(it.id, it.etag)} />
    </Suspense>, document.body)
}
