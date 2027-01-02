// A board's details in the right sidebar, as Deck's: Sharing (people,
// groups and teams from Hearth's people picker, each with edit, share
// and manage), Labels (the board's tags and colours), Deleted (stacks and
// cards to restore) and Activity.
import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { ago, when } from '../../lib/format'
import { RecipientSearch, type Recipient } from '../../people/RecipientSearch'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { useRows } from '../../ui/find'
import { PAGE, useSteps } from '../../ui/pager'
import { ask, Avatar, Button, IconButton, toast } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { activityText } from './activity'
import { COLORS, dapi, textOn, type ACL, type Activity, type BoardView, type Label, type Notify, type Trash } from './dapi'
import '../../ui/shared.css'

const tabs = [
  { id: 'sharing', label: 'Sharing', icon: 'share' as const },
  { id: 'labels', label: 'Labels', icon: 'tag' as const },
  { id: 'deleted', label: 'Deleted', icon: 'trash' as const },
  { id: 'activity', label: 'Activity', icon: 'activity' as const },
]

export function BoardPanel({ view, me, onClose, onChanged }: { view: BoardView; me: number; onClose: () => void; onChanged: () => Promise<void> }) {
  const [tab, setTab] = useState('sharing')
  const b = view.board
  return (
    <AppSidebar label="Board details" onClose={onClose} tabs={tabs} tab={tab} onTab={setTab}
      figure={<span className="deck-dot huge" style={{ background: '#' + b.color }} />}
      title={b.title} subtitle={b.perm.owner ? 'Your board' : `Board of ${b.owner.name}`}>
      {tab === 'sharing' && <Sharing view={view} me={me} onChanged={onChanged} />}
      {tab === 'labels' && <Labels view={view} />}
      {tab === 'deleted' && <Deleted view={view} onChanged={onChanged} />}
      {tab === 'activity' && <History view={view} />}
    </AppSidebar>
  )
}

function fail(e: unknown) {
  toast(e instanceof ApiError ? e.message : 'That did not work')
}

function Sharing({ view, me, onChanged }: { view: BoardView; me: number; onChanged: () => Promise<void> }) {
  const b = view.board
  const p = b.perm
  // The entries as shown: a right ticked shows at once, and goes back if
  // the server refuses.
  const [acl, setAcl] = useState(view.acl)
  useEffect(() => setAcl(view.acl), [view.acl])
  const share = async (r: Recipient) => {
    if (r.kind !== 'user' && r.kind !== 'group' && r.kind !== 'team') return false
    try {
      await dapi.share(b.id, { subject: { kind: r.kind, id: r.id! }, edit: false, share: false, manage: false })
      toast('Shared')
      await onChanged()
      return true
    } catch (e) {
      fail(e)
      return false
    }
  }
  const update = async (a: ACL, field: 'edit' | 'share' | 'manage', on: boolean) => {
    setAcl((xs) => xs.map((x) => (x.id === a.id ? { ...x, [field]: on } : x)))
    try {
      await dapi.updateShare(b.id, a.id, { subject: a.subject, edit: a.edit, share: a.share, manage: a.manage, [field]: on })
      await onChanged()
    } catch (e) {
      setAcl(view.acl)
      fail(e)
    }
  }
  return (
    <div className="deck-sharing">
      <Notifications view={view} onChanged={onChanged} />
      {p.share && (
        <RecipientSearch label="Share with" placeholder="Name, group or team" kinds={['user', 'group', 'team']} onPick={share}
          skip={(r) => (r.kind === 'user' && (r.id === b.owner.id || r.id === me)) || view.acl.some((a) => a.subject.kind === r.kind && a.subject.id === r.id)} />
      )}
      <ul className="deck-acl-list" aria-label="Shared with">
        <li className="deck-acl">
          <div className="deck-acl-head">
            <Avatar name={b.owner.name} size={32} />
            <span className="deck-acl-text"><span className="deck-acl-name">{b.owner.name}</span><span className="muted">Owner</span></span>
          </div>
        </li>
        {acl.map((a) => (
          <li key={a.id} className="deck-acl">
            <div className="deck-acl-head">
              <Avatar name={a.subject.name ?? '?'} size={32} />
              <span className="deck-acl-text">
                <span className="deck-acl-name">{a.subject.name}</span>
                <span className="muted">{a.subject.kind === 'user' ? 'Person' : a.subject.kind === 'group' ? 'Group' : 'Team'}</span>
              </span>
              {p.share && <IconButton icon="x" label={`Stop sharing with ${a.subject.name}`} onClick={async () => {
                try { await dapi.unshare(b.id, a.id); await onChanged() } catch (e) { fail(e) }
              }} />}
            </div>
            <div className="deck-acl-perms" role="group" aria-label={`Permissions of ${a.subject.name}`}>
              {(['edit', 'share', 'manage'] as const).map((f) => (
                <label key={f} className="deck-acl-toggle">
                  <input type="checkbox" checked={a[f]} disabled={!p.manage} onChange={(e) => void update(a, f, e.target.checked)} />
                  <span>{f === 'edit' ? 'Can edit' : f === 'share' ? 'Can share' : 'Can manage'}</span>
                </label>
              ))}
            </div>
          </li>
        ))}
      </ul>
      {!p.owner && (
        <Button kind="ghost" icon="logout" onClick={async () => {
          if (!(await ask(`Leave ${b.title}? You will no longer see it.`, 'Leave'))) return
          try { await dapi.leave(b.id); await onChanged() } catch (e) { fail(e) }
        }}>Leave board</Button>
      )}
    </div>
  )
}

