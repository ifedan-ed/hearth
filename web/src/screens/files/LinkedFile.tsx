// Files-backed links are resolved for the current person at open time.
// Access to the surrounding note, record or thread grants no Files rights.
import { Suspense, useState } from 'react'
import { createPortal } from 'react-dom'
import { navigate } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import { Loading, toast } from '../../ui/ui'
import { filesApi, type Item } from './fapi'
import './files.css'

export function useLinkedFile() {
  const registry = useRegistry()
  const [item, setItem] = useState<Item | null>(null)
  const open = async (target: number | string) => {
    try {
      const it = await (typeof target === 'number' ? filesApi.byId(target) : filesApi.stat(target))
      if (it.isDir || !registry.openWith(it)) navigate(`/files/id/${it.id}`)
      else setItem(it)
    } catch {
      toast('This file is unavailable or no longer shared with you')
    }
  }
  const Opener = item && registry.openWith(item)?.component
  const viewer = item && Opener && createPortal(
    <Suspense fallback={<Loading />}>
      <Opener item={item} items={[item]} from={location.pathname + location.search} onOpen={setItem}
        onClose={() => setItem(null)} onDetails={(it) => navigate(`/files/id/${it.id}`)} />
    </Suspense>, document.body)
  return { open, viewer }
}
