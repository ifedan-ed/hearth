// Files-backed links are resolved for the current person at open time.
// Access to the surrounding note, record or thread grants no Files rights.
import { Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { navigate } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import { Loading, toast } from '../../ui/ui'
import { filesApi, type Item } from './fapi'
import './files.css'

export default function LinkedFile({ target, close }: { target: number | string; close: () => void }) {
  const registry = useRegistry()
  const [item, setItem] = useState<Item | null>(null)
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
        onClose={close} onDetails={(it) => navigate(`/files/id/${it.id}`)} />
    </Suspense>, document.body)
}
