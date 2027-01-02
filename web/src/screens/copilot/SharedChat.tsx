import { useLayoutEffect } from 'react'
import type { Boot } from '../../api/client'
import { NoAccess } from '../../shell/noaccess'
import { AppFrame } from '../../ui/layout'
import { useOpened } from './Copilot'
import { useChatStore, useStore } from './store'
import { ThreadView } from './Thread'

/** Shared is a chat shared by link: read only, with whose it is. */
export default function Shared({ token, boot }: { token: string; boot: Boot }) {
  const store = useChatStore()
  useLayoutEffect(() => { void store.openShared(token) }, [store, token])
  const [info, failed] = useOpened(store, boot, 'Shared chat')
  const owner = useStore(store, (s) => s.thread.owner)
  return (
    <AppFrame className="cp-frame">
      <div className="cp-main cp-main-read">
        <div className="cp-head">
          <h1>{info?.title ?? 'Shared chat'}</h1>
          {owner && <span className="muted cp-owner">{owner}</span>}
        </div>
        {failed ? <NoAccess what="copilotChat" error={store.why} /> : <ThreadView store={store} readOnly />}
      </div>
    </AppFrame>
  )
}
