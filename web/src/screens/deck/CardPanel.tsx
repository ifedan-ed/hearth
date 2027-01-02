// A card's details in the right sidebar, as Deck's: Details (labels,
// assignees, due date and done, the description in Markdown with its
// checklist ticked in place), Attachments (files from Hearth Files, or
// uploaded into one's Files), Comments (with @mentions) and Activity.
// Changes to the card go through the board's run (optimistic, merged
// with the server's answer); comments, files and history are read here
// and read again when the event stream says they changed (tick).
import { Fragment, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { ago, when } from '../../lib/format'
import { navigate } from '../../lib/router'
import { DocumentView, isPDF } from '../files/DocumentView'
import { useLinkedFile } from '../files/useLinkedFile'
import { useBackCloses } from '../../lib/viewport'
import { useKept } from '../../lib/kept'
import { CommentBox } from '../../ui/comments/CommentBox'
import { CommentText } from '../../ui/comments/CommentText'
import { DictateButton } from '../../ui/dictate/Dictate'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { DateInput, localTime } from './DateInput'
import { Markdown } from '../../ui/markdown'
import { ask, Avatar, Button, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { activityText } from './activity'
import { checklist, dapi, describe, dueState, textOn, tickItem, type Activity, type Attachment, type BoardView, type Card, type Comment, type Subject } from './dapi'
import { FilesPicker } from './dialogs'
import { Links } from './Links'
import '../../ui/shared.css'

type Props = {
  card: Card
  view: BoardView
  me: number
  tick: number
  canEdit: boolean
  onClose: () => void
  // onChange says whether the server took the change (its error is shown).
  onChange: (ids: number[], local: (v: BoardView) => BoardView, send: () => Promise<Card[] | void>) => Promise<boolean>
  onMenu: (e: React.MouseEvent) => void
}

const tabs = [
  { id: 'details', label: 'Details', icon: 'info' as const },
  { id: 'attachments', label: 'Attachments', icon: 'paperclip' as const },
  { id: 'comments', label: 'Comments', icon: 'chat' as const },
  { id: 'activity', label: 'Activity', icon: 'activity' as const },
]

export function CardPanel({ card, view, me, tick, canEdit, onClose, onChange, onMenu }: Props) {
  const [tab, setTab] = useKept('tab', 'details')
  const [editingTitle, setEditingTitle] = useState(false)
  // Once opened the comments stay, unseen under another tab: one may be half written.
  const commented = useRef(false)
  if (tab === 'comments') commented.current = true
  const set = (local: (c: Card) => Card, send: () => Promise<Card>) =>
    onChange([card.id], (v) => ({ ...v, cards: v.cards.map((c) => (c.id === card.id ? local(c) : c)) }), async () => [await send()])
  const stack = view.stacks.find((s) => s.id === card.stackId)
  return (
    <AppSidebar label="Card details" onClose={onClose} tabs={tabs} tab={tab} onTab={setTab}
      title={editingTitle ? (
        <form onSubmit={(e) => {
          e.preventDefault()
          const t = (new FormData(e.currentTarget).get('title') as string).trim()
          setEditingTitle(false)
          if (t && t !== card.title) void set((c) => ({ ...c, title: t }), () => dapi.updateCard(card.id, { title: t }))
        }}>
          <input className="deck-title-input" name="title" defaultValue={card.title} aria-label="Card title" maxLength={255} autoFocus
            onBlur={(e) => e.currentTarget.form?.requestSubmit()} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); setEditingTitle(false) } }} />
        </form>
      ) : canEdit ? <button type="button" className="deck-title-button" onClick={() => setEditingTitle(true)} title="Rename">{card.title}</button> : card.title}
      subtitle={<>{stack?.title} · Modified {ago(card.updatedAt)} · Created {ago(card.createdAt)}</>}
      actions={<IconButton icon="more" label="Card actions" onClick={onMenu} />}>
      {tab === 'details' && <Details card={card} view={view} tick={tick} canEdit={canEdit} set={set} />}
      {tab === 'attachments' && <Attachments key={card.id} card={card} tick={tick} canEdit={canEdit} set={set} />}
      {commented.current && <Comments card={card} view={view} me={me} tick={tick} hidden={tab !== 'comments'} />}
      {tab === 'activity' && <History card={card} tick={tick} />}
    </AppSidebar>
  )
}

