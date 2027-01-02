// One task's details, edited in place: each change is saved as it is made
// (a typed field when it loses focus), as Microsoft To Do does.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useEscape } from '../../lib/dismiss'
import { navigate } from '../../lib/router'
import { DictateButton } from '../../ui/dictate/Dictate'
import { EditorBar } from '../../ui/editorbar'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, IconButton, toast, useAction } from '../../ui/ui'
import { DateInput } from '../deck/DateInput'
import { Dot, type Collection } from '../pim/collections'
import { alarmChoices, alarmLabel, dueLabel, isDone, keyOf, momentTrigger, overdue, repeats, sectionsOf, zone, type Alarm, type Task, type TaskEdit } from './tapi'
import '../../ui/shared.css'

// A due or start value split into what the inputs hold: a local date and
// an optional local time.
function split(v?: string): { date: string; time: string } {
  if (!v) return { date: '', time: '' }
  if (v.length === 10) return { date: v, time: '' }
  const d = new Date(v)
  const pad = (n: number) => String(n).padStart(2, '0')
  return { date: `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`, time: `${pad(d.getHours())}:${pad(d.getMinutes())}` }
}

// join is split's inverse: a day, or a moment in UTC.
function join(date: string, time: string): string {
  if (!date) return ''
  if (!time) return date
  return new Date(`${date}T${time}`).toISOString()
}

// Draft is a text being typed, and the saved one it was written from.
type Draft = { text: string; base: string }

// unsaved: texts whose save failed, is still going or waits for an answer,
// by field and task. Such a one stands in its field again when the task is
// next opened.
const unsaved = new Map<string, Draft>()

// useTyped is a text of the task as its field holds it: what is typed stays
// there until it is saved, whatever the task says meanwhile (the old text
// back after a failed save, another device's new one).
function useTyped(t: Task, field: 'summary' | 'description', onEdit: (t: Task, e: TaskEdit) => Promise<Task | null>) {
  const key = `${field} ${keyOf(t)}`
  const saved = t[field] ?? ''
  const [draft, setDraft] = useState(() => unsaved.get(key))
  const [sending, setSending] = useState(0)
  // Notes someone else saved while these were being written: the person
  // says which stay before anything is saved.
  const theirs = field === 'description' && !!draft && !sending && saved !== draft.base && saved !== draft.text
  const send = async (d: Draft) => {
    unsaved.set(key, d)
    setSending((n) => n + 1)
    const out = await onEdit(t, { [field]: field === 'summary' ? d.text.trim() : d.text })
    setSending((n) => n - 1)
    if (!out) return
    if (unsaved.get(key) === d) unsaved.delete(key)
    setDraft((now) => (now && now.text !== d.text ? { ...now, base: out[field] ?? '' } : undefined))
  }
  // save: when the field loses focus, or dictation into it ends.
  const save = async (text = draft?.text) => {
    if (text === undefined || (field === 'summary' && !text.trim())) return
    if (text === saved) {
      // Typed back to what it was, unless it only shows a save still going.
      if (unsaved.get(key)?.text === text) return
      unsaved.delete(key)
      return setDraft(undefined)
    }
    const d = { text, base: draft?.base ?? saved }
    if (theirs) unsaved.set(key, d)
    else await send(d)
  }
  // A panel closed while the field still has the focus (Back, the back
  // gesture, another task picked) gets no blur first.
  const close = useRef(() => {})
  close.current = () => {
    if (theirs) toast('Notes not saved: changed by someone else meanwhile')
    if (draft?.text !== unsaved.get(key)?.text) void save()
  }
  useEffect(() => () => close.current(), [])
  return {
    text: draft?.text ?? saved, save, theirs,
    set: (text: string) => setDraft((d) => ({ text, base: d?.base ?? saved })),
    drop: () => { unsaved.delete(key); setDraft(undefined) },
    keep: () => { const d = { text: draft!.text, base: saved }; setDraft(d); void send(d) },
  }
}

