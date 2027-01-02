// The Stickers tab's packs from Telegram (internal/talk stickersets.go;
// docs/talk-stickers.md): the person's recent stickers, then their packs
// one after another, with a row on top to jump to one. A tap sends the
// sticker as a reference to the server's picture of it; nothing is sealed
// or uploaded. The last button of the row opens the packs themselves:
// add one by its Telegram link or name (when the server can bring packs
// in), put them in order, take one out. A pack an admin added for
// everyone is hidden rather than taken out, and listed to show again.
//
// Its own chunk, fetched when the Stickers tab is first shown. The picker
// shows each sticker's small still (a few KB), fetched as it comes into
// sight; an animated one moves while the mouse is on it.
import { useEffect, useRef, useState, type PointerEvent } from 'react'
import { api, type Schemas } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { Button, ErrorText, Field, IconButton, useAction } from '../../../ui/ui'
import { me } from '../store'
import { inSight } from './Rich'
import type { Rich } from './types'

type Sets = Schemas['TalkStickerSets']
type Pack = Schemas['TalkStickerSet']
type Sticker = Schemas['TalkSetSticker']

// A sticker's picture: its small still for the picker, or the one a chat
// shows.
const src = (id: number, still = true) => `/api/v1/talk/sticker-sets/stickers/${id}${still ? '/thumb' : ''}`

// Recent picks live in this browser only, per person (as the emoji
// picker's; refused storage means none).
type Recent = Sticker & { set: number }
const RECENT_MAX = 20
const recentKey = () => `hearth-talk-stickers:${me()}`
function readRecent(): Recent[] {
  try {
    const v = JSON.parse(localStorage.getItem(recentKey()) || '[]')
    return Array.isArray(v) ? v.filter((x) => x && typeof x.id === 'number' && typeof x.set === 'number').slice(0, RECENT_MAX) : []
  } catch {
    return []
  }
}
function writeRecent(list: Recent[]) {
  try {
    localStorage.setItem(recentKey(), JSON.stringify(list.slice(0, RECENT_MAX)))
  } catch {
    // Storage refused: nothing remembered.
  }
}

// The same emoji with and without its variation mark is one emoji.
const bare = (e: string) => e.replace(/\ufe0f/g, '')

// named gives the emoji whose names hold the words typed ("heart"), from
// the emoji picker's list (its chunk, fetched by the first search typed
// in letters), so a search need not be typed in emoji.
const named = async (words: string) => new Set((await import('../../../ui/emoji/Picker')).emojiNamed(words).map(bare))

// Tile is one sticker to tap. Its still is fetched once the tile has come
// into sight (insight.ts), so opening a pack of 120 fetches the first
// rows, not the pack.
function Tile({ s, busy, onPick, onGone }: { s: Sticker; busy: boolean; onPick: () => void; onGone?: () => void }) {
  const ref = useRef<HTMLButtonElement>(null)
  const [seen, setSeen] = useState(false)
  useEffect(() => (seen || !ref.current ? undefined : inSight(ref.current, (on) => on && setSeen(true))), [seen])
  // The mouse on an animated sticker plays it; away, its still is back.
  const play = (on: boolean) => (e: PointerEvent<HTMLButtonElement>) => {
    const img = e.currentTarget.firstChild as HTMLImageElement | null
    if (img && s.animated && e.pointerType === 'mouse') img.src = src(s.id, !on)
  }
  return (
    <button ref={ref} type="button" disabled={busy} aria-label={s.emoji || 'Sticker'} onClick={onPick} onPointerEnter={play(true)} onPointerLeave={play(false)}>
      {seen && <img src={src(s.id)} alt="" decoding="async" onError={onGone} />}
    </button>
  )
}

const title = (p: Pack) => p.title || p.name

// What a pack is doing, in a few words.
const stateOf = (p: Pack) =>
  p.state === 'failed' ? p.error || 'Not added' : p.state === 'fetching' ? (p.total ? `Importing ${p.stickers.length} of ${p.total}` : 'Importing') : p.stickers.length === 1 ? '1 sticker' : `${p.stickers.length} stickers`

