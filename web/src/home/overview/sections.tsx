// The sections of the "Overview" layout: bordered panels with small
// tables, each registered by its module (modules/*.ts) and exported by
// this layout's file of the build (home-<layout>.ts). No pictures and tabular
// numbers: the page is read, not browsed.
import { mdiLink } from '../glyphs'
import type { ReactNode } from 'react'
import { device } from '../../lib/format'
import { Link } from '../../lib/router'
import type { SectionProps } from '../../shell/modules'
import { Avatar } from '../../ui/ui'
import { activityLine, bytes, clock, dayName, daysOff, distinct, dueDate, eventHref, eventKey, fileHref, FileMark, Glyph, kindNames, MenuRow, None, shortDate, since, startOf, StorageBar, taskHref } from '../parts'

// Panel is one section of the overview: a bordered box with its name, an
// optional note (a count that needs attention) and one link.
function Panel({ id, title, href, link, note, children }: { id: string; title: string; href: string; link: string; note?: string; children: ReactNode }) {
  return (
    <section className="hmb-panel" data-surface="card" aria-labelledby={`hmb-${id}`}>
      <header><h2 id={`hmb-${id}`}>{title}</h2>{note && <span className="hmb-note">{note}</span>}<Link href={href} className="hm-more">{link}</Link></header>
      {children}
    </section>
  )
}

// Files: what one's own files take, kind by kind.
export function Storage({ data }: SectionProps) {
  const st = data.storage
  if (!st) return null
  return (
    <Panel id="storage" title="Storage" href="/files" link="Files">
      {st.used === 0 ? <None text="No files yet" /> : <>
        <StorageBar s={st} tall />
        <table className="hmb-table">
          <thead><tr><th>Kind</th><th className="num">Files</th><th className="num">Size</th></tr></thead>
          <tbody>
            {st.kinds.filter((k) => k.files > 0).map((k) => <tr key={k.kind}><td><i className={`hmb-dot hm-seg-${k.kind}`} />{kindNames[k.kind]}</td><td className="num">{k.files.toLocaleString()}</td><td className="num">{bytes(k.bytes)}</td></tr>)}
          </tbody>
        </table>
      </>}
    </Panel>
  )
}

// Files: who did what lately, from the activity feed.
export function Activity({ boot, data }: SectionProps) {
  const feed = distinct(data.activity ?? []).slice(0, 6)
  return (
    <Panel id="activity" title="Recent activity" href="/files/activity" link="All">
      {!feed.length ? <None text="Nothing has happened yet" /> : (
        <ul className="hmb-feed">
          {feed.map((a) => <li key={a.id}><Avatar name={a.actorName || a.actor || '?'} size={28} /><span className="hmb-feed-line">{activityLine(a, boot.user!.username)}</span><time className="hm-sub">{since(a.at)}</time></li>)}
        </ul>
      )}
    </Panel>
  )
}

const Shown = ({ s, href }: { s: { name: string; isDir: boolean }; href: string }) => <Link href={href} className="hmb-item"><FileMark it={s} size={24} /><span className="hm-name">{s.name}</span></Link>

// Files: what one shares, with whom, since when.
export function Sharing({ data }: SectionProps) {
  const list = data.sharing?.newest ?? []
  return (
    <Panel id="sharing" title="Shared by you" href="/files/shared/by-you" link="All">
      {!list.length ? <None text="Nothing is shared" /> : (
        <table className="hmb-table">
          <thead><tr><th>Item</th><th>With</th><th className="num">Since</th></tr></thead>
          <tbody>
            {list.slice(0, 5).map((s) => (
              <tr key={s.id}>
                {/* What is told of a share is where its item is, not the item: the menu asks for it. */}
                {s.path ? <MenuRow as="td" it={{ name: s.name, path: s.path }}><Shown s={s} href={fileHref(s.path)} /></MenuRow> : <td><Shown s={s} href="/files" /></td>}
                <td>{s.type === 'link' ? <span className="hmb-with"><Glyph d={mdiLink} size={16} />Public link</span> : <span className="hmb-with">{s.withName || s.with}</span>}</td>
                <td className="num hm-muted">{shortDate(new Date(s.createdAt))}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  )
}

// Settings: where one is signed in, the last used first.
export function Devices({ data }: SectionProps) {
  return (
    <Panel id="devices" title="Devices" href="/settings/sessions" link="Manage">
      <table className="hmb-table">
        <thead><tr><th>Signed in on</th><th className="num">Last used</th></tr></thead>
        <tbody>
          {(data.devices ?? []).slice(0, 5).map((d) => <tr key={d.id}><td>{device(d.userAgent)}{d.app && ' app'}{d.current && <span className="hmb-badge">This device</span>}</td><td className="num hm-muted">{d.current ? 'Now' : since(d.lastSeen)}</td></tr>)}
        </tbody>
      </table>
    </Panel>
  )
}

// Calendar: the next events.
export function Calendar({ data }: SectionProps) {
  return (
    <Panel id="events" title="Calendar" href="/calendar" link="Calendar">
      {!data.events?.length ? <None text="Nothing planned" /> : (
        <table className="hmb-table">
          <thead><tr><th>Event</th><th className="num wide">When</th></tr></thead>
          <tbody>{data.events.slice(0, 4).map((e) => <tr key={eventKey(e)}><td><Link href={eventHref(e)} className="hmb-item"><i className="hmb-dot" style={{ background: e.color || 'var(--accent)' }} /><span className="hm-name">{e.title || '(no title)'}</span></Link></td><td className="num wide hm-muted">{dayName(startOf(e))}{!e.allDay && `, ${clock(new Date(e.start))}`}</td></tr>)}</tbody>
        </table>
      )}
    </Panel>
  )
}

// Tasks: the open tasks, with how many are overdue said first.
export function Tasks({ data }: SectionProps) {
  const tasks = data.tasks ?? []
  const late = tasks.filter((t) => { const d = dueDate(t.due); return d && daysOff(d) < 0 }).length
  return (
    <Panel id="tasks" title="Tasks" href="/tasks" link="Tasks" note={late ? `${late} overdue` : undefined}>
      {!tasks.length ? <None text="Nothing due" /> : (
        <table className="hmb-table">
          <thead><tr><th>Task</th><th className="num">Due</th></tr></thead>
          <tbody>{tasks.slice(0, 4).map((t) => { const d = dueDate(t.due); return <tr key={`${t.list}:${t.uri}`}><td><Link href={taskHref(t)} className="hmb-item"><span className="hm-name">{t.summary || '(no title)'}</span></Link></td><td className={`num ${d && daysOff(d) < 0 ? 'hmb-late' : 'hm-muted'}`}>{d ? dayName(d) : ''}</td></tr> })}</tbody>
        </table>
      )}
    </Panel>
  )
}

// Teams: the teams one is in.
export function Teams({ data }: SectionProps) {
  if (!data.teams?.length) return null
  return (
    <Panel id="teams" title="Teams" href="/teams" link="All">
      <table className="hmb-table">
        <thead><tr><th>Team</th><th className="num">Members</th></tr></thead>
        <tbody>{data.teams.slice(0, 4).map((t) => <tr key={t.id}><td><Link href={`/teams/${t.id}`} className="hmb-item"><span className="hm-name">{t.name}</span></Link></td><td className="num hm-muted">{t.members}</td></tr>)}</tbody>
      </table>
    </Panel>
  )
}