// Row is one line of the details: an icon and what it holds.
function Row({ icon, label, children }: { icon: 'tag' | 'people' | 'calendar' | 'link'; label: string; children: ReactNode }) {
  return (
    <div className="deck-row" role="group" aria-label={label}>
      <span className="deck-row-icon" title={label}><Icon name={icon} size={20} /></span>
      <div className="deck-row-body">{children}</div>
    </div>
  )
}

// drafts are the descriptions being written, by card: another tab, or the
// card closed, leaves them to be gone on with.
const drafts = new Map<number, { text: string; base: string }>()

type SetCard = (local: (c: Card) => Card, send: () => Promise<Card>) => Promise<boolean>

function Details({ card, view, tick, canEdit, set }: { card: Card; view: BoardView; tick: number; canEdit: boolean; set: SetCard }) {
  const [labelsOpen, setLabelsOpen] = useState(false)
  const kept = drafts.get(card.id)
  const [editing, setEditing] = useState(!!kept)
  const [draft, setDraft] = useState(kept?.text ?? '')
  // base: the description the draft was written from.
  const [base, setBase] = useState(kept?.base ?? '')
  useEffect(() => {
    if (editing && draft !== base) drafts.set(card.id, { text: draft, base })
    else drafts.delete(card.id)
  }, [card.id, editing, draft, base])
  const [saving, setSaving] = useState(false)
  const box = useRef<HTMLTextAreaElement>(null)
  const edit = () => {
    setBase(card.description)
    setDraft(card.description)
    setEditing(true)
    requestAnimationFrame(() => box.current?.focus())
  }
  // Someone else's new text came while this one was being written: both
  // are shown, and the person says which stays before anything is saved.
  const theirs = !saving && card.description !== base && card.description !== draft
  // While the description is being written, the back gesture (and Escape)
  // closes the writing first (not the card), and asks before losing a
  // changed draft.
  const leave = () => {
    if (draft === base) {
      setEditing(false)
      return true
    }
    void ask('Discard your changes to the description?', 'Discard').then((yes) => { if (yes) setEditing(false) })
    return false
  }
  useBackCloses(editing, leave)

  const labels = view.labels
  const setLabels = (ids: number[]) => set((c) => ({ ...c, labels: ids }), () => dapi.setLabels(card.id, ids))
  const setPeople = (subs: Subject[]) => set((c) => ({ ...c, assignees: subs }), () => dapi.setAssignees(card.id, subs.map(({ kind, id }) => ({ kind, id }))))

  // Who may be assigned: everyone who can read the board, and the groups
  // and teams it is shared with.
  const choices = useMemo(() => [
    ...view.people.map((p): Subject => ({ kind: 'user', id: p.id, name: p.name })),
    ...view.acl.filter((a) => a.subject.kind !== 'user').map((a) => a.subject),
  ], [view.people, view.acl])
  const assigned = (s: Subject) => card.assignees.some((a) => a.kind === s.kind && a.id === s.id)

  const due = card.dueAt ? localTime(card.dueAt) : ''
  const start = card.startAt ? localTime(card.startAt) : ''
  const state = dueState(card.dueAt, !!card.doneAt)
  const startId = useId()
  const dueId = useId()
  // A start after the due date (or a due date before the start) is
  // refused here as the server would refuse it.
  const setDate = (which: 'start' | 'due', v: string) => {
    if (!v) {
      void set((c) => (which === 'start' ? { ...c, startAt: undefined } : { ...c, dueAt: undefined }),
        () => dapi.updateCard(card.id, which === 'start' ? { clearStart: true } : { clearDue: true }))
      return
    }
    const iso = new Date(v).toISOString()
    const s = which === 'start' ? iso : card.startAt
    const d = which === 'due' ? iso : card.dueAt
    if (s && d && Date.parse(s) > Date.parse(d)) {
      toast('The start is after the due date')
      return
    }
    void set((c) => (which === 'start' ? { ...c, startAt: iso } : { ...c, dueAt: iso }),
      () => dapi.updateCard(card.id, which === 'start' ? { startAt: iso } : { dueAt: iso }))
  }
  const list = checklist(card.description)
  // The editor closes once the server has the text: a save that fails
  // leaves what was written in it.
  const saveDescription = async () => {
    if (saving || theirs) return
    if (draft !== card.description) {
      setSaving(true)
      const saved = await set((c) => c, () => describe(card, (now) => (now === card.description ? draft : null)))
      setSaving(false)
      if (!saved) return
    }
    drafts.delete(card.id) // the tab may have been left meanwhile
    setEditing(false)
  }
  return (
    <div className="deck-details">
      <Row icon="tag" label="Labels">
        <ul className="deck-labels big" aria-label="Card labels">
          {card.labels.map((id) => labels.find((l) => l.id === id)).filter(Boolean).map((l) => (
            <li key={l!.id} style={{ background: '#' + l!.color, color: textOn(l!.color) }}>
              {l!.title}
              {canEdit && <button type="button" aria-label={`Remove ${l!.title}`} onClick={() => void setLabels(card.labels.filter((x) => x !== l!.id))}><Icon name="x" size={14} /></button>}
            </li>
          ))}
          {canEdit && <li className="deck-label-add"><button type="button" aria-label="Add label" aria-expanded={labelsOpen} onClick={() => setLabelsOpen((x) => !x)}><Icon name="plus" size={16} />{card.labels.length ? '' : 'Add label'}</button></li>}
        </ul>
        {labelsOpen && (
          <ul className="deck-pick-labels" aria-label="Board labels">
            {labels.map((l) => {
              const on = card.labels.includes(l.id)
              return (
                <li key={l.id}>
                  <label>
                    <input type="checkbox" checked={on} onChange={() => void setLabels(on ? card.labels.filter((x) => x !== l.id) : [...card.labels, l.id])} />
                    <span className="deck-label-chip" style={{ background: '#' + l.color, color: textOn(l.color) }}>{l.title}</span>
                  </label>
                </li>
              )
            })}
          </ul>
        )}
      </Row>
      <Row icon="people" label="Assigned to">
        <div className="chips">
          {card.assignees.map((a) => (
            <span key={a.kind + a.id} className="chip">
              <Avatar name={a.name ?? '?'} size={22} />{a.name}{a.kind !== 'user' && <span className="muted">{a.kind === 'group' ? ' · group' : ' · team'}</span>}
              {canEdit && <button type="button" aria-label={`Unassign ${a.name}`} onClick={() => void setPeople(card.assignees.filter((x) => !(x.kind === a.kind && x.id === a.id)))}><Icon name="x" size={14} /></button>}
            </span>
          ))}
          {card.assignees.length === 0 && !canEdit && <span className="muted">Nobody</span>}
        </div>
        {canEdit && (
          <div className="deck-assign">
            <select aria-label="Assign" value="" onChange={(e) => {
              const s = choices.find((c) => c.kind + c.id === e.target.value)
              if (s) void setPeople([...card.assignees, s])
            }}>
              <option value="">Assign someone</option>
              {choices.filter((c) => !assigned(c)).map((c) => <option key={c.kind + c.id} value={c.kind + c.id}>{c.name}{c.kind === 'user' ? '' : c.kind === 'group' ? ' (group)' : ' (team)'}</option>)}
            </select>
          </div>
        )}
      </Row>
      <Row icon="calendar" label="Dates">
        <div className="deck-dates">
          <label className="deck-date-name" htmlFor={startId}>Start</label>
          <div className="deck-date">
            <DateInput id={startId} type="datetime-local" aria-label="Start date" value={start} max={due || undefined} disabled={!canEdit}
              onDate={(v) => setDate('start', v)} />
            {canEdit && card.startAt && <IconButton icon="x" label="Remove start date" onClick={() => setDate('start', '')} />}
          </div>
          <label className="deck-date-name" htmlFor={dueId}>Due</label>
          <div className="deck-date">
            <DateInput id={dueId} type="datetime-local" aria-label="Due date" value={due} min={start || undefined} disabled={!canEdit} className={state ? 'deck-due-' + state : ''}
              onDate={(v) => setDate('due', v)} />
            {canEdit && card.dueAt && <IconButton icon="x" label="Remove due date" onClick={() => setDate('due', '')} />}
          </div>
        </div>
        <div className="deck-due-row">
          {state === 'overdue' && <span className="deck-due overdue">Overdue</span>}
          {canEdit && (
            <Button className="deck-done" icon="check" kind={card.doneAt ? 'primary' : 'secondary'} aria-pressed={!!card.doneAt}
              onClick={() => void set((c) => ({ ...c, doneAt: c.doneAt ? undefined : new Date().toISOString() }), () => dapi.updateCard(card.id, { done: !card.doneAt }))}>
              {card.doneAt ? 'Done' : 'Mark as done'}
            </Button>
          )}
        </div>
      </Row>
      <Row icon="link" label="Linked cards">
        <Links card={card} tick={tick} canEdit={canEdit} />
      </Row>
      <div className="deck-desc-head">
        <h3>Description</h3>
        {list.total > 0 && <span className="muted">{list.done}/{list.total}</span>}
        {canEdit && !editing && <Button kind="ghost" icon="pencil" onClick={edit}>Edit</Button>}
      </div>
      {editing ? (
        <div className="deck-desc-edit">
          {theirs && (
            <div className="deck-desc-theirs" role="alert">
              <p>Changed by someone else meanwhile</p>
              {card.description ? <Description text={card.description} canEdit={false} onToggle={() => {}} /> : <p className="muted">No description</p>}
              <div className="actions">
                <Button onClick={() => setEditing(false)}>Use theirs</Button>
                <Button onClick={() => setBase(card.description)}>Keep mine</Button>
              </div>
            </div>
          )}
          <textarea ref={box} aria-label="Description" value={draft} maxLength={100000} readOnly={saving} onChange={(e) => setDraft(e.target.value)}
            placeholder="Markdown: **bold**, lists, - [ ] checklist items" onKeyDown={(e) => {
              if (e.key === 'Escape') { e.stopPropagation(); leave() }
              if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) void saveDescription()
            }} />
          <div className="actions">
            <DictateButton target={box} />
            <Button onClick={() => setEditing(false)}>Cancel</Button>
            <Button kind="primary" busy={saving} disabled={theirs} onClick={() => void saveDescription()}>Save</Button>
          </div>
        </div>
      ) : card.description ? (
        <Description text={card.description} canEdit={canEdit} onToggle={(n) => {
          const tick = tickItem(card.description, n)
          void set((c) => ({ ...c, description: tick(c.description) ?? c.description }), () => describe(card, tick))
        }} />
      ) : (
        canEdit ? <button type="button" className="deck-desc-empty" onClick={edit}>Add a description</button> : <p className="muted">No description</p>
      )}
    </div>
  )
}

