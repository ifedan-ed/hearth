// The sections of the "Files first" layout, each registered by its module
// (web/src/modules/*.ts, `sections`) and exported by this layout's file
// of the build (home-<layout>.ts). A section with nothing to show draws nothing,
// except the two a new account should meet (the agenda and tasks).
import { mdiStar } from '../glyphs'
import { useEffect, useState } from 'react'
import { api } from '../../api/client'
import { Link } from '../../lib/router'
import type { SectionProps } from '../../shell/modules'
import { Avatar } from '../../ui/ui'
import { byDay, bytes, clock, dayName, dueClass, dueDate, eventHref, eventKey, fileHref, FileMark, Glyph, Head, kindNames, MenuRow, None, since, StorageBar, storageText, taskHref,
  TagLine, touchLine, useFiles, useUnread, whereOf, folderOf, WhereLine, type RecentFile } from '../parts'

// The kinds are asked of the server: among the ten files changed last there
// were often none of them.
const FILTERS = [['', 'All'], ['document', 'Documents'], ['pdf', 'PDFs'], ['picture', 'Pictures'], ['shared', 'Shared']]

// Files: the files changed last, each with who did what and where it is
// (its own column on a computer; on a phone the second line says where,
// then what happened); chips narrow the list by kind. No tick boxes: a
// row opens its file.
export function Recent({ boot, data }: SectionProps) {
  const [filter, setFilter] = useState('')
  const fix = useFiles()
  const all = fix(data.recentFiles ?? [])
  // null: they could not be read.
  const [kind, setKind] = useState<RecentFile[] | null>()
  const asked = filter && filter !== 'shared' ? filter : ''
  useEffect(() => {
    let now = true
    if (asked) api<{ files: RecentFile[] }>('GET', `/home/recent?kind=${asked}`).then((r) => now && setKind(r.files), () => now && setKind(null))
    return () => { now = false }
  }, [asked, data.recentFiles])
  if (!all.length) return null
  const me = boot.user!.username
  // What stood here stays until the answer comes.
  const rows = asked ? kind === undefined ? all : fix(kind ?? []) : filter ? all.filter((it) => !!it.foreign || !!it.mountKind) : all
  return (
    <section className="hm-sec" aria-labelledby="hma-recent">
      <Head id="hma-recent" title="Recent" href="/files/recent" link="All">
        <div className="hm-chips" role="group" aria-label="Kind">
          {FILTERS.map(([id, label]) => <button key={id} type="button" className="hm-chip" aria-pressed={filter === id} onClick={() => setFilter(id)}>{label}</button>)}
        </div>
      </Head>
      {rows.length === 0 ? <None text={asked && kind === null ? 'Could not load these just now' : 'Nothing of this kind lately'} /> : (
        <ul className="hma-rows">
          {rows.map((it) => (
            <MenuRow key={it.id} it={it}><Link href={fileHref(it.path)} className="hma-row">
              <FileMark it={it} />
              <span className="hm-two">
                <span className="hm-named"><span className="hm-name">{it.name}</span>{it.favourite && <Glyph d={mdiStar} size={14} className="hm-fav" />}<TagLine it={it} /></span>
                <span className="hm-sub hma-where">{whereOf(it, me)}</span>
                <span className="hm-sub hma-touch-m">{whereOf(it, me)} · {touchLine(it, me)}</span>
              </span>
              <span className="hm-sub hma-touch">{touchLine(it, me)}</span>
              <span className="hm-sub hma-size">{bytes(it.size)}</span>
            </Link></MenuRow>
          ))}
        </ul>
      )}
    </section>
  )
}

// Files: what others share with one, the last changed first. Straight from
// the answer, not through useFiles: something left is still shared with
// one, and its tile then opens Shared, where it can be added again.
export function Shared({ data }: SectionProps) {
  if (!data.shared?.length) return null
  return (
    <section className="hm-sec" aria-labelledby="hma-shared">
      <Head id="hma-shared" title="Shared with you" href="/files/shared" link="All" />
      <ul className="hma-tiles two">
        {data.shared.slice(0, 4).map((it) => (
          <MenuRow key={it.id} it={it}><Link href={it.path ? fileHref(it.path) : '/files/shared'} data-surface="card" className="hma-tile" data-tip={folderOf(it.path) || undefined}>
            <FileMark it={it} size={40} />
            <span className="hm-two"><span className="hm-name">{it.name}</span><span className="hm-sub">{it.owner} · {since(it.mtime)}</span><WhereLine path={it.path} /></span>
            <Avatar name={it.owner || '?'} size={24} />
          </Link></MenuRow>
        ))}
      </ul>
    </section>
  )
}

// Files: one's favourites, folders first; where each is shows as its
// tooltip on a computer and as its second line on a touch screen.
export function Favourites({ data }: SectionProps) {
  // One taken out of them in the menu goes at once.
  const favourites = useFiles()(data.favourites ?? []).filter((it) => it.favourite)
  if (!favourites.length) return null
  return (
    <section className="hm-sec" aria-labelledby="hma-fav">
      <Head id="hma-fav" title="Favourites" href="/files/favourites" link="All" />
      <ul className="hma-tiles">
        {favourites.slice(0, 8).map((it) => (
          <MenuRow key={it.id} it={it}><Link href={fileHref(it.path)} data-surface="card" className="hma-tile small" data-tip={folderOf(it.path)}>
            <FileMark it={it} size={32} />
            <span className="hm-two"><span className="hm-name">{it.name}</span><WhereLine path={it.path} /></span>
          </Link></MenuRow>
        ))}
      </ul>
    </section>
  )
}

