// The smart picker ("/" in the composer, or the + menu's Smart picker;
// docs/plans/talk.md, section 4b): a searchable list of what can be put
// into the chat as a card, then that provider's own search or form. GIFs
// open the media picker; an AI picture is made by the person's image
// model (under the organisation's AI policy) and sealed into the chat on
// the device; a section of an office document comes from the content
// index's headings; files are shared from Files; conversations are the
// person's chats; Notes pages, Deck cards and Spaces' pages come from
// their apps' own search (the registry's providers). Its own chunk.
import { lazy, Suspense, useEffect, useMemo, useState, type RefObject } from 'react'
import { api, csrfToken, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import type { SearchProvider, SearchResult } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { Icon, type IconName } from '../../ui/icons'
import { Button, Dialog, Empty, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { shareIntoChat, shareWithMembers } from './attach'
import { COMMANDS, fill } from './bots/commands'
import { call } from './crypt'
import { drop, make, watch } from './making'
import { usePicture } from './pictureJobs'
import type { Card } from './media/types'
import { send, useTalk, type Room } from './store'
import { RoomAvatar, roomName } from './Talk'
import './picker.css'

const PickFiles = lazy(() => import('../files/pick').then((m) => ({ default: m.PickFiles })))

type Item = Schemas['FileItem']

// A provider in the list: its name, icon and what it opens.
type Provider = { id: string; name: string; icon: IconName; search?: SearchProvider }

// The card kinds of the registry's providers, by provider id.
const cardKinds: Record<string, Card['kind']> = { notes: 'note', deck: 'deck', spaces: 'link', files: 'file' }
const searched = ['notes', 'deck', 'spaces']
const IMAGE: Provider = { id: 'image', name: 'AI image', icon: 'sparkles' }

// start: open at a provider (the chat's picture chip opens AI image).
// commandField: in a Standard chat, the commands are offered too, and
// picking one puts it into the composer to finish (bots/commands.ts).
export default function SmartPicker({ room, thread = 0, onClose, onGifs, start, commandField }: {
  room: Room; thread?: number; onClose: () => void; onGifs?: () => void; start?: 'image'; commandField?: RefObject<HTMLTextAreaElement | null>
}) {
  const registry = useRegistry()
  const boot = currentBoot()
  const [q, setQ] = useState('')
  const [open, setOpen] = useState<Provider | null>(start === 'image' ? IMAGE : null)
  const providers = useMemo((): Provider[] => {
    const found = boot ? registry.search(boot).filter((p) => searched.includes(p.id)) : []
    return [
      ...(commandField ? COMMANDS.map((c): Provider => ({ id: `cmd:${c.id}`, name: c.name, icon: c.id === 'poll' ? 'poll' : 'scheduled' })) : []),
      ...(onGifs ? [{ id: 'gifs', name: 'GIFs and stickers', icon: 'gif' as IconName }] : []),
      ...(boot?.copilot ? [IMAGE] : []),
      { id: 'section', name: 'Link to office document section', icon: 'doc' },
      { id: 'files', name: 'Files', icon: 'files' },
      { id: 'talk', name: 'Talk conversations', icon: 'chat' },
      ...found.map((p): Provider => ({ id: p.id, name: p.name, icon: p.id === 'notes' ? 'notes' : p.id === 'deck' ? 'deck' : 'spaces', search: p })),
    ]
  }, [registry, boot, onGifs, commandField])
  const shown = providers.filter((p) => p.name.toLowerCase().includes(q.trim().toLowerCase()))
  const pick = (p: Provider) => {
    const cmd = COMMANDS.find((c) => p.id === `cmd:${c.id}`)
    if (cmd) {
      onClose()
      if (commandField) fill(commandField.current, cmd.start)
    } else if (p.id === 'gifs') {
      onClose()
      onGifs?.()
    } else setOpen(p)
  }
  const card = async (c: Card) => {
    await send(room.id, '', { card: c }, undefined, thread)
    onClose()
  }
  if (open?.id === 'files') {
    return (
      <Suspense fallback={null}>
        <PickFiles title="Share from Files" action="Share" multiple accept={() => true} onClose={onClose}
          onPick={(items) => void (async () => {
            onClose()
            for (const it of items) await shareIntoChat(room.id, it, thread).catch((e) => toast(e.message))
          })()} />
      </Suspense>
    )
  }
  if (open?.id === 'section') return <SectionPicker onClose={onClose} onPick={card} room={room} />
  return (
    <Dialog open title={open ? open.name : 'Smart picker'} onClose={onClose}>
      {!open ? (
        <div className="stack">
          <div className="search-field">
            <Icon name="search" size={18} />
            <input type="search" autoFocus placeholder="Search" aria-label="Search providers" value={q} onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && shown[0] && pick(shown[0])} />
          </div>
          <ul className="talk-picker-list" aria-label="Providers">
            {shown.map((p) => (
              <li key={p.id}><button type="button" onClick={() => pick(p)}><Icon name={p.icon} size={20} />{p.name}</button></li>
            ))}
          </ul>
        </div>
      ) : open.id === 'image' ? <MakePicture room={room} thread={thread} onDone={onClose} />
        : open.id === 'talk' ? <Conversations onPick={(r) => void card({ kind: 'talk', title: roomName(r), url: `/talk/r/${r.id}` })} />
          : open.search ? <Search provider={open.search} onPick={(r) => void card({ kind: cardKinds[open.id] ?? 'link', title: r.title, sub: r.sub, url: r.href })} />
            : null}
    </Dialog>
  )
}

// Search asks one app's own search provider, as the header's search does.
function Search({ provider, onPick }: { provider: SearchProvider; onPick: (r: SearchResult) => void }) {
  const registry = useRegistry()
  const [q, setQ] = useState('')
  const [found, setFound] = useState<SearchResult[] | null>([])
  useEffect(() => {
    const term = q.trim()
    const boot = currentBoot()
    if (!term || !boot?.user) return setFound([])
    let live = true
    setFound(null)
    const ctx = { user: boot.user, apps: boot.apps.map((a) => a.id), registry }
    const t = setTimeout(() => {
      void Promise.resolve(provider.local ? provider.local(term, ctx) : provider.remote?.(term, ctx, { limit: provider.few ?? 8 }).then((p) => p.items) ?? []).then((r) => live && setFound(r)).catch(() => live && setFound([]))
    }, 250)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [q, provider])
  return (
    <div className="stack">
      <div className="search-field">
        <Icon name="search" size={18} />
        <input type="search" autoFocus placeholder={`Search ${provider.name}`} aria-label={`Search ${provider.name}`} value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      {found === null ? <Loading /> : found.length === 0 ? (q.trim() ? <Empty icon="search" text="Nothing found" /> : null) : (
        <ul className="talk-picker-list" aria-label="Results">
          {found.map((r) => (
            <li key={r.href}><button type="button" onClick={() => onPick(r)}><Icon name={r.icon} size={20} />
              <span className="talk-picker-text"><span>{r.title}</span>{r.sub && <span className="muted">{r.sub}</span>}</span></button></li>
          ))}
        </ul>
      )}
    </div>
  )
}

// Conversations lists the person's chats to link to.
function Conversations({ onPick }: { onPick: (r: Room) => void }) {
  const { rooms } = useTalk()
  const [q, setQ] = useState('')
  const shown = rooms.filter((r) => roomName(r).toLowerCase().includes(q.trim().toLowerCase())).slice(0, 50)
  return (
    <div className="stack">
      <div className="search-field">
        <Icon name="search" size={18} />
        <input type="search" autoFocus placeholder="Search chats" aria-label="Search chats" value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      <ul className="talk-picker-list" aria-label="Conversations">
        {shown.map((r) => <li key={r.id}><button type="button" onClick={() => onPick(r)}><RoomAvatar r={r} size={28} />{roomName(r)}</button></li>)}
      </ul>
    </div>
  )
}

// MakePicture makes a picture from words and seals it into the chat. The
// picture is made by the chat's job (making.ts), not by this form: Minimise
// (or closing the dialog) leaves it being made, the chat's chip opens it
// again, and Cancel stops it.
function MakePicture({ room, thread, onDone }: { room: Room; thread: number; onDone: () => void }) {
  const job = usePicture(room.id)
  const [prompt, setPrompt] = useState(job?.prompt ?? '')
  useEffect(() => watch(room.id), [room.id])
  const busy = job?.state === 'making'
  const made = job?.state === 'made' ? job.made : undefined
  const put = useAction(async () => {
    if (!job || !made) return
    const { id, key } = await call('sealFile', { room: room.id, bytes: made.bytes, csrf: csrfToken() })
    await send(room.id, '', { pic: { id, key, mime: made.mime, w: made.w, h: made.h, name: job.prompt.slice(0, 100) } }, undefined, job.thread)
    drop(room.id)
    onDone()
  })
  return (
    <form className="stack" onSubmit={(e) => (e.preventDefault(), make(room.id, thread, prompt, () => toast('Picture ready')))}>
      <textarea className="talk-picker-prompt" aria-label="Describe the picture" placeholder="Describe the picture" rows={3} maxLength={2000} autoFocus
        value={prompt} onChange={(e) => setPrompt(e.target.value)} readOnly={busy} />
      {made && <img className="talk-picker-made" src={made.url} alt={job!.prompt} width={made.w} height={made.h} />}
      {busy && <div className="talk-picker-making" role="status"><Loading /></div>}
      <ErrorText error={(job?.state === 'failed' ? job.error : null) ?? put.error} />
      <div className="actions">
        {busy ? <>
          <Button type="button" onClick={() => (drop(room.id), onDone())}>Cancel</Button>
          <Button kind="primary" type="button" icon="minimize" onClick={onDone}>Minimise</Button>
        </> : <>
          <Button type="submit" disabled={!prompt.trim()}>{made ? 'Make again' : 'Make'}</Button>
          {made && <Button kind="primary" type="button" busy={put.busy} onClick={() => void put.run()}>Send</Button>}
        </>}
      </div>
    </form>
  )
}

const OFFICE = /\.(docx?|odt|xlsx?|ods|pptx?|odp|pdf|md)$/i

// SectionPicker: a document, then one of its headings (from the content
// index), as a card that opens the document.
function SectionPicker({ room, onClose, onPick }: { room: Room; onClose: () => void; onPick: (c: Card) => Promise<void> }) {
  const [doc, setDoc] = useState<Item | null>(null)
  const [secs, setSecs] = useState<Schemas['IndexSection'][] | null>(null)
  const [state, setState] = useState('')
  useEffect(() => {
    if (!doc) return
    let live = true
    void api<Schemas['TalkSectionsOutputBody']>('GET', `/talk/sections?file=${doc.id}`).then((r) => {
      if (!live) return
      setSecs(r.sections)
      setState(r.state)
    }).catch(() => live && setSecs([]))
    return () => {
      live = false
    }
  }, [doc])
  // The document is shared with the chat's members, as Share from Files
  // does, so the link opens for them.
  const choose = async (c: Card) => {
    try {
      await shareWithMembers(room.id, doc!)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not share the document')
      return
    }
    await onPick(c)
  }
  if (!doc) {
    return (
      <Suspense fallback={null}>
        <PickFiles title="Link to office document section" action="Choose" accept={(it) => OFFICE.test(it.name)} onClose={onClose} onPick={(l) => l[0] && setDoc(l[0])} />
      </Suspense>
    )
  }
  const url = currentBoot()?.office?.enabled && /\.(docx?|odt|xlsx?|ods|pptx?|odp)$/i.test(doc.name) ? `/office/${doc.id}` : `/files/id/${doc.id}`
  return (
    <Dialog open title={doc.name} onClose={onClose}>
      {secs === null ? <Loading /> : secs.length === 0 ? <Empty icon="doc" text={state === 'waiting' ? 'Not read yet' : 'No sections'} /> : (
        <ul className="talk-picker-list" aria-label="Sections">
          {secs.map((s) => (
            <li key={s.n}><button type="button" onClick={() => void choose({ kind: 'document', title: `${doc.name} › ${s.heading}`, sub: s.heading, url, file: doc.id, mime: doc.mime })}>
              <Icon name="toc" size={20} />{s.heading}</button></li>
          ))}
        </ul>
      )}
    </Dialog>
  )
}
