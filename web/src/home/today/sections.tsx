// The sections of the "Today" layout: cards, each registered by its
// module (modules/*.ts) and exported by this layout's file of the build
// (home-<layout>.ts).
import { mdiMapMarkerOutline } from '../glyphs'
import type { CSSProperties } from 'react'
import { Link } from '../../lib/router'
import type { SectionProps } from '../../shell/modules'
import { Avatar } from '../../ui/ui'
import { clock, dayName, dueClass, dueDate, eventHref, eventKey, fileHref, FileCover, folderOf, Glyph, Head, None, since, SpaceList, taskHref, touchLine, until, useUnread, WhereLine } from '../parts'

// Calendar: the coming event large, with how long until it starts, then
// the ones after it.
export function Next({ data }: SectionProps) {
  const [next, ...rest] = data.events ?? []
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-next">
      <Head id="hmc-next" title="Next" href="/calendar" link="Calendar" />
      {!next ? <None text="Nothing planned" /> : <>
        <Link href={eventHref(next)} className="hmc-lead" style={{ '--c': next.color || 'var(--accent)' } as CSSProperties}>
          <span className="hmc-until">{until(new Date(next.start), new Date(next.end))}</span>
          <span className="hmc-lead-title">{next.title || '(no title)'}</span>
          <span className="hmc-lead-meta">{next.allDay ? 'All day' : `${clock(new Date(next.start))} – ${clock(new Date(next.end))}`}{next.location && <><Glyph d={mdiMapMarkerOutline} size={16} />{next.location}</>}</span>
        </Link>
        <ul className="hm-list hmc-rest">
          {rest.slice(0, 4).map((e) => (
            <li key={eventKey(e)}><Link href={eventHref(e)} className="hm-event">
              <span className="hm-time hmc-when"><b>{dayName(new Date(e.start))}</b>{e.allDay ? 'All day' : clock(new Date(e.start))}</span>
              <i style={{ background: e.color || 'var(--accent)' }} />
              <span className="hm-two"><span className="hm-name">{e.title || '(no title)'}</span>{e.location && <span className="hm-sub">{e.location}</span>}</span>
            </Link></li>
          ))}
        </ul>
      </>}
    </section>
  )
}

// Tasks: what is to do, the soonest due first.
export function ToDo({ data }: SectionProps) {
  const tasks = data.tasks ?? []
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-todo">
      <Head id="hmc-todo" title="To do" href="/tasks" link="Tasks" />
      {!tasks.length ? <None text="Nothing due" /> : (
        <ul className="hm-list">
          {tasks.slice(0, 6).map((t) => {
            const due = dueDate(t.due)
            return <li key={`${t.list}:${t.uri}`}><Link href={taskHref(t)} className="hm-task"><i className="hm-tick" /><span className="hm-name">{t.summary || '(no title)'}</span>{due && <span className={`hm-due${dueClass(due)}`}>{dayName(due)}</span>}</Link></li>
          })}
        </ul>
      )}
    </section>
  )
}

// Deck: the cards due soonest, under their board.
export function Cards({ data }: SectionProps) {
  if (!data.cards?.length) return null
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-cards">
      <Head id="hmc-cards" title="Cards" href="/deck/upcoming" link="Deck" />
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

// Mail: unread and starred conversations, by sender.
export function Unread({ boot }: SectionProps) {
  const mail = useUnread(boot, 4)
  if (mail !== null && !mail.length) return null
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-mail">
      <Head id="hmc-mail" title="Unread" href="/mail" link="Mail" />
      {mail === null ? <div className="hmc-wait" aria-busy="true" /> : (
        <ul className="hm-list">
          {mail.map((m) => {
            const who = m.from?.name || m.from?.email || '?'
            return <li key={`${m.account}:${m.emailId}`}><Link href={`/mail?open=${m.account}:${encodeURIComponent(m.emailId)}`} className="hm-line"><Avatar name={who} size={32} /><span className="hm-two"><span className="hm-name">{who}</span><span className="hm-sub">{m.subject || '(no subject)'}</span></span><span className="hm-due">{since(m.receivedAt).replace(' ago', '')}</span></Link></li>
          })}
        </ul>
      )}
    </section>
  )
}

// Notes: the pages changed last, with their first lines.
export function Notes({ data }: SectionProps) {
  if (!data.notes?.length) return null
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-notes">
      <Head id="hmc-notes" title="Notes" href="/notes" link="Notes" />
      <ul className="hmc-notes">
        {data.notes.slice(0, 3).map((p) => <li key={p.id}><Link href={`/notes/p/${p.id}`}><span className="hm-name">{p.title}</span><span className="hmc-snip">{p.snippet || `${p.notebook} › ${p.section}`}</span></Link></li>)}
      </ul>
    </section>
  )
}

// Files: the files one was working on, as pictures.
export function Files({ boot, data }: SectionProps) {
  if (!data.recentFiles?.length) return null
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-files">
      <Head id="hmc-files" title="Pick up where you left off" href="/files/recent" link="Files" />
      <ul className="hmc-covers">
        {data.recentFiles.slice(0, 5).map((it) => (
          <li key={it.id}><Link href={fileHref(it.path)} className="hmc-cover" data-tip={folderOf(it.path)}><FileCover it={it} /><span className="hm-name">{it.name}</span><span className="hm-sub">{touchLine(it, boot.user!.username)}</span><WhereLine path={it.path} /></Link></li>
        ))}
      </ul>
    </section>
  )
}

// Spaces: one's spaces, a tap from Home (none: no card at all).
export function Spaces({ data }: SectionProps) {
  if (!data.spaces?.length) return null
  return (
    <section className="hmc-card" data-surface="card" aria-labelledby="hmc-spaces">
      <Head id="hmc-spaces" title="Your spaces" href="/spaces" link="Spaces" />
      <SpaceList spaces={data.spaces} max={4} />
    </section>
  )
}