const reItem = /^\s*[-*+]\s+\[([ xX])\]\s+(.*)$/

// Description draws a card's Markdown with the shared renderer, its
// checklist items ("- [ ] item") as checkboxes ticked in place: runs of
// them are drawn here, everything between them by ui/markdown.tsx.
function Description({ text, canEdit, onToggle }: { text: string; canEdit: boolean; onToggle: (n: number) => void }) {
  const parts: ReactNode[] = []
  let run: string[] = []
  let items: { done: boolean; text: string; n: number }[] = []
  let n = 0
  const flushText = () => {
    if (run.length) parts.push(<Markdown key={'t' + parts.length} text={run.join('\n')} />)
    run = []
  }
  const flushItems = () => {
    if (items.length) {
      const list = items
      parts.push(
        <ul key={'c' + parts.length} className="deck-checklist">
          {list.map((it) => (
            <li key={it.n} className={it.done ? 'done' : ''}>
              <label>
                <input type="checkbox" checked={it.done} disabled={!canEdit} onChange={() => onToggle(it.n)} />
                <Markdown className="deck-check-text" text={it.text} />
              </label>
            </li>
          ))}
        </ul>,
      )
    }
    items = []
  }
  for (const line of text.split('\n')) {
    const m = reItem.exec(line)
    if (m) {
      flushText()
      items.push({ done: m[1] !== ' ', text: m[2], n: n++ })
    } else {
      flushItems()
      run.push(line)
    }
  }
  flushText()
  flushItems()
  return <div className="deck-description">{parts.map((p, i) => <Fragment key={i}>{p}</Fragment>)}</div>
}