// Notifications is what the reader is told about this board: everything
// on it (as watching a board on Trello), only what is theirs (the
// default), or nothing. Each person chooses for themselves.
function Notifications({ view, onChanged }: { view: BoardView; onChanged: () => Promise<void> }) {
  const [notify, setNotify] = useState<Notify>(view.notify)
  useEffect(() => setNotify(view.notify), [view.notify])
  return (
    <div className="field">
      <label htmlFor="deck-notify">Notify me about</label>
      <select id="deck-notify" value={notify} onChange={async (e) => {
        const v = e.target.value as Notify
        const before = notify
        setNotify(v)
        try {
          await dapi.setNotify(view.board.id, v)
          await onChanged()
        } catch (err) {
          setNotify(before)
          fail(err)
        }
      }}>
        <option value="all">Everything on this board</option>
        <option value="mine">Mentions, assignments and my cards</option>
        <option value="none">Nothing</option>
      </select>
    </div>
  )
}

function Labels({ view }: { view: BoardView }) {
  const canManage = view.board.perm.manage && !view.board.archived
  const [editing, setEditing] = useState<{ id: number; title: string; color: string } | null>(null)
  const save = async () => {
    if (!editing || !editing.title.trim()) return
    try {
      if (editing.id) await dapi.updateLabel(editing.id, editing.title, editing.color)
      else await dapi.createLabel(view.board.id, editing.title, editing.color)
      setEditing(null)
    } catch (e) {
      fail(e)
    }
  }
  const editor = (
    <form className="deck-label-edit" onSubmit={(e) => { e.preventDefault(); void save() }}>
      <input aria-label="Label title" autoFocus maxLength={100} value={editing?.title ?? ''} onChange={(e) => setEditing((x) => x && { ...x, title: e.target.value })} />
      <div className="deck-colors small" role="radiogroup" aria-label="Label colour">
        {COLORS.map((c) => (
          <button key={c} type="button" role="radio" aria-checked={editing?.color === c} aria-label={'#' + c} className="deck-color"
            style={{ background: '#' + c }} onClick={() => setEditing((x) => x && { ...x, color: c })}>{editing?.color === c && <Icon name="check" size={14} />}</button>
        ))}
      </div>
      <div className="row"><Button type="submit" kind="primary">Save</Button><Button type="button" onClick={() => setEditing(null)}>Cancel</Button></div>
    </form>
  )
  return (
    <div className="deck-label-list">
      <ul>
        {view.labels.map((l: Label) => (
          <li key={l.id}>
            {editing?.id === l.id ? editor : (
              <>
                <span className="deck-label-chip" style={{ background: '#' + l.color, color: textOn(l.color) }}>{l.title}</span>
                {canManage && <IconButton icon="pencil" label={`Edit ${l.title}`} onClick={() => setEditing({ id: l.id, title: l.title, color: l.color })} />}
                {canManage && <IconButton icon="trash" label={`Delete ${l.title}`} onClick={async () => {
                  if (!(await ask(`Delete the label ${l.title}? It comes off every card.`, 'Delete'))) return
                  try { await dapi.deleteLabel(l.id) } catch (e) { fail(e) }
                }} />}
              </>
            )}
          </li>
        ))}
      </ul>
      {canManage && (editing?.id === 0 ? editor : <Button icon="plus" onClick={() => setEditing({ id: 0, title: '', color: COLORS[1] })}>Add label</Button>)}
    </div>
  )
}

function Deleted({ view, onChanged }: { view: BoardView; onChanged: () => Promise<void> }) {
  const [trash, setTrash] = useState<Trash | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = () => dapi.trash(view.board.id).then(setTrash, (e) => (trash ? fail(e) : setError(e)))
  useEffect(() => { void load() }, [view.board.id, view.cards.length, view.stacks.length])
  const pages = useRows(trash?.cards, (c) => c.title, 'Search deleted cards', { own: true })
  if (!trash) return <Waiting error={error} retry={load} />
  if (!trash.stacks.length && !trash.cards.length) return <p className="muted">Nothing deleted</p>
  const canEdit = view.board.perm.edit && !view.board.archived
  const canManage = view.board.perm.manage && !view.board.archived
  return (
    <>
    {pages.find}
    <ul className="feed deck-deleted">
      {trash.stacks.map((s) => (
        <li key={'s' + s.id}>
          <span className="what">Stack {s.title} <span className="muted">· {ago(s.deletedAt)}</span></span>
          {canManage && <Button onClick={async () => { try { await dapi.restoreStack(s.id); await load(); await onChanged() } catch (e) { fail(e) } }}>Restore</Button>}
        </li>
      ))}
      {pages.rows.map((c) => (
        <li key={'c' + c.id}>
          <span className="what">{c.title} <span className="muted">· {ago(c.deletedAt)}</span></span>
          {canEdit && <Button onClick={async () => { try { await dapi.restoreCard(c.id); await load() } catch (e) { fail(e) } }}>Restore</Button>}
        </li>
      ))}
    </ul>
    {pages.pager}
    </>
  )
}

function History({ view }: { view: BoardView }) {
  const { rows: list, error, pager, reload } = useSteps<Activity>(`board-activity:${view.board.id}`, async (before) => {
    const rows = await dapi.boardActivity(view.board.id, Number(before))
    return { rows, next: rows.length === PAGE ? String(rows[PAGE - 1].id) : '' }
  }, { own: true })
  useEffect(() => { void reload() }, [reload, view.cards, view.stacks])
  if (!list) return <Waiting error={error} retry={reload} />
  return (
    <>
    <ul className="feed deck-activity">
      {list.map((a) => (
        <li key={a.id}>
          <span className="what"><strong style={{ fontWeight: 500 }}>{a.actor.name || 'Someone'}</strong> {activityText(a)}</span>
          <time dateTime={a.at} title={when(a.at)}>{ago(a.at)}</time>
        </li>
      ))}
    </ul>
    {pager}
    </>
  )
}