export default function PackStickers({ q, busy, onPick }: { q: string; busy: boolean; onPick: (rich: Rich) => void }) {
  const [sets, setSets] = useState<Sets | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [managing, setManaging] = useState(false)
  const [recent, setRecent] = useState(readRecent)
  const [link, setLink] = useState('')
  const [found, setFound] = useState<Set<string> | null>(null)
  const load = () => api<Sets>('GET', '/talk/sticker-sets').then(setSets, setError)
  useEffect(() => {
    void load()
  }, [])
  // A pack being brought in fills as its stickers are converted.
  const fetching = !!sets?.sets.some((p) => p.state === 'fetching')
  useEffect(() => {
    if (!fetching) return
    const t = setInterval(() => void load(), 1500)
    return () => clearInterval(t)
  }, [fetching])
  const words = q.trim().toLowerCase()
  useEffect(() => {
    let live = true
    setFound(null)
    if (/[a-z]/.test(words)) void named(words).then((f) => live && setFound(f))
    return () => {
      live = false
    }
  }, [words])

  const add = useAction(async (what: string) => {
    await api('POST', '/talk/sticker-sets', { link: what })
    setLink('')
    setManaging(false)
    await load()
  })
  const change = useAction(async (work: () => Promise<unknown>) => {
    await work()
    await load()
  })
  if (!sets) return <ErrorText error={error} />
  const packs = sets.sets
  const move = (i: number, by: number) => {
    const ids = packs.map((p) => p.id)
    ;[ids[i], ids[i + by]] = [ids[i + by], ids[i]]
    return change.run(() => api('PUT', '/talk/sticker-sets/order', { sets: ids }))
  }
  const pick = (s: Sticker, set: number) => {
    const next = [{ ...s, set }, ...recent.filter((r) => r.id !== s.id)]
    writeRecent(next)
    onPick({ pic: { id: 0, key: '', mime: 'image/webp', w: s.w, h: s.h, name: s.emoji }, sticker: { id: s.id, set, ...(s.animated ? { animated: true } : {}) } })
  }
  // A recent sticker whose pack an admin removed leaves the list.
  const forget = (id: number) => {
    const next = recent.filter((r) => r.id !== id)
    writeRecent(next)
    setRecent(next)
  }
  const addForm = sets.canImport && (
    <form className="field-row talk-sets-add" onSubmit={(e) => (e.preventDefault(), void add.run(link.trim()))}>
      <Field label="Pack link" placeholder="t.me/addstickers/…" value={link} maxLength={300} onChange={(e) => setLink(e.target.value)} />
      <Button type="submit" busy={add.busy} disabled={!link.trim()}>Add</Button>
    </form>
  )
  const problems = <ErrorText error={add.error ?? change.error ?? error} />

  if (managing) {
    return (
      <div className="stack talk-sets-manage">
        <div><IconButton icon="back" label="Back to stickers" onClick={() => setManaging(false)} /></div>
        {addForm}
        {problems}
        <ul className="talk-sets-list" aria-label="Packs">
          {packs.map((p, i) => (
            <li key={p.id}>
              {p.stickers[0] ? <img src={src(p.stickers[0].id)} alt="" /> : <span className="talk-sets-none" />}
              <span className="talk-file-text"><span className="talk-file-name">{title(p)}</span><span className="talk-file-sub">{stateOf(p)}</span></span>
              {p.state === 'failed' && sets.canImport && <IconButton icon="refresh" label={`Try ${title(p)} again`} disabled={add.busy} onClick={() => void add.run(p.name)} />}
              <IconButton icon="arrowUp" label={`Move ${title(p)} up`} disabled={i === 0 || change.busy} onClick={() => void move(i, -1)} />
              <IconButton icon="arrowDown" label={`Move ${title(p)} down`} disabled={i === packs.length - 1 || change.busy} onClick={() => void move(i, 1)} />
              <IconButton icon={p.everyone ? 'eyeOff' : 'trash'} label={`${p.everyone ? 'Hide' : 'Remove'} ${title(p)}`} disabled={change.busy} onClick={() => void change.run(() => api('DELETE', `/talk/sticker-sets/${p.id}`))} />
            </li>
          ))}
        </ul>
        {sets.hidden.length > 0 && (
          <ul className="talk-sets-list" aria-label="Hidden">
            {sets.hidden.map((p) => (
              <li key={p.id}>
                <span className="talk-sets-none" />
                <span className="talk-file-text"><span className="talk-file-name">{p.title || p.name}</span></span>
                <IconButton icon="eye" label={`Show ${p.title || p.name}`} disabled={add.busy} onClick={() => void add.run(p.name)} />
              </li>
            ))}
          </ul>
        )}
      </div>
    )
  }

  const hit = (s: Sticker) => !words || s.emoji.includes(q.trim()) || !!found?.has(bare(s.emoji))
  const shown = packs.map((p) => ({ p, list: words && title(p).toLowerCase().includes(words) ? p.stickers : p.stickers.filter(hit) }))
  const jump = (id: string) => document.getElementById(id)?.scrollIntoView({ block: 'start' })
  return (
    <>
      {(packs.length > 0 || sets.canImport || sets.hidden.length > 0) && (
        <div className="talk-sets-bar" role="toolbar" aria-label="Packs">
          {recent.length > 0 && <button type="button" aria-label="Recent" title="Recent" onClick={() => jump('talk-set-recent')}><Icon name="clock" /></button>}
          {packs.map((p) => p.stickers[0] && (
            <button key={p.id} type="button" aria-label={title(p)} title={title(p)} onClick={() => jump(`talk-set-${p.id}`)}>
              <img src={src(p.stickers[0].id)} alt="" />
            </button>
          ))}
          <IconButton icon={packs.length ? 'settings' : 'plus'} label="Packs" onClick={() => setManaging(true)} />
        </div>
      )}
      {problems}
      {!packs.length && (addForm || (!recent.length && <p className="talk-sets-state">No stickers</p>))}
      {!words && recent.length > 0 && (
        <section id="talk-set-recent" className="talk-media-pack" aria-label="Recent">
          <h3>Recent</h3>
          <div className="talk-media-grid stickers">
            {recent.map((r) => <Tile key={r.id} s={r} busy={busy} onPick={() => pick(r, r.set)} onGone={() => forget(r.id)} />)}
          </div>
        </section>
      )}
      {shown.map(({ p, list }) => (p.state !== 'ready' && !words) || list.length ? (
        <section key={p.id} id={`talk-set-${p.id}`} className="talk-media-pack" aria-label={title(p)}>
          <h3>{title(p)}</h3>
          {p.state !== 'ready' && <p className="talk-sets-state">{stateOf(p)}</p>}
          <div className="talk-media-grid stickers">
            {list.map((s) => <Tile key={s.id} s={s} busy={busy} onPick={() => pick(s, p.id)} />)}
          </div>
        </section>
      ) : null)}
    </>
  )
}
