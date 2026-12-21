// Files-backed links are resolved for the current person at open time.
// Access to the surrounding note, record or thread grants no Files rights.
import { Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { navigate } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import { Loading, toast } from '../../ui/ui'
import { filesApi, type Item } from './fapi'
import { parent, routeOf } from './paths'
import './files.css'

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
      if (it.isDir || !registry.openWith(it)) navigate(`/files/id/${it.id}`)
      else setItem(it)
    }, () => {
      if (!active) return
      toast('This file is unavailable or no longer shared with you')
      close()
    })
    return () => { active = false }
  }, [target, registry, close])
  const Opener = item && registry.openWith(item)?.component
  return item && Opener && createPortal(
    <Suspense fallback={<Loading />}>
      <Opener item={item} items={[item]} from={location.pathname + location.search} onOpen={setItem}
        onClose={close} onDetails={(it) => {
          close()
          navigate(`${routeOf(parent(it.path))}?details=${it.id}&name=${encodeURIComponent(it.name)}`)
        }} />
    </Suspense>, document.body)
}