// Files: the storage meter, a segment per kind.
export function Storage({ data }: SectionProps) {
  const s = data.storage
  if (!s) return null
  return (
    <section className="hm-sec hma-storage" aria-labelledby="hma-storage">
      <Head id="hma-storage" title="Storage"><span className="hm-sub">{storageText(s)}</span></Head>
      <StorageBar s={s} />
      <ul className="hm-legend">{s.kinds.filter((k) => k.bytes > 0).map((k) => <li key={k.kind}><i className={`hm-seg-${k.kind}`} />{kindNames[k.kind]}</li>)}</ul>
    </section>
  )
}

// Calendar: the next days' events under their day, each with its hours
// and its calendar's colour.
export function Agenda({ data }: SectionProps) {
  const events = data.events ?? []
  return (
    <section className="hm-sec" aria-labelledby="hma-agenda">
      <Head id="hma-agenda" title="Agenda" href="/calendar" link="Calendar" />
      {events.length === 0 ? <None text="Nothing planned" /> : byDay(events.slice(0, 5)).map((g) => (
        <div key={g.day} className="hm-day">
          <h3>{g.day}</h3>
          <ul className="hm-list">
            {g.items.map((e) => (
              <li key={eventKey(e)}><Link href={eventHref(e)} className="hm-event">
                <span className="hm-time">{e.allDay ? 'All day' : clock(new Date(e.start))}</span>
                <i style={{ background: e.color || 'var(--accent)' }} />
                <span className="hm-two"><span className="hm-name">{e.title || '(no title)'}</span>{e.location && <span className="hm-sub">{e.location}</span>}</span>
              </Link></li>
            ))}
          </ul>
        </div>
      ))}
    </section>
  )
}

// Tasks: the open tasks soonest due first, a late one marked.
export function Tasks({ data }: SectionProps) {
  const tasks = data.tasks ?? []
  return (
    <section className="hm-sec" aria-labelledby="hma-tasks">
      <Head id="hma-tasks" title="Tasks" href="/tasks" link="Tasks" />
      {tasks.length === 0 ? <None text="Nothing due" /> : (
        <ul className="hm-list">
          {tasks.slice(0, 5).map((t) => {
            const due = dueDate(t.due)
            return (
              <li key={`${t.list}:${t.uri}`}><Link href={taskHref(t)} className="hm-task">
                <i className="hm-tick" />
                <span className="hm-name">{t.summary || '(no title)'}</span>
                {due && <span className={`hm-due${dueClass(due)}`}>{dayName(due)}</span>}
              </Link></li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

// Deck: the cards due soonest, each with its board's colour.
export function Cards({ data }: SectionProps) {
  if (!data.cards?.length) return null
  return (
    <section className="hm-sec" aria-labelledby="hma-cards">
      <Head id="hma-cards" title="Cards" href="/deck/upcoming" link="Deck" />
      <ul className="hm-list">
        {data.cards.slice(0, 4).map((c) => {
          const due = new Date(c.dueAt)
          return (
            <li key={c.id}><Link href={`/deck/board/${c.boardId}/card/${c.id}`} className="hm-task">
              <i className="hm-tick" style={{ borderColor: '#' + c.boardColor }} />
              <span className="hm-two"><span className="hm-name">{c.title}</span><span className="hm-sub">{c.board}</span></span>
              <span className={`hm-due${dueClass(due)}`}>{dayName(due)}</span>
            </Link></li>
          )
        })}
      </ul>
    </section>
  )
}

// Mail: unread and starred conversations, newest first.
export function Unread({ boot }: SectionProps) {
  const mail = useUnread(boot, 3)
  if (!mail?.length) return null
  return (
    <section className="hm-sec" aria-labelledby="hma-mail">
      <Head id="hma-mail" title="Unread" href="/mail" link="Mail" />
      <ul className="hm-list">
        {mail.map((m) => {
          const who = m.from?.name || m.from?.email || '?'
          return <li key={`${m.account}:${m.emailId}`}><Link href={`/mail?open=${m.account}:${encodeURIComponent(m.emailId)}`} className="hm-line"><Avatar name={who} size={28} /><span className="hm-two"><span className="hm-name">{m.subject || '(no subject)'}</span><span className="hm-sub">{who} · {since(m.receivedAt)}</span></span></Link></li>
        })}
      </ul>
    </section>
  )
}

// Notes: the pages changed last.
export function Notes({ data }: SectionProps) {
  if (!data.notes?.length) return null
  return (
    <section className="hm-sec" aria-labelledby="hma-notes">
      <Head id="hma-notes" title="Notes" href="/notes" link="Notes" />
      <ul className="hm-list">
        {data.notes.slice(0, 3).map((p) => <li key={p.id}><Link href={`/notes/p/${p.id}`} className="hm-line"><span className="hm-two"><span className="hm-name">{p.title}</span><span className="hm-sub">{p.snippet || `${p.notebook} › ${p.section}`}</span></span></Link></li>)}
      </ul>
    </section>
  )
}
