// The conversation list: one row per conversation, newest first, with a
// date header where the day bucket changes; the search box above it.
// Long folders are drawn a window at a time (rows and headers have fixed
// heights, so positions are sums and nothing jumps), and scrolling near
// the end loads the next page.
//
// Conversations select as every list does (ui/selection): the box in the
// row's left gutter on hover, press and hold on a phone, Ctrl, Shift and
// the keyboard, with a bar of actions on the selection. "All" is every
// conversation loaded so far: a folder's later pages come as the list
// scrolls, and acting on a whole folder of thousands is not a thing the
// list does by itself.
import { NavToggle } from '../../ui/layout'
import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../ui/icons'
import { arraySource, SelectionBar, SelectMark, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { Button, IconButton } from '../../ui/ui'
import { archive, isThreadFlagged, isThreadUnread, markJunk, setFlag, setRead, toggleFlag, toggleRead, trash } from './core/actions'
import { displayName } from './core/address'
import { editDraft } from './core/composer'
import { shortDate } from './core/format'
import { bucketOf } from './core/groups'
import { mailboxLabel, roleLabel } from './core/mailboxes'
import { askPermission, dismissOffer, notifications } from './core/notifications'
import { account, connectedAccounts, emails, refOf, state, threadRefOf } from './core/state'
import { currentRole, selectedScope, hasMore, loadBodies, loadMore, mailboxById, openThread, refreshAll, runSearch, threadEmails } from './core/store'
import type { Email } from './core/types'
import { useMailVersion } from './core/reactive'
import { colourVar } from './core/colours'
import { MailboxSwitch } from './MailboxSheet'

const ROW = 82
const HEADER = 34
const OVERSCAN = 8

type Line = { kind: 'header', text: string, top: number } | { kind: 'row', ref: string, top: number }

function titleOf(): string {
  const view = state.view
  if (!view) return ''
  if (view.kind === 'search') return view.similar ? 'Similar messages' : 'Search'
  if (view.kind === 'unified') return roleLabel(view.role)
  const m = mailboxById(view.account, view.mailboxId)
  return m ? mailboxLabel(m) : ''
}

function subtitleOf(): string {
  const view = state.view
  if (!view) return ''
  if (view.kind === 'search' && view.similar) return view.label || '(no subject)'
  if (state.accounts.length < 2) return ''
  const scope = selectedScope(view)
  return scope === 'all' ? 'All mailboxes' : account(scope)?.username ?? ''
}

function unreadOf(): number {
  const view = state.view
  if (view?.kind === 'mailbox') return mailboxById(view.account, view.mailboxId)?.unreadEmails ?? 0
  if (view?.kind === 'unified' && view.role === 'inbox' && !view.account) return connectedAccounts().reduce((n, a) => n + (a.mailboxes.find((m) => m.role === 'inbox')?.unreadEmails ?? 0), 0)
  return 0
}

export function MessageList() {
  const version = useMailVersion()
  const scroller = useRef<HTMLDivElement>(null)
  const [win, setWin] = useState({ top: 0, height: 900 })
  const [refreshing, setRefreshing] = useState(false)
  const searching = state.view?.kind === 'search'
  const outgoing = ['sent', 'drafts', 'scheduled'].includes(currentRole() ?? '')
  // Rows of several mailboxes carry their mailbox's colour.
  const mixed = connectedAccounts().length > 1 && selectedScope() === 'all'

  // Rows with a header whenever the date bucket changes. Search results
  // keep their rank order, so they have no headers.
  const lines = useMemo(() => {
    const out: Line[] = []
    let last = ''
    let top = 0
    for (const ref of state.list) {
      const e = emails.get(ref)
      if (!e) continue
      const bucket = searching ? '' : bucketOf(e.receivedAt)
      if (bucket && bucket !== last) {
        out.push({ kind: 'header', text: bucket, top })
        top += HEADER
      }
      last = bucket
      out.push({ kind: 'row', ref, top })
      top += ROW
    }
    return { out, height: top }
    // The list and the cache are the store's; their identities change on writes.
  }, [version, searching])

  useLayoutEffect(() => {
    const el = scroller.current
    if (!el) return
    let frame = 0
    const measure = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => setWin({ top: el.scrollTop, height: el.clientHeight }))
    }
    measure()
    el.addEventListener('scroll', measure, { passive: true })
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => {
      el.removeEventListener('scroll', measure)
      ro.disconnect()
      cancelAnimationFrame(frame)
    }
  }, [])

  // Near the end: the next page.
  useEffect(() => {
    if (win.top + win.height > lines.height - 600 && hasMore() && !state.listLoading) void loadMore()
  }, [win, lines.height])

  // A new folder starts at the top; a search refining itself does not jump.
  const viewKey = state.view ? JSON.stringify(state.view.kind === 'search' ? { kind: 'search' } : state.view) : ''
  useEffect(() => {
    scroller.current?.scrollTo({ top: 0 })
  }, [viewKey])

  // Keep the open conversation's row in view when j/k moves past the edge.
  useEffect(() => {
    const el = scroller.current
    const line = lines.out.find((l) => l.kind === 'row' && threadOfRef(l.ref) === state.selectedThread)
    if (!el || !line) return
    if (line.top < el.scrollTop) el.scrollTop = line.top
    else if (line.top + ROW > el.scrollTop + el.clientHeight) el.scrollTop = line.top + ROW - el.clientHeight
  }, [state.selectedThread])

  // The selection's rows: the conversations in the list's order.
  const rows = useMemo(() => lines.out.flatMap((l) => (l.kind === 'row' ? [l.ref] : [])), [lines])
  const rowIndex = useMemo(() => new Map(rows.map((r, i) => [r, i])), [rows])
  const source = useMemo(() => arraySource(rows, (r) => r), [rows])
  const sel = useSelection({
    source, version: rows, reset: viewKey,
    open: (i) => void open(rows[i]),
    reveal: (i) => {
      const el = scroller.current
      const line = lines.out.find((l) => l.kind === 'row' && l.ref === rows[i])
      if (!el || !line) return
      if (line.top < el.scrollTop) el.scrollTop = line.top
      else if (line.top + ROW > el.scrollTop + el.clientHeight) el.scrollTop = line.top + ROW - el.clientHeight
    },
  })
  const foot = useBarAtFoot()
  const threads = () => [...new Set(sel.selected().map((r) => threadOfRef(r)).filter((t): t is string => !!t))]
  const anyUnread = [...sel.keys].some((r) => { const t = threadOfRef(r); return !!t && isThreadUnread(t) })
  const allFlagged = sel.size > 0 && [...sel.keys].every((r) => { const t = threadOfRef(r); return !!t && isThreadFlagged(t) })
  const canArchive = !['archive', 'trash', 'junk'].includes(currentRole() ?? '')
  const actions: BarAction[] = [
    { label: anyUnread ? 'Mark as read' : 'Mark as unread', icon: anyUnread ? 'mailOpen' : 'mail', run: () => { setRead(threads(), anyUnread); sel.clear() } },
    { label: allFlagged ? 'Remove star' : 'Star', icon: 'star', run: () => { setFlag(threads(), !allFlagged); sel.clear() } },
    { label: 'Archive', icon: 'archive', hidden: !canArchive, run: () => { void archive(...threads()); sel.clear() } },
    { label: 'Delete', icon: 'trash', danger: true, run: () => { trash(...threads()); sel.clear() } },
    { label: 'Junk', icon: 'junk', hidden: currentRole() === 'junk', run: () => { markJunk(...threads()); sel.clear() } },
  ]

  const { toggle, extendTo } = sel
  const pick = useMemo(() => (i: number, shift: boolean) => (shift ? extendTo(i) : toggle(i)), [toggle, extendTo])

  const visible = lines.out.filter((l) => l.top + ROW >= win.top - OVERSCAN * ROW && l.top <= win.top + win.height + OVERSCAN * ROW)
  const unread = unreadOf()
  const subtitle = subtitleOf()

  const open = async (ref: string) => {
    const e = emails.get(ref)
    if (!e) return
    if (currentRole() === 'drafts') {
      // A draft opens in the composer, with its body loaded first.
      await loadBodies([ref]).catch(() => undefined)
      await editDraft(emails.get(ref) ?? e)
      return
    }
    void openThread(threadRefOf(e))
  }

  return (
    <section className="mail-list" aria-label="Messages">
      <header className="mail-list-head">
        {sel.selecting && !foot ? <SelectionBar sel={sel} actions={actions} label="Selection" /> : (
        <div className="mail-list-titlebar">
          <NavToggle />
          <div className="mail-list-titles">
            <h1><span className="mail-list-name">{titleOf()}</span>{unread > 0 && <span className="mail-list-unread">{unread}</span>}</h1>
            {subtitle && <div className="mail-list-sub muted">{subtitle}</div>}
          </div>
          {state.view?.kind === 'search' && state.view.similar && <IconButton icon="x" label="Close" onClick={() => void runSearch('')} />}
          <button className={`icon-btn${refreshing ? ' spinning' : ''}`} type="button" aria-label="Refresh" title="Refresh" onClick={async () => {
            setRefreshing(true)
            try { await refreshAll() } finally { setRefreshing(false) }
          }}><Icon name="refresh" size={18} /></button>
          {rows.length > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
          {state.accounts.length > 0 && <MailboxSwitch />}
        </div>
        )}
        {(!sel.selecting || foot) && <SelectionBar sel={sel} actions={actions} label="Selection" />}
        <SearchBox />
      </header>
      {notifications.offer && (
        <div className="mail-offer" role="region" aria-label="Notifications">
          <Icon name="bell" size={17} />
          <span>Desktop notifications</span>
          <Button kind="primary" onClick={() => void askPermission()}>Turn on</Button>
          <IconButton icon="x" label="Not now" onClick={dismissOffer} />
        </div>
      )}
      <div className="mail-list-scroll" role="listbox" aria-label="Conversations" {...sel.listProps}
        ref={(el) => { scroller.current = el; sel.listProps.ref(el) }}>
        {searching && state.search.meaningError && <div className="mail-notice" role="status"><Icon name="sparkles" size={15} />{state.search.meaningError}</div>}
        {state.listError && <div className="mail-notice error" role="alert"><Icon name="alert" size={15} />{state.listError}</div>}
        <div className="mail-rows" style={{ height: lines.height }}>
          {visible.map((l) => l.kind === 'header'
            ? <div key={'h' + l.text} className="mail-group" style={{ top: l.top }}>{l.text}</div>
            : <Row key={l.ref} email={emails.get(l.ref)!} info={rowInfo(l.ref)} top={l.top} showFolder={searching} showAccount={mixed} outgoing={outgoing}
              current={threadOfRef(l.ref) === state.selectedThread} fresh={state.fresh.has(l.ref)}
              byMeaning={state.search.meaning.has(l.ref)} onOpen={open}
              index={rowIndex.get(l.ref) ?? -1} checked={sel.keys.has(l.ref)} focused={sel.focus === rowIndex.get(l.ref)} onPick={pick} />)}
        </div>
        {state.listLoading && <div className="mail-more"><span className="mail-spinner" /></div>}
        {!state.listLoading && state.list.length === 0 && !state.listError && (
          <div className="mail-empty"><Icon name={searching ? 'search' : 'inbox'} size={30} /><p>{searching ? 'Nothing found' : 'No messages'}</p></div>
        )}
      </div>
    </section>
  )
}

