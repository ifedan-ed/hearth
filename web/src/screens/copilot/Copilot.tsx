// The Copilot's own screen: the history in the navigation (a sheet over
// the chat on a phone, as phone chat apps have it), one conversation in
// the content, and the chat's keyboard shortcuts.
//   /copilot               a new chat
//   /copilot/c/<id>        a chat
//   /copilot/shared/<tok>  a chat someone shared (read only)
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { Boot } from '../../api/client'
import { match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useRegistry } from '../../shell/registry'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavToggle } from '../../ui/layout'
import { NoAccess } from '../../shell/noaccess'
import { Button, IconButton, toast } from '../../ui/ui'
import type { ChatInfo } from './capi'
import { Conversation, Welcome } from './Conversation'
import { History } from './History'
import { touchScreen, useChatKeys } from './keys'
import { useChatStore, useStore } from './store'
import { ThreadView } from './Thread'
import { shownRun } from './thread'
import './copilot.css'

// The shortcuts dialog with the chat's list (Shortcuts.tsx), fetched
// when first asked for.
const ShortcutsDialog = lazy(() => import('./Shortcuts'))

export default function Copilot({ boot, path }: { boot: Boot; path: string }) {
  const shared = match('/copilot/shared/:token', path)
  if (shared) return <Shared token={shared.token} boot={boot} />
  const m = match('/copilot/c/:id', path)
  return <Chats boot={boot} id={m ? Number(m.id) : null} />
}

function Chats({ boot, id }: { boot: Boot; id: number | null }) {
  const store = useChatStore()
  const registry = useRegistry()
  const field = useRef<HTMLTextAreaElement>(null)
  const [version, setVersion] = useState(0)
  const [help, setHelp] = useState(false)
  const bump = useCallback(() => setVersion((v) => v + 1), [])
  // A new chat gets its address (and its row) as soon as the server names
  // it; a chat named again later is listed again with its new title.
  useEffect(() => {
    store.onChat = (c: ChatInfo) => {
      navigate(`/copilot/c/${c.id}`, true)
      bump()
    }
    store.onTitled = bump
  }, [store, bump])
  useLayoutEffect(() => { void store.open(id) }, [store, id])
  const info = useStore(store, (s) => s.thread.info)
  const loading = useStore(store, (s) => s.loading)
  const failed = useStore(store, (s) => s.failed)
  const writing = useStore(store, (s) => s.live !== null)
  useUsable(!loading)
  useEffect(() => {
    document.title = `${info?.title ?? 'Copilot'} - ${boot.theming?.name ?? 'Hearth'}`
  }, [info?.title, boot.theming?.name])
  // A finished answer moves its chat to the top of the history.
  const was = useRef(writing)
  useEffect(() => {
    if (was.current && !writing) bump()
    was.current = writing
  }, [writing, bump])

  // /copilot?folder=N: a new chat in that folder (a folder's New chat),
  // which its project's instructions and files reach from the first
  // question.
  const page = useCallback(() => ({ page: registry.describe('/copilot', boot), folder: Number(new URLSearchParams(location.search).get('folder')) || undefined }), [registry, boot])
  // /copilot?ask=...: a question to start from (Home's "Summarise my
  // day"), put in the field for the person to send or change, never sent
  // by itself: a link must not spend a person's model use. The address
  // drops it at once, so a reload starts empty.
  // A new chat's field takes the focus itself where there is a keyboard.
  // Kept small: this chunk is held to its first-use budget
  // (web/size-budget.json, copilotScreenFirstUse).
  // Read once, when the screen opens: Home's link opens it afresh.
  useEffect(() => {
    const ask = new URLSearchParams(location.search).get('ask'), el = field.current
    if (ask && el) {
      el.value = ask
      // The composer keeps its own text: an input event is how it learns.
      el.dispatchEvent(new Event('input', { bubbles: true }))
      navigate('/copilot', true)
    }
  }, [])
  const last = () => store.state.thread.turns.at(-1)
  useChatKeys({
    focus: () => field.current?.focus(),
    stop: () => void store.stop(),
    fresh: () => navigate('/copilot'),
    again: () => {
      const t = last()
      if (t && !store.state.live) void store.again(store.state.thread.turns.length - 1, shownRun(t)?.model)
    },
    copy: () => {
      const text = last()?.items.filter((x) => x.kind === 'answer').map((x) => x.text ?? '').join('\n\n')
      if (text) void navigator.clipboard?.writeText(text).then(() => toast('Copied'), () => {})
    },
    help: () => setHelp(true),
  })

  const nav = (
    <AppNavigation label="Chats" top={<Button kind="primary" icon="plus" className="nav-new" onClick={() => navigate('/copilot')}>New chat</Button>}>
      <History full active={id} version={version} href={(c) => `/copilot/c/${c.id}`}
        onChanged={(c) => store.renamed(c)} onGone={(gone) => { if (gone === id) navigate('/copilot') }} />
    </AppNavigation>
  )
  return (
    <AppFrame navigation={nav} className="cp-frame">
      {failed ? (
        <div className="cp-main">
          <div className="cp-head"><NavToggle /></div>
          <NoAccess what="copilotChat" error={store.why}><Button icon="refresh" onClick={() => void store.open(id)}>Try again</Button></NoAccess>
        </div>
      ) : <Conversation store={store} page={page} field={field} autoFocus={!touchScreen()}
        empty={<Welcome onPick={(t) => void store.send({ text: t, ...page() })} />}>
        <div className="cp-head">
          <NavToggle />
          <h1>{info?.title ?? 'New chat'}</h1>
          {info?.share && <span className="cp-shared-mark" title="Shared by link"><Icon name="share" size={18} /></span>}
          <IconButton icon="keyboard" label="Keyboard shortcuts" className="icon-btn hide-phone" onClick={() => setHelp(true)} />
        </div>
      </Conversation>}
      {help && <Suspense fallback={null}><ShortcutsDialog onClose={() => setHelp(false)} /></Suspense>}
    </AppFrame>
  )
}

/** Shared is a chat shared by link: read only, with whose it is. */
function Shared({ token, boot }: { token: string; boot: Boot }) {
  const store = useChatStore()
  useLayoutEffect(() => { void store.openShared(token) }, [store, token])
  const info = useStore(store, (s) => s.thread.info)
  const owner = useStore(store, (s) => s.thread.owner)
  const failed = useStore(store, (s) => s.failed)
  const loading = useStore(store, (s) => s.loading)
  useUsable(!loading)
  useEffect(() => {
    document.title = `${info?.title ?? 'Shared chat'} - ${boot.theming?.name ?? 'Hearth'}`
  }, [info?.title, boot.theming?.name])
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
