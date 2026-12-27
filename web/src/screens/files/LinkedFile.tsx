// Files-backed links are resolved for the current person at open time.
// Access to the surrounding note, record or thread grants no Files rights.
import { Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { navigate } from '../../lib/router'
import { useTitle } from '../../lib/title'
import { isOfficeFile } from '../../modules/office'
import type { OpenWith, Registry } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { Loading, toast } from '../../ui/ui'
import { can, filesApi, P, type Item } from './fapi'
import { parent, routeOf } from './paths'
import { viewable } from './viewerKinds'
import './files.css'

// readers show a file from its path alone, or ask the server for the
// approved version themselves (Office).
const readers = ['office', 'markdown', 'picture', 'viewer']

// openerFor is what opens a file reached from outside its folder (a link, a
// space's library): the same viewer or editor as Files, or nothing where
// Files has only a download to offer.
export function openerFor(registry: Registry, it: Item): OpenWith | undefined {
  if (it.isDir || it.crypt || it.virus || !can(it, P.read)) return
  // A library's approved version (Item.approved) is there to be read by its
  // path and nothing more: the PDF workspace, the book reader and Typst
  // work on the file itself, which may hold a draft, so the plain viewer
  // shows those.
  const opener = it.approved
    ? registry.modules.flatMap((m) => m.fileActions?.openWith ?? []).filter((o) => readers.includes(o.id) && o.accepts(it)).sort((a, b) => a.order - b.order)[0]
    : registry.openWith(it)
  return opener?.id === 'viewer' && !viewable(it) && !isOfficeFile(it.name) ? undefined : opener
}

export default function LinkedFile({ target, close }: { target: number | string; close: () => void }) {
  const registry = useRegistry()
  const [item, setItem] = useState<Item | null>(null)
  // The host sidebar (for example a Deck card) listens for Escape on
  // window too. Reserve this press before its listener runs, leaving
  // the reader to handle it, including any unsaved changes. A native
  // dialog above the reader still takes its own Escape.
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !document.querySelector('dialog[open]')) e.preventDefault()
    }
    addEventListener('keydown', key, true)
    return () => removeEventListener('keydown', key, true)
  }, [])
  useEffect(() => {
    let active = true
    const request = typeof target === 'number' ? filesApi.byId(target) : filesApi.stat(target)
    request.then((it) => {
      if (!active) return
      if (!openerFor(registry, it)) navigate(`/files/id/${it.id}`)
      else setItem(it)
    }, () => {
      if (!active) return
      toast('This file is unavailable or no longer shared with you')
      close()
    })
    return () => { active = false }
  }, [target, registry, close])
  useTitle(item?.name)
  const Opener = item && openerFor(registry, item)?.component
  return item && Opener && createPortal(
    <Suspense fallback={<Loading />}>
      <Opener item={item} items={[item]} onOpen={setItem}
        onClose={close} onDetails={(it) => {
          close()
          navigate(`${routeOf(parent(it.path))}?details=${it.id}&name=${encodeURIComponent(it.name)}`)
        }} />
    </Suspense>, document.body)
}