export function TaskPanel({ task, lists, all, onEdit, onComplete, onDelete, onMove, onAddSub, onClose }: {
  task: Task; lists: Collection[]; all: Task[]
  onEdit: (t: Task, e: TaskEdit) => Promise<Task | null>; onComplete: (t: Task, done: boolean) => void
  onDelete: (t: Task) => void; onMove: (t: Task, to: number) => void; onAddSub: (t: Task, summary: string) => Promise<void>; onClose: () => void
}) {
  const t = task
  const list = lists.find((l) => l.id === t.list)
  const ro = !list?.writable
  const title = useTyped(t, 'summary', onEdit)
  const notes = useTyped(t, 'description', onEdit)
  const notesBox = useRef<HTMLTextAreaElement>(null)
  const [sub, setSub] = useState('')
  const [tag, setTag] = useState('')
  const due = split(t.due)
  const start = split(t.start)
  const parent = t.parent ? all.find((x) => x.list === t.list && x.uid === t.parent) : undefined
  const kids = all.filter((x) => x.list === t.list && x.parent === t.uid)
  const done = isDone(t)
  // Times are written in the zone the screen shows (DUE;TZID=...).
  const save = (e: TaskEdit) => void onEdit(t, e.due || e.start ? { ...e, zone: zone() } : e)
  const sections = list ? sectionsOf(list.sections ?? [], all.filter((x) => x.list === t.list)) : []
  const alarms = t.alarms ?? []
  const [custom, setCustom] = useState('')
  const setAlarms = (a: Alarm[]) => save({ alarms: a })
  const rule = t.rrule ?? ''
  const known = repeats.some((r) => r.rule === rule)

  // Keep the draft available on failure. A successful response must not
  // clear the next title if it is already being typed.
  const creating = useAction(onAddSub)
  const addSub = async (e: FormEvent) => {
    e.preventDefault()
    const s = sub.trim()
    if (!s || creating.busy) return
    if (await creating.run(t, s)) setSub((value) => value === sub ? '' : value)
  }

  useEscape(onClose)

  return (
    <article className="tpanel" aria-label={`Task ${t.summary}`}>
      <EditorBar lead={<IconButton icon="back" label="Close" autoFocus onClick={onClose} />}>
        {list && <span className="tpanel-list"><Dot color={list.color} /><span title={list.name}>{list.name}</span></span>}
        {ro && <span className="muted treadonly">Read only</span>}
      </EditorBar>
      <div className="tpanel-title">
        <button className="tcheck" role="checkbox" aria-checked={done} aria-label={done ? 'Open it again' : 'Complete'} disabled={ro} onClick={() => onComplete(t, !done)}>
          <Icon name={done ? 'circleCheck' : 'circle'} size={26} />
        </button>
        <textarea className={`tsummary${done ? ' done' : ''}`} aria-label="Title" rows={1} value={title.text} readOnly={ro} maxLength={1000}
          onChange={(e) => title.set(e.target.value.replace(/\n/g, ' '))}
          onBlur={() => void title.save()}
          onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); (e.target as HTMLTextAreaElement).blur() } }} />
      </div>
      {parent && (
        <p className="tparent">Subtask of <button className="link-btn" onClick={() => navigate(`/tasks/t/${parent.list}/${encodeURIComponent(parent.uri)}`)}>{parent.summary}</button>
          {!ro && <button className="link-btn" onClick={() => save({ parent: parent.parent ?? '' })}>Move up a level</button>}</p>
      )}

      {(!ro || kids.length > 0) && <section className="tsubs" aria-label="Subtasks">
        {kids.map((k) => (
          <div key={keyOf(k)} className={`tsubrow${isDone(k) ? ' done' : ''}`}>
            <button className="tcheck" role="checkbox" aria-checked={isDone(k)} aria-label={isDone(k) ? `Open “${k.summary}” again` : `Complete “${k.summary}”`} disabled={ro}
              onClick={() => onComplete(k, !isDone(k))}><Icon name={isDone(k) ? 'circleCheck' : 'circle'} size={20} /></button>
            <button className="link-btn tsubname" onClick={() => navigate(`/tasks/t/${k.list}/${encodeURIComponent(k.uri)}`)}>{k.summary}</button>
          </div>
        ))}
        {!ro && (
          <form className="tsubadd" onSubmit={addSub}>
            <Icon name="plus" size={18} />
            <input placeholder="Add a subtask" aria-label="Add a subtask" value={sub} onChange={(e) => { setSub(e.target.value); creating.setError(null) }} maxLength={1000} />
            {sub.trim() && <Button kind="primary" type="submit" busy={creating.busy}>Add</Button>}
          </form>
        )}
        <ErrorText error={creating.error} />
      </section>}

      <div className="tfields">
        <div className="tfield" role="group" aria-label="Due">
          <span><Icon name="calendarDay" size={16} />Due</span>
          <span className="tdate">
            <DateInput type="date" value={due.date} disabled={ro} onDate={(v) => save({ due: join(v, due.time) })} aria-label="Due date" />
            <span className="tdate-time">
              <DateInput type="time" value={due.time} disabled={ro || !due.date} onDate={(v) => save({ due: join(due.date, v) })} aria-label="Due time" />
              {t.due && !ro && <IconButton icon="x" label="No due date" onClick={() => save({ due: '' })} />}
            </span>
          </span>
        </div>
        {t.due && <p className={`tdue-text${overdue(t) ? ' late' : ''}`}>{overdue(t) ? 'Overdue: ' : 'Due '}{dueLabel(t.due)}</p>}
        <div className="tfield" role="group" aria-label="Start">
          <span><Icon name="clock" size={16} />Start</span>
          <span className="tdate">
            <DateInput type="date" value={start.date} disabled={ro} onDate={(v) => save({ start: join(v, start.time) })} aria-label="Start date" />
            {t.start && !ro && <IconButton icon="x" label="No start date" onClick={() => save({ start: '' })} />}
          </span>
        </div>
        <label className="tfield">
          <span><Icon name="repeat" size={16} />Repeat</span>
          <select value={rule} disabled={ro || (!t.due && !t.start)} onChange={(e) => save({ rrule: e.target.value })} aria-label="Repeat">
            {repeats.map((r) => <option key={r.rule} value={r.rule}>{r.label}</option>)}
            {!known && <option value={rule}>Custom ({rule})</option>}
          </select>
        </label>
        <div className="tfield talarms">
          <span><Icon name="bell" size={16} />Reminders</span>
          <span className="chips">
            {alarms.map((a, i) => (
              <span key={i} className="chip">{alarmLabel(a)}{!ro && <button aria-label={`Remove reminder ${alarmLabel(a)}`} onClick={() => setAlarms(alarms.filter((_, j) => j !== i))}><Icon name="x" size={14} /></button>}</span>
            ))}
            {!ro && (
              <select aria-label="Add a reminder" value="" onChange={(e) => {
                const v = e.target.value
                if (v === 'custom') setCustom(due.date ? `${due.date}T${due.time || '09:00'}` : new Date(Date.now() + 3600e3).toLocaleString('sv').slice(0, 16).replace(' ', 'T'))
                else if (v) setAlarms([...alarms, { action: 'DISPLAY', trigger: v, relatedEnd: true }])
              }}>
                <option value="">Add…</option>
                {t.due && alarmChoices.map((c) => <option key={c.trigger} value={c.trigger}>{c.label}</option>)}
                <option value="custom">At a time…</option>
              </select>
            )}
          </span>
        </div>
        {custom && !ro && (
          <form className="tfield" onSubmit={(e) => { e.preventDefault(); setAlarms([...alarms, { action: 'DISPLAY', trigger: momentTrigger(custom) }]); setCustom('') }}>
            <input type="datetime-local" className="tdatetime" aria-label="Reminder time" value={custom} onChange={(e) => setCustom(e.target.value)} />
            <span className="tdate">
              <Button type="button" onClick={() => setCustom('')}>Cancel</Button>
              <Button kind="primary" type="submit">Set</Button>
            </span>
          </form>
        )}
        <label className="tfield">
          <span><Icon name="flag" size={16} />Priority</span>
          <select value={t.priority >= 1 && t.priority <= 4 ? 1 : t.priority === 5 ? 5 : t.priority >= 6 ? 9 : 0} disabled={ro}
            onChange={(e) => save({ priority: Number(e.target.value) })} aria-label="Priority">
            <option value={1}>Priority 1 (high)</option>
            <option value={5}>Priority 2 (medium)</option>
            <option value={9}>Priority 3 (low)</option>
            <option value={0}>Priority 4 (none)</option>
          </select>
        </label>
        {(sections.length > 0 || t.section) && (
          <label className="tfield">
            <span><Icon name="section" size={16} />Section</span>
            <select value={t.section ?? ''} disabled={ro} onChange={(e) => save({ section: e.target.value })} aria-label="Section">
              <option value="">None</option>
              {sections.map((x) => <option key={x} value={x}>{x}</option>)}
            </select>
          </label>
        )}
        <label className="tfield">
          <span><Icon name="activity" size={16} />Status</span>
          <select value={t.status} disabled={ro} aria-label="Status" onChange={(e) => {
            if (e.target.value === 'COMPLETED' && !done) onComplete(t, true)
            else save({ status: e.target.value as TaskEdit['status'] })
          }}>
            <option value="NEEDS-ACTION">Not started</option>
            <option value="IN-PROCESS">In progress</option>
            <option value="COMPLETED">Completed</option>
            <option value="CANCELLED">Cancelled</option>
          </select>
        </label>
        {t.status === 'IN-PROCESS' && (
          <label className="tfield">
            <span>Progress</span>
            <span className="tprogress">
              <input type="range" min={0} max={100} step={10} value={t.percent} disabled={ro} onChange={(e) => save({ percent: Number(e.target.value) })} aria-label="Progress" />
              <span>{t.percent}%</span>
            </span>
          </label>
        )}
        <div className="tfield">
          <span><Icon name="tag" size={16} />Tags</span>
          <span className="chips">
            {(t.categories ?? []).map((c) => <span key={c} className="chip">{c}{!ro && <button aria-label={`Remove tag ${c}`} onClick={() => save({ categories: (t.categories ?? []).filter((x) => x !== c) })}><Icon name="x" size={14} /></button>}</span>)}
            {!ro && (
              <form onSubmit={(e) => { e.preventDefault(); const v = tag.trim(); if (v && !(t.categories ?? []).includes(v)) save({ categories: [...(t.categories ?? []), v] }); setTag('') }}>
                <input className="ttag-input" placeholder="Add a tag" aria-label="Add a tag" value={tag} onChange={(e) => setTag(e.target.value)} maxLength={100} />
              </form>
            )}
          </span>
        </div>
      </div>

      <div className="field">
        <div className="field-head">
          <label htmlFor="t-notes">Notes</label>
          {/* Notes save on blur; dictation saves when it ends. */}
          {!ro && <DictateButton small target={notesBox} onEnd={() => notesBox.current && void notes.save(notesBox.current.value)} />}
        </div>
        {notes.theirs && (
          <div className="tnotes-theirs" role="alert">
            <p>Changed by someone else meanwhile</p>
            <div className={t.description ? '' : 'muted'}>{t.description || 'No notes'}</div>
            <div className="actions">
              <Button onClick={notes.drop}>Use theirs</Button>
              <Button onClick={notes.keep}>Keep mine</Button>
            </div>
          </div>
        )}
        <textarea ref={notesBox} id="t-notes" className="tnotes" rows={5} value={notes.text} readOnly={ro} onChange={(e) => notes.set(e.target.value)}
          onBlur={() => void notes.save()} />
      </div>

      {!ro && (
        <div className="tpanel-foot">
          {lists.filter((l) => l.writable && l.id !== t.list).length > 0 && (
            <select aria-label="Move to list" value="" onChange={(e) => e.target.value && onMove(t, Number(e.target.value))}>
              <option value="">Move to…</option>
              {lists.filter((l) => l.writable && l.id !== t.list).map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
            </select>
          )}
          <span className="grow" />
          <Button kind="danger" icon="trash" onClick={() => onDelete(t)}>Delete</Button>
        </div>
      )}
      {t.created && <p className="muted tcreated">Created {new Date(t.created).toLocaleString()}{t.completed && done ? ` · completed ${new Date(t.completed).toLocaleString()}` : ''}</p>}
    </article>
  )
}