function threadOfRef(ref: string): string | null {
  const e = emails.get(ref)
  return e ? threadRefOf(e) : null
}

/** The mail search: words (and meaning, when on) in the account in view, or every account. */
function SearchBox() {
  const [q, setQ] = useState(state.view?.kind === 'search' ? state.view.query : '')
  useEffect(() => {
    if (state.view?.kind !== 'search') setQ('')
  }, [state.view?.kind])
  return (
    <form className="mail-search" role="search" onSubmit={(e) => { e.preventDefault(); void runSearch(q) }}>
      <Icon name="search" size={17} />
      <input type="search" placeholder="Search mail" aria-label="Search mail" value={q} onChange={(e) => {
        setQ(e.target.value)
        if (!e.target.value) void runSearch('')
      }} />
    </form>
  )
}

/**
 * What a row shows of its whole conversation, worked out by the list so
 * the memoised row re-renders exactly when one of these changes.
 */
type RowInfo = { count: number, unread: boolean, flagged: boolean, attachment: boolean, noReply: boolean, senders: string }

function rowInfo(ref: string): RowInfo {
  const all = threadEmails(threadOfRef(ref) ?? '')
  // A reply being written (a draft in the thread) is not part of the row.
  const members = all.some((m) => !m.keywords.$draft) ? all.filter((m) => !m.keywords.$draft) : all
  return {
    count: members.length,
    unread: members.some((m) => !m.keywords.$seen),
    flagged: members.some((m) => m.keywords.$flagged),
    attachment: members.some((m) => m.hasAttachment),
    noReply: members.some((m) => m.keywords.$remind),
    senders: [...new Set(members.map((m) => displayName(m.from?.[0])).filter(Boolean))].slice(0, 3).join(', '),
  }
}