function size(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

const plainText = (a: Attachment) => !isPDF(a.name, a.mime) && /\.txt$/i.test(a.name)

function Attachments({ card, tick, canEdit, set }: { card: Card; tick: number; canEdit: boolean; set: SetCard }) {
  const [list, setList] = useState<Attachment[] | null>(null)
  const linked = useLinkedFile()
  const [reading, setReading] = useState<Attachment | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [picker, setPicker] = useState(false)
  const [busy, setBusy] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const latest = useRef(0)
  const load = async () => {
    const request = ++latest.current
    try {
      const current = await dapi.attachments(card.id)
      if (request !== latest.current) return
      setList(current)
      setError(null)
    } catch (e) {
      if (request === latest.current) setError(e)
    }
  }
  useEffect(() => { void load() }, [card.id, tick])
  const act = async (fn: () => Promise<unknown>) => {
    try {
      await fn()
      await load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  return (
    <div className="deck-attachments">
      {linked.viewer}
      {reading && <DocumentView name={reading.name} url={dapi.contentURL(reading.id)} textBytes={plainText(reading) ? reading.size : undefined}
        download={dapi.contentURL(reading.id, true)} onClose={() => setReading(null)} />}
      {canEdit && (
        <div className="row">
          <Button icon="folder" onClick={() => setPicker(true)}>Attach from Files</Button>
          <Button icon="upload" busy={busy} onClick={() => input.current?.click()}>Upload</Button>
          <input ref={input} type="file" hidden multiple aria-label="Upload files" onChange={async (e) => {
            const files = [...(e.target.files ?? [])]
            e.target.value = ''
            setBusy(true)
            await act(async () => { for (const f of files) await dapi.upload(card.id, f) })
            setBusy(false)
          }} />
        </div>
      )}
      <ErrorText error={error} />
      {list === null ? <Loading /> : list.length === 0 ? <p className="muted">No attachments</p> : (
        <ul className="deck-files">
          {list.map((a) => (
            <li key={a.id} className={a.gone ? 'gone' : ''}>
              {a.mime.startsWith('image/') && !a.gone ? <Thumb id={a.id} /> : <Icon name={a.mime.startsWith('image/') ? 'image' : 'file'} size={24} />}
              <span className="deck-file-text">
                {a.gone ? <span className="deck-file-name">{a.name}</span> : <a className="deck-file-name" href={dapi.contentURL(a.id)} target="_blank" rel="noopener" onClick={(e) => {
                  if (a.fileId) { e.preventDefault(); linked.open(a.fileId) }
                  else if (isPDF(a.name, a.mime) || plainText(a)) { e.preventDefault(); setReading(a) }
                }}>{a.name}</a>}
                <span className="muted">{card.cover === a.id ? 'Cover · ' : ''}{a.gone ? 'No longer available' : size(a.size)} · {a.addedBy.name} · {ago(a.createdAt)}</span>
              </span>
              {canEdit && !a.gone && a.mime.startsWith('image/') && (card.cover === a.id
                ? <IconButton icon="imageOff" label={`Remove ${a.name} as cover`} onClick={() => void set((c) => ({ ...c, cover: undefined }), () => dapi.setCover(card.id, 0))} />
                : <IconButton icon="picture" label={`Make ${a.name} the cover`} onClick={() => void set((c) => ({ ...c, cover: a.id }), () => dapi.setCover(card.id, a.id))} />)}
              {!a.gone && !!a.fileId && <IconButton icon="folder" label={`Show ${a.name} in Files`} onClick={() => navigate(`/files/id/${a.fileId}`)} />}
              {!a.gone && !a.fileId && <IconButton icon="save" label={`Save ${a.name} to Files`} onClick={() => void act(async () => { const n = await dapi.saveToFiles(a.id, '/'); toast(`Saved to ${n.path}`) })} />}
              {!a.gone && <IconButton icon="download" label={`Download ${a.name}`} onClick={() => { location.href = dapi.contentURL(a.id, true) }} />}
              {canEdit && <IconButton icon="x" label={`Remove ${a.name}`} onClick={() => void act(() => dapi.detach(a.id))} />}
            </li>
          ))}
        </ul>
      )}
      {picker && <FilesPicker open onClose={() => setPicker(false)} onPick={async (f) => { await dapi.attach(card.id, f.path, f.id); await load() }} />}
    </div>
  )
}

function Comments({ card, view, me, tick, hidden }: { card: Card; view: BoardView; me: number; tick: number; hidden: boolean }) {
  const [list, setList] = useState<Comment[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [editing, setEditing] = useState(0)
  const load = async () => {
    try {
      setList(await dapi.comments(card.id))
      setError(null)
    } catch (e) {
      setError(e)
    }
  }
  useEffect(() => { void load() }, [card.id, tick])
  // People to mention: the board's (their names shown, their user names
  // written).
  const find = (q: string) => view.people.filter((p) => p.name.toLowerCase().includes(q) || (p.username ?? '').toLowerCase().startsWith(q)).slice(0, 6)
  return (
    <div className="deck-comments" hidden={hidden}>
      <CommentBox key={card.id} label="New comment" placeholder="Comment, @ to mention" find={find} onSend={async (body) => { await dapi.addComment(card.id, body); await load() }} />
      <ErrorText error={error} />
      {list === null ? <Loading /> : list.length === 0 ? <p className="muted">No comments</p> : (
        <ul className="deck-comment-list">
          {[...list].reverse().map((c) => (
            <li key={c.id}>
              <Avatar name={c.author.name || '?'} size={32} />
              <div className="deck-comment">
                <div className="deck-comment-head">
                  <strong>{c.author.name || 'Someone'}</strong>
                  <time dateTime={c.createdAt} title={when(c.createdAt)}>{ago(c.createdAt)}{c.editedAt ? ' (edited)' : ''}</time>
                  {c.author.id === me && editing !== c.id && (
                    <span className="deck-comment-tools">
                      <IconButton icon="pencil" label="Edit comment" onClick={() => setEditing(c.id)} />
                      <IconButton icon="trash" label="Delete comment" onClick={async () => {
                        try { await dapi.deleteComment(c.id); await load() } catch (e) { setError(e) }
                      }} />
                    </span>
                  )}
                </div>
                {editing === c.id
                  ? <CommentBox label="Comment" action="Save" text={c.body} autoFocus find={find} onCancel={() => setEditing(0)}
                      onSend={async (body) => { await dapi.editComment(c.id, body); await load(); setEditing(0) }} />
                  : <CommentText text={c.body} people={c.mentions} />}
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function History({ card, tick }: { card: Card; tick: number }) {
  const [list, setList] = useState<Activity[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => { void dapi.cardActivity(card.id).then((a) => { setList(a); setError(null) }, setError) }, [card.id, tick, card.version])
  if (!list) return error ? <ErrorText error={error} /> : <Loading />
  if (!list.length) return <p className="muted">No activity</p>
  return (
    <ul className="feed deck-activity">
      {list.map((a) => (
        <li key={a.id}>
          <span className="what"><strong style={{ fontWeight: 500 }}>{a.actor.name || 'Someone'}</strong> {activityText(a)}</span>
          <time dateTime={a.at} title={when(a.at)}>{ago(a.at)}</time>
        </li>
      ))}
    </ul>
  )
}

// Thumb is an attached picture, small, in the attachments' list.
function Thumb({ id }: { id: number }) {
  const [failed, setFailed] = useState(false)
  if (failed) return <Icon name="image" size={24} />
  return <img className="deck-file-thumb" src={dapi.thumbURL(id, 128)} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
}
