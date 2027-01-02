// The calendar's side: a small month to jump around, invitations waiting
// for an answer, and the calendars (yours, shared with you, subscribed),
// each shown or hidden, coloured, renamed, shared, published, exported,
// imported into or deleted.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ApiError, type Boot } from '../../api/client'
import { on } from '../../lib/events'
import { Icon, type IconName } from '../../ui/icons'
import { Copy } from '../../ui/copy'
import { ask, Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { AppNavigation, NavCaption } from '../../ui/layout'
import { capi, isCalendar, palette, textOn, type Collection, type CollectionShare, type ImportResult, type Occ } from './capi'
import { addDays, addMonths, dayStart, formatDay, parseDay, startOfMonth, startOfWeek, time } from './tz'

type Props = {
  boot: Boot
  collections: Collection[] | null
  setCollections: (c: Collection[]) => void
  reload: () => void
  tz: string
  day: string
  range: { first: string; count: number }
  todayDay: string
  weekStart: number
  onDay: (d: string) => void
  open: (o: Occ) => void
}

type Dlg =
  | { kind: 'edit'; c?: Collection }
  | { kind: 'subscribe' }
  | { kind: 'share'; c: Collection }
  | { kind: 'publish'; c: Collection }
  | { kind: 'import'; c?: Collection }

export function Sidebar(p: Props) {
  const [dlg, setDlg] = useState<Dlg | null>(null)
  const [menu, setMenu] = useState<{ c: Collection; x: number; y: number } | null>(null)
  const guest = p.boot.user?.kind === 'guest'
  const cals = (p.collections ?? []).filter(isCalendar)
  const mine = cals.filter((c) => c.owned && c.kind === 'calendar')
  const shared = cals.filter((c) => !c.owned && c.kind === 'calendar')
  const subs = cals.filter((c) => c.kind === 'subscription')

  const toggle = async (c: Collection) => {
    const next = (p.collections ?? []).map((x) => (x.id === c.id ? { ...x, hidden: !x.hidden } : x))
    p.setCollections(next)
    try {
      await capi.updateCollection(c.id, { name: c.name, color: c.color, order: c.order, hidden: !c.hidden })
      p.reload()
    } catch (e) {
      p.setCollections(p.collections ?? [])
      toast(e instanceof ApiError ? e.message : 'Could not change it')
    }
  }
  const remove = async (c: Collection) => {
    const leaving = !c.owned
    try {
      const cancels = leaving ? '' : await capi.cancels(c.id)
      const ok = await ask(leaving ? `Stop seeing “${c.name}”? Its owner keeps it.` : `Delete “${c.name}” and every event in it?${cancels} This cannot be undone.`,
        leaving ? 'Leave' : 'Delete')
      if (!ok) return
      await capi.deleteCollection(c.id)
      p.reload()
      toast(leaving ? 'Left' : 'Deleted')
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not delete it')
    }
  }

  const row = (c: Collection) => (
    <li key={c.id} className="cal-row">
      <label className="cal-check" title={c.hidden ? 'Show' : 'Hide'}>
        <input type="checkbox" checked={!c.hidden} onChange={() => void toggle(c)} aria-label={`Show ${c.name}`} />
        <span className="cal-swatch" style={{ background: c.hidden ? 'transparent' : c.color || '#0082c9', borderColor: c.color || '#0082c9' }} aria-hidden>
          {!c.hidden && <Icon name="check" size={12} />}
        </span>
        <span className="cal-name">{c.name}</span>
      </label>
      {!c.owned && <span className="muted cal-owner" title={`Shared by ${c.owner}`}>{c.owner}</span>}
      {c.refreshError && <IconButton icon="alert" label={`Not refreshed: ${c.refreshError}`} onClick={() => setDlg({ kind: 'edit', c })} />}
      {c.published && <span className="muted" title="Published"><Icon name="share" size={14} /></span>}
      <IconButton icon="more" label={`Actions for ${c.name}`} onClick={(e) => {
        const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
        setMenu({ c, x: r.right, y: r.bottom })
      }} />
    </li>
  )

  return (
    <AppNavigation label="Calendars">
      <MiniMonth {...p} />
      <Invitations tz={p.tz} todayDay={p.todayDay} open={p.open} />
      {p.collections === null ? null : (
        <>
          <section className="cal-group">
            <NavCaption title="Calendars" action={!guest && <IconButton icon="plus" label="New calendar" onClick={() => setDlg({ kind: 'edit' })} />} />
            <ul>{mine.map(row)}</ul>
          </section>
          {shared.length > 0 && <section className="cal-group"><NavCaption title="Shared with you" /><ul>{shared.map(row)}</ul></section>}
          <section className="cal-group">
            <NavCaption title="Subscriptions" action={!guest && <IconButton icon="plus" label="Subscribe to a calendar" onClick={() => setDlg({ kind: 'subscribe' })} />} />
            {subs.length ? <ul>{subs.map(row)}</ul> : <p className="muted cal-none">None</p>}
          </section>
          {!guest && (
            <div className="cal-side-tools">
              <Button kind="ghost" icon="upload" onClick={() => setDlg({ kind: 'import' })}>Import</Button>
            </div>
          )}
        </>
      )}
      {menu && (
        <CalMenu at={menu} close={() => setMenu(null)} items={[
          { label: 'Edit', icon: 'pencil', run: () => setDlg({ kind: 'edit', c: menu.c }) },
          { label: 'Share', icon: 'users', run: () => setDlg({ kind: 'share', c: menu.c }), hidden: !menu.c.owned || guest },
          { label: 'Publish', icon: 'share', run: () => setDlg({ kind: 'publish', c: menu.c }), hidden: !menu.c.owned || guest },
          { label: 'Import', icon: 'upload', run: () => setDlg({ kind: 'import', c: menu.c }), hidden: !menu.c.writable },
          { label: 'Export', icon: 'download', run: () => { location.href = capi.exportURL(menu.c.id) } },
          { label: menu.c.owned ? 'Delete' : 'Leave', icon: 'trash', run: () => void remove(menu.c), danger: true },
        ]} />
      )}
      {dlg?.kind === 'edit' && <EditDialog c={dlg.c} done={(changed) => { setDlg(null); if (changed) p.reload() }} />}
      {dlg?.kind === 'subscribe' && <SubscribeDialog done={(changed) => { setDlg(null); if (changed) p.reload() }} />}
      {dlg?.kind === 'share' && <ShareDialog c={dlg.c} done={() => { setDlg(null); p.reload() }} />}
      {dlg?.kind === 'publish' && <PublishDialog c={dlg.c} done={() => { setDlg(null); p.reload() }} />}
      {dlg?.kind === 'import' && <ImportDialog cals={cals.filter((c) => c.writable)} c={dlg.c} done={(changed) => { setDlg(null); if (changed) p.reload() }} />}
    </AppNavigation>
  )
}

// MiniMonth is a small month for jumping to a day; the days shown in the
// main view are marked.
function MiniMonth({ day, range, todayDay, weekStart, onDay }: Props) {
  const [month, setMonth] = useState(startOfMonth(day))
  useEffect(() => setMonth(startOfMonth(day)), [day])
  const first = startOfWeek(month, weekStart)
  const last = addDays(range.first, range.count - 1)
  return (
    <div className="mini" aria-label="Pick a day">
      <div className="mini-head">
        <IconButton icon="back" label="Previous month" onClick={() => setMonth(addMonths(month, -1))} />
        <span>{formatDay(month, { month: 'long', year: 'numeric' })}</span>
        <IconButton icon="chevron" label="Next month" onClick={() => setMonth(addMonths(month, 1))} />
      </div>
      <div className="mini-grid">
        {Array.from({ length: 7 }, (_, i) => <span key={'h' + i} className="muted">{formatDay(addDays(first, i), { weekday: 'narrow' })}</span>)}
        {Array.from({ length: 42 }, (_, i) => {
          const d = addDays(first, i)
          const inRange = range.count <= 42 && d >= range.first && d <= last && range.count < 31
          return (
            <button key={d} className={`${d.slice(0, 7) !== month.slice(0, 7) ? 'other' : ''}${d === todayDay ? ' today' : ''}${inRange ? ' range' : ''}${d === day ? ' sel' : ''}`}
              onClick={() => onDay(d)} aria-label={formatDay(d, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })}>
              {parseDay(d).d}
            </button>
          )
        })}
      </div>
    </div>
  )
}