type RowProps = {
  email: Email, info: RowInfo, top: number, showFolder: boolean, showAccount: boolean, outgoing: boolean,
  // current: the open conversation; checked: in the selection.
  current: boolean, fresh: boolean, byMeaning: boolean, onOpen: (ref: string) => void
  index: number, checked: boolean, focused: boolean, onPick: (i: number, shift: boolean) => void
}

const sameInfo = (a: RowInfo, b: RowInfo) => a.count === b.count && a.unread === b.unread && a.flagged === b.flagged &&
  a.attachment === b.attachment && a.noReply === b.noReply && a.senders === b.senders

/** One conversation row; memoised on its email object (replaced, never mutated, on change). */
const Row = memo(function Row({ email: e, info, top, showFolder, showAccount, outgoing, current, fresh, byMeaning, onOpen, index, checked, focused, onPick }: RowProps) {
  const thread = threadRefOf(e)
  const { unread, flagged, attachment, noReply, count } = info
  const answered = !!e.keywords.$answered
  const a = account(e.acct)
  const who = outgoing ? (e.to ?? []).map((x) => displayName(x)).join(', ') || '(no recipient)' : info.senders || '(unknown)'

  const folders = showFolder ? Object.keys(e.mailboxIds).map((id) => mailboxById(e.acct, id)).filter((m) => m && m.role !== 'inbox').map((m) => mailboxLabel(m!)) : []
  const canArchive = !['archive', 'trash', 'junk'].includes(currentRole() ?? '')
  return (
    <div className={`mail-row${unread ? ' unread' : ''}${current ? ' selected' : ''}${fresh ? ' fresh' : ''}`} style={{ top }} role="option"
      data-sel-index={index} tabIndex={focused ? 0 : -1} aria-selected={checked} aria-current={current || undefined} onClick={() => onOpen(refOf(e))}>
      {showAccount && a && <span className="mail-row-bar" style={{ background: colourVar(a.colour) }} title={a.username} aria-hidden />}
      <span className="mail-row-lead sel-slot">
        <span className="mail-row-dot" aria-hidden />
        <SelectMark on={checked} tab={focused} label={e.subject || '(no subject)'} onPick={(shift) => onPick(index, shift)} />
      </span>
      <div className="mail-row-top">
        {showAccount && a && <span className="sr-only">{a.username}: </span>}
        <span className="mail-row-who">{who}</span>
        {count > 1 && <span className="mail-row-count">{count}</span>}
        <span className="mail-row-meta">
          {byMeaning && <Icon name="sparkles" size={14} label="Found by meaning" />}
          {attachment && <Icon name="paperclip" size={14} label="Has attachments" />}
          {flagged && <span className="mail-star"><Icon name="star" size={14} filled label="Starred" /></span>}
          <time dateTime={e.receivedAt}>{shortDate(e.receivedAt)}</time>
        </span>
        <span className="mail-row-actions" onClick={(ev) => ev.stopPropagation()}>
          <IconButton icon={unread ? 'mailOpen' : 'mail'} tabIndex={-1} label={unread ? 'Mark as read' : 'Mark as unread'} onClick={() => toggleRead(thread)} />
          <IconButton icon="star" tabIndex={-1} label="Star" onClick={() => toggleFlag(thread)} />
          {canArchive && <IconButton icon="archive" tabIndex={-1} label="Archive" onClick={() => void archive(thread)} />}
          <IconButton icon="trash" tabIndex={-1} label="Delete" onClick={() => trash(thread)} />
        </span>
      </div>
      <div className="mail-row-subject">
        {answered && !outgoing && <Icon name="reply" size={13} label="Replied" />}
        {noReply && <span className="mail-tag">No reply yet</span>}
        <span>{e.subject || '(no subject)'}</span>
      </div>
      <div className="mail-row-preview">{folders.map((f) => <span key={f} className="mail-tag">{f}</span>)}{e.preview}</div>
    </div>
  )
}, (p, n) => p.email === n.email && sameInfo(p.info, n.info) && p.top === n.top && p.showFolder === n.showFolder && p.showAccount === n.showAccount &&
  p.outgoing === n.outgoing && p.current === n.current && p.fresh === n.fresh && p.byMeaning === n.byMeaning &&
  p.index === n.index && p.checked === n.checked && p.focused === n.focused && p.onPick === n.onPick)