// Invitations lists the coming events still waiting for one's answer.
function Invitations({ tz, todayDay, open }: { tz: string; todayDay: string; open: (o: Occ) => void }) {
  const [list, setList] = useState<Occ[]>([])
  useEffect(() => {
    let alive = true
    const load = () => {
      const from = dayStart(todayDay, tz)
      capi.events(from, from + 90 * 86_400_000).then((xs) => {
        if (!alive) return
        // One line per series, the next occurrence.
        const seen = new Set<string>()
        setList(xs.filter((x) => x.myPartStat === 'NEEDS-ACTION' && !seen.has(x.uri) && (seen.add(x.uri), true)).slice(0, 8))
      }).catch(() => {})
    }
    load()
    const off = on('pim.object', load)
    const off2 = on('pim.inbox', load)
    return () => { alive = false; off(); off2() }
  }, [tz, todayDay])
  if (!list.length) return null
  return (
    <section className="cal-group invites" aria-label="Invitations">
      <div className="cal-group-head"><h2>Invitations</h2><span className="badge badge-accent">{list.length}</span></div>
      <ul>
        {list.map((o) => (
          <li key={o.uri}>
            <button className="invite" onClick={() => open(o)}>
              <span className="ev-title">{o.title}</span>
              <span className="muted">{formatDay(o.day ?? isoDay(o.start, tz), { weekday: 'short', day: 'numeric', month: 'short' })}{o.allDay ? '' : ', ' + time(Date.parse(o.start), tz)}</span>
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}

function isoDay(iso: string, tz: string): string {
  const d = new Intl.DateTimeFormat('en-CA', { timeZone: tz, year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(iso))
  return d
}

type Item = { label: string; icon: IconName; run: () => void; danger?: boolean; hidden?: boolean }

// CalMenu is a calendar's menu, kept inside the window.
function CalMenu({ at, items, close }: { at: { x: number; y: number }; items: Item[]; close: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState({ left: at.x, top: at.y })
  useEffect(() => {
    const r = ref.current?.getBoundingClientRect()
    if (r) setPos({ left: Math.max(8, Math.min(at.x - r.width, innerWidth - r.width - 8)), top: Math.max(8, Math.min(at.y + 4, innerHeight - r.height - 8)) })
    ref.current?.querySelector('button')?.focus()
    const k = (e: KeyboardEvent) => e.key === 'Escape' && close()
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [at, close])
  return (
    <>
      <div className="cal-menu-scrim" onClick={close} />
      <div ref={ref} className="cal-menu" role="menu" style={pos}>
        {items.filter((i) => !i.hidden).map((i) => (
          <button key={i.label} role="menuitem" className={i.danger ? 'danger' : ''} onClick={() => { close(); i.run() }}>
            <Icon name={i.icon} size={18} />{i.label}
          </button>
        ))}
      </div>
    </>
  )
}

// Swatches picks a colour.
export function Swatches({ value, onChange }: { value: string; onChange: (c: string) => void }) {
  return (
    <div className="swatches" role="radiogroup" aria-label="Colour">
      {palette.map((c) => (
        <button key={c} type="button" role="radio" aria-checked={value === c} aria-label={c} className="swatch" style={{ background: c, color: textOn(c) }}
          onClick={() => onChange(c)}>{value === c && <Icon name="check" size={14} />}</button>
      ))}
    </div>
  )
}

function EditDialog({ c, done }: { c?: Collection; done: (changed: boolean) => void }) {
  const [name, setName] = useState(c?.name ?? '')
  const [color, setColor] = useState(c?.color || palette[(Date.now() / 1000 | 0) % palette.length])
  const [description, setDescription] = useState(c?.description ?? '')
  const save = useAction(async () => {
    if (c) await capi.updateCollection(c.id, { name, color, description: c.owned ? description : c.description, order: c.order, hidden: c.hidden })
    else await capi.createCollection({ kind: 'calendar', name, color, description })
    done(true)
  })
  const submit = (e: FormEvent) => { e.preventDefault(); void save.run() }
  return (
    <Dialog open title={c ? 'Edit calendar' : 'New calendar'} onClose={() => done(false)}>
      <form className="stack" onSubmit={submit}>
        <Field label="Name" required maxLength={200} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
        <div className="field"><span className="label">Colour</span><Swatches value={color} onChange={setColor} /></div>
        {(!c || c.owned) && <Field label="Description" maxLength={2000} value={description} onChange={(e) => setDescription(e.target.value)} />}
        {c && !c.owned && <p className="muted">Name and colour change only how you see it.</p>}
        {c?.sourceUrl && <p className="muted ed-desc">{c.sourceUrl}</p>}
        {c?.refreshError && <p className="error-text">Not refreshed: {c.refreshError}</p>}
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={() => done(false)}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy}>{c ? 'Save' : 'Create'}</Button>
        </div>
      </form>
    </Dialog>
  )
}

function SubscribeDialog({ done }: { done: (changed: boolean) => void }) {
  const [url, setUrl] = useState('')
  const [name, setName] = useState('')
  const [color, setColor] = useState(palette[7])
  const [refresh, setRefresh] = useState(3600)
  const save = useAction(async () => {
    await capi.createCollection({ kind: 'subscription', name: name || nameFromURL(url), sourceUrl: url.trim(), color, refreshSeconds: refresh })
    toast('Subscribed')
    done(true)
  })
  const submit = (e: FormEvent) => { e.preventDefault(); void save.run() }
  return (
    <Dialog open title="Subscribe to a calendar" onClose={() => done(false)}>
      <form className="stack" onSubmit={submit}>
        <Field label="Web address" type="url" required placeholder="webcal://… or https://…/calendar.ics" value={url}
          onChange={(e) => setUrl(e.target.value)} autoFocus pattern="(webcals?|https?)://.+" />
        <Field label="Name" maxLength={200} placeholder={nameFromURL(url) || 'Holidays'} value={name} onChange={(e) => setName(e.target.value)} />
        <div className="field"><span className="label">Colour</span><Swatches value={color} onChange={setColor} /></div>
        <div className="field">
          <label htmlFor="sub-refresh">Refresh</label>
          <select id="sub-refresh" value={refresh} onChange={(e) => setRefresh(+e.target.value)}>
            <option value={900}>Every 15 minutes</option>
            <option value={3600}>Every hour</option>
            <option value={21600}>Every 6 hours</option>
            <option value={86400}>Once a day</option>
            <option value={604800}>Once a week</option>
          </select>
        </div>
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={() => done(false)}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy}>Subscribe</Button>
        </div>
      </form>
    </Dialog>
  )
}

function nameFromURL(u: string): string {
  try {
    const p = new URL(u.replace(/^webcals?:/, 'https:'))
    const last = decodeURIComponent(p.pathname.split('/').filter(Boolean).pop() ?? '').replace(/\.ics$/i, '')
    return last || p.hostname
  } catch {
    return ''
  }
}

type Recipient = { type: 'user' | 'group' | 'team'; id: number; name: string; sub?: string }

function ShareDialog({ c, done }: { c: Collection; done: () => void }) {
  const [shares, setShares] = useState<CollectionShare[] | null>(null)
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Recipient[]>([])
  const [error, setError] = useState<unknown>(null)
  useEffect(() => { capi.shares(c.id).then(setShares).catch(setError) }, [c.id])
  useEffect(() => {
    const term = q.trim()
    if (!term) { setFound([]); return }
    const t = setTimeout(async () => {
      try {
        const r = await capi.recipients(term)
        setFound([
          ...r.people.map((x) => ({ type: 'user' as const, id: x.id, name: x.name, sub: x.sub })),
          ...r.groups.map((x) => ({ type: 'group' as const, id: x.id, name: x.name, sub: 'Group' })),
          ...r.teams.map((x) => ({ type: 'team' as const, id: x.id, name: x.name, sub: 'Team' })),
        ])
      } catch { setFound([]) }
    }, 150)
    return () => clearTimeout(t)
  }, [q])
  const add = async (r: Recipient) => {
    setError(null)
    // Shared with them already: what they may do stays.
    if (shares?.some((x) => x.type === r.type && x.withId === r.id)) return setQ('')
    try {
      const s = await capi.share(c.id, r.type, r.id, false)
      setShares((xs) => [...(xs ?? []).filter((x) => x.id !== s.id), s])
      setQ('')
    } catch (e) { setError(e) }
  }
  const setWritable = async (s: CollectionShare, writable: boolean) => {
    setShares((xs) => xs?.map((x) => (x.id === s.id ? { ...x, writable } : x)) ?? null)
    try { await capi.share(c.id, s.type, s.withId, writable) } catch (e) {
      setShares((xs) => xs?.map((x) => (x.id === s.id ? s : x)) ?? null)
      setError(e)
    }
  }
  const remove = async (s: CollectionShare) => {
    try {
      await capi.unshare(c.id, s.id)
      setShares((xs) => xs?.filter((x) => x.id !== s.id) ?? null)
    } catch (e) { setError(e) }
  }
  return (
    <Dialog open title={`Share “${c.name}”`} onClose={done} wide>
      <div className="stack">
        <div className="field share-search">
          <label htmlFor="cal-share-q">Share with a person, group or team</label>
          <input id="cal-share-q" type="search" autoComplete="off" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name" autoFocus />
          {found.length > 0 && (
            <ul className="share-found" role="listbox">
              {found.map((r) => (
                <li key={r.type + r.id}><button type="button" onClick={() => void add(r)}>
                  <Icon name={r.type === 'user' ? 'user' : 'users'} size={18} /><span>{r.name}</span>{r.sub && <span className="muted">{r.sub}</span>}
                </button></li>
              ))}
            </ul>
          )}
        </div>
        <ErrorText error={error} />
        {shares && shares.length === 0 && <p className="muted">Not shared yet.</p>}
        {shares && shares.length > 0 && (
          <ul className="share-list">
            {shares.map((s) => (
              <li key={s.id}>
                <Icon name={s.type === 'user' ? 'user' : 'users'} size={18} />
                <span className="share-name">{s.displayName || s.withName}<span className="muted"> {s.type === 'user' ? s.withName : s.type === 'group' ? 'Group' : 'Team'}</span></span>
                <select aria-label={`Access for ${s.displayName || s.withName}`} value={s.writable ? 'w' : 'r'} onChange={(e) => void setWritable(s, e.target.value === 'w')}>
                  <option value="r">Can view</option>
                  <option value="w">Can edit</option>
                </select>
                <IconButton icon="x" label={`Stop sharing with ${s.displayName || s.withName}`} onClick={() => void remove(s)} />
              </li>
            ))}
          </ul>
        )}
        <div className="actions"><Button kind="primary" onClick={done}>Done</Button></div>
      </div>
    </Dialog>
  )
}

function PublishDialog({ c, done }: { c: Collection; done: () => void }) {
  const [links, setLinks] = useState<{ url: string; ics: string } | null>(null)
  const act = useAction(async (on: boolean) => {
    const r = await capi.publish(c.id, on)
    setLinks(on ? r : null)
  })
  useEffect(() => {
    if (c.published) void act.run(true)
    // Once, for a calendar already published.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return (
    <Dialog open title={`Publish “${c.name}”`} onClose={done}>
      <div className="stack">
        <p className="muted">Anyone with the address can see the events, but not change them.</p>
        {links ? (
          <>
            <div className="field"><span className="label">Web page</span><Copy value={links.url} label="Web page address" /></div>
            <div className="field"><span className="label">Subscription (.ics)</span><Copy value={links.ics.replace(/^https?:/, 'webcal:')} label="Subscription address" /></div>
          </>
        ) : null}
        <ErrorText error={act.error} />
        <div className="actions">
          {links ? <Button kind="danger" busy={act.busy} onClick={() => void act.run(false)}>Stop publishing</Button>
            : <Button kind="primary" busy={act.busy} onClick={() => void act.run(true)}>Publish</Button>}
          <Button onClick={done}>Done</Button>
        </div>
      </div>
    </Dialog>
  )
}

function ImportDialog({ cals, c, done }: { cals: Collection[]; c?: Collection; done: (changed: boolean) => void }) {
  const [target, setTarget] = useState(c?.id ?? cals[0]?.id ?? 0)
  const [file, setFile] = useState<File | null>(null)
  const [res, setRes] = useState<ImportResult | null>(null)
  const act = useAction(async () => {
    if (!file) return
    setRes(await capi.importICS(target, file))
  })
  return (
    <Dialog open title="Import events" onClose={() => done(res !== null)}>
      {res ? (
        <div className="stack">
          <p role="status">{res.created} added{res.updated ? `, ${res.updated} updated` : ''}{res.skipped ? `, ${res.skipped} skipped (not events)` : ''}.</p>
          {res.errors.length > 0 && (
            <div className="import-errors">
              <p>{res.errors.length} could not be imported:</p>
              <ul>{res.errors.slice(0, 20).map((e) => <li key={e.uid}><strong>{e.title || e.uid}</strong>: {e.message}</li>)}</ul>
            </div>
          )}
          <div className="actions"><Button kind="primary" onClick={() => done(true)}>Done</Button></div>
        </div>
      ) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run() }}>
          <div className="field">
            <label htmlFor="imp-file">File (.ics)</label>
            <input id="imp-file" type="file" accept=".ics,text/calendar" required onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
          </div>
          <div className="field">
            <label htmlFor="imp-cal">Into</label>
            <select id="imp-cal" value={target} onChange={(e) => setTarget(+e.target.value)}>
              {cals.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
            </select>
          </div>
          <ErrorText error={act.error} />
          <div className="actions">
            <Button type="button" onClick={() => done(false)}>Cancel</Button>
            <Button kind="primary" type="submit" busy={act.busy} disabled={!file || !target}>Import</Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}
