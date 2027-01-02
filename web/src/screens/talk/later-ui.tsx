// Send later on screen: the send button's menu (a few times worked out in
// the person's time zone, a custom time, the scheduled messages), the
// custom time's dialog and the panel of scheduled messages (edit, send
// now, delete). Its own chunk with later.ts; nothing here draws with the
// chat.
import { useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { ApiError } from '../../api/client'
import { AppSidebar } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, Button, Dialog, Empty, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { addDays, dayOf, instantOf, wallAt, weekday } from '../calendar/tz'
import { edit, list, remove, schedule, sendNow, zone, type Later } from './later'
import { aboveButton } from './menuat'
import type { Room } from './store'
import { drafts, type Quote } from './Talk'
import { MessageText } from './text'
import './later.css'

// useZone is the person's time zone once known (the browser's before).
function useZone(): string {
  const [z, setZ] = useState(() => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC')
  useEffect(() => {
    let live = true
    void zone().then((x) => live && setZ(x))
    return () => {
      live = false
    }
  }, [])
  return z
}

// at is the instant of a day ("YYYY-MM-DD") at h:00 in a zone.
const at = (day: string, h: number, tz: string) => new Date(instantOf({ y: +day.slice(0, 4), m: +day.slice(5, 7), d: +day.slice(8, 10), h, mi: 0, s: 0 }, tz))

// presets are the menu's times: later today at 18:00 (before 17:00),
// tomorrow at 9:00, and next Monday at 9:00 unless that is tomorrow.
export function presets(now: number, tz: string): Array<{ label: string; at: Date }> {
  const w = wallAt(now, tz)
  const today = dayOf(w)
  const clock = (d: Date) => new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', timeZone: tz }).format(d)
  const out: Array<{ label: string; at: Date }> = []
  if (w.h < 17) {
    const t = at(today, 18, tz)
    out.push({ label: `Later today, ${clock(t)}`, at: t })
  }
  const tomorrow = at(addDays(today, 1), 9, tz)
  out.push({ label: `Tomorrow, ${clock(tomorrow)}`, at: tomorrow })
  const toMonday = ((8 - weekday(today)) % 7) || 7
  if (toMonday !== 1) {
    const t = at(addDays(today, toMonday), 9, tz)
    out.push({ label: `${new Intl.DateTimeFormat(undefined, { weekday: 'long', timeZone: tz }).format(t)}, ${clock(t)}`, at: t })
  }
  return out
}

// clearField takes a text that was scheduled out of the composer, as a
// send does; words written since stay. left: the draft kept of a chat that
// was left meanwhile.
function clearField(el: HTMLTextAreaElement | null, text: string, left: string) {
  if (!el) {
    if (drafts.get(left) === text) drafts.delete(left)
    return
  }
  if (!el.value.startsWith(text)) return
  el.value = el.value.slice(text.length)
  el.style.height = 'auto'
  el.dispatchEvent(new Event('input', { bubbles: true }))
}

// SendLater is the send button's menu for the text written in field.
export function SendLater({ anchor, room, text, thread = 0, field, quote, onQuoteDone, onClose, onList }: {
  anchor: DOMRect; room: Room; text: string; thread?: number; field: RefObject<HTMLTextAreaElement | null>; onClose: () => void; onList: () => void
  // quote: the message the text replies to, as the composer shows it.
  quote?: Quote | null; onQuoteDone?: () => void
}) {
  const tz = useZone()
  const [custom, setCustom] = useState(false)
  // The menu closes before it runs the choice: a custom time keeps this
  // component open for its dialog (the check waits for the choice).
  const choosing = useRef(false)
  const go = async (when: Date) => {
    try {
      await schedule(room.id, text, when, thread, quote ?? undefined)
      clearField(field.current, text, `${room.id}/${thread}`)
      onQuoteDone?.()
      toast(`Scheduled for ${new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: tz }).format(when)}`)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not scheduled')
    }
  }
  if (custom) {
    return <CustomTime tz={tz} title="Send later" action="Schedule" onClose={onClose} onPick={async (when) => (await go(when), onClose())} />
  }
  const actions: MenuAction[] = [
    ...presets(Date.now(), tz).map((p): MenuAction => ({ label: p.label, icon: 'sendLater', run: () => void go(p.at) })),
    { label: 'Custom time', icon: 'calendar', run: () => ((choosing.current = true), setCustom(true)) },
  ]
  if (room.scheduled > 0) actions.push('sep', { label: 'Scheduled messages', icon: 'scheduled', run: onList })
  return <RowMenu at={aboveButton(anchor, actions, anchor.right - 240)} actions={actions}
    close={() => setTimeout(() => !choosing.current && onClose())} />
}

// localValue is an instant as a datetime-local field's value in a zone.
function localValue(t: number, tz: string): string {
  const w = wallAt(t, tz)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${dayOf(w)}T${p(w.h)}:${p(w.mi)}`
}

// fromLocal is a datetime-local field's value in a zone as an instant.
function fromLocal(value: string, tz: string): Date {
  const [d, t] = value.split('T')
  return new Date(instantOf({ y: +d.slice(0, 4), m: +d.slice(5, 7), d: +d.slice(8, 10), h: +t.slice(0, 2), mi: +t.slice(3, 5), s: 0 }, tz))
}

// CustomTime asks for a day and a time in the person's time zone.
function CustomTime({ tz, title, action, initial, onClose, onPick }: {
  tz: string; title: string; action: string; initial?: number; onClose: () => void; onPick: (at: Date) => Promise<void>
}) {
  const start = useMemo(() => initial ?? at(addDays(dayOf(wallAt(Date.now(), tz)), 1), 9, tz).getTime(), [initial, tz])
  const [value, setValue] = useState(() => localValue(start, tz))
  const act = useAction(async () => {
    const when = fromLocal(value, tz)
    if (!(when.getTime() > Date.now())) throw new ApiError(422, 'past', 'Choose a time to come')
    await onPick(when)
  })
  return (
    <Dialog open title={title} onClose={onClose}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void act.run())}>
        <label className="talk-later-field">
          <span>{tz.replace(/_/g, ' ')}</span>
          <input type="datetime-local" aria-label="Date and time" required value={value} min={localValue(Date.now(), tz)} onChange={(e) => setValue(e.target.value)} />
        </label>
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={act.busy} disabled={!value}>{action}</Button>
        </div>
      </form>
    </Dialog>
  )
}

// ScheduledPanel lists the person's scheduled messages in the chat. Text
// and time are changed in place in the list (no dialog over the panel,
// which is a page on a phone).
export function ScheduledPanel({ room, onClose }: { room: Room; onClose: () => void }) {
  const tz = useZone()
  const [items, setItems] = useState<Later[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [editing, setEditing] = useState<{ id: number; what: 'text' | 'time' } | null>(null)
  const [version, setVersion] = useState(0)
  // Read again whenever the room's count changes (the time coming,
  // another device) and after each change made here.
  useEffect(() => {
    let live = true
    void list(room.id).then((x) => live && (setItems(x), setError(null))).catch((e) => live && setError(e))
    return () => {
      live = false
    }
  }, [room.id, room.scheduled, room.scheduledStale, version])
  const when = (iso: string) => new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', timeZone: tz }).format(new Date(iso))
  const run = async (f: () => Promise<void>) => {
    try {
      await f()
      setEditing(null)
      setVersion((v) => v + 1)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not done')
    }
  }
  return (
    <AppSidebar label="Scheduled messages" title="Scheduled messages" onClose={onClose}>
      {error ? <ErrorText error={error} /> : items === null ? <Loading /> : items.length === 0 ? <Empty icon="scheduled" text="No scheduled messages" /> : (
        <ul className="talk-later-list" aria-label="Scheduled messages">
          {items.map((it) => {
            const mode = editing?.id === it.id ? editing.what : null
            return (
              <li key={it.id} className="talk-later-item">
                {mode === 'time' ? <TimeField tz={tz} initial={new Date(it.at).getTime()} onCancel={() => setEditing(null)} onSave={(t) => run(() => edit(room.id, it, { at: t }))} />
                  : <div className="talk-later-when">{it.stale ? 'Waiting to be sealed again' : when(it.at)}</div>}
                {mode === 'text' ? <TextField initial={it.payload.text ?? ''} onCancel={() => setEditing(null)} onSave={(text) => run(() => edit(room.id, it, { text }))} />
                  : <div className="talk-later-text">{it.ok ? <MessageText text={it.payload.text ?? ''} /> : <span className="talk-unreadable">This message could not be opened</span>}</div>}
                {!mode && (
                  <div className="talk-later-actions">
                    <IconButton icon="pencil" label="Edit" disabled={!it.ok} onClick={() => setEditing({ id: it.id, what: 'text' })} />
                    <IconButton icon="clock" label="Change time" onClick={() => setEditing({ id: it.id, what: 'time' })} />
                    <IconButton icon="send" label="Send now" disabled={it.stale} onClick={() => void run(() => sendNow(room.id, it.id))} />
                    <IconButton icon="trash" label="Delete" onClick={() => void (async () => {
                      if (await ask('Delete this scheduled message?', 'Delete')) await run(() => remove(room.id, it.id))
                    })()} />
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </AppSidebar>
  )
}

// TextField changes a scheduled message's text in place (sealed again on
// Save).
function TextField({ initial, onCancel, onSave }: { initial: string; onCancel: () => void; onSave: (text: string) => Promise<void> }) {
  const [text, setText] = useState(initial)
  const act = useAction(() => onSave(text))
  return (
    <form className="stack" onSubmit={(e) => (e.preventDefault(), void act.run())}>
      <textarea className="talk-later-edit" aria-label="Message" rows={4} autoFocus value={text} onChange={(e) => setText(e.target.value)} />
      <ErrorText error={act.error} />
      <div className="actions">
        <Button type="button" onClick={onCancel}>Cancel</Button>
        <Button kind="primary" type="submit" busy={act.busy} disabled={!text.trim()}>Save</Button>
      </div>
    </form>
  )
}

// TimeField changes a scheduled message's time in place.
function TimeField({ tz, initial, onCancel, onSave }: { tz: string; initial: number; onCancel: () => void; onSave: (at: Date) => Promise<void> }) {
  const [value, setValue] = useState(() => localValue(initial, tz))
  const act = useAction(async () => {
    const when = fromLocal(value, tz)
    if (!(when.getTime() > Date.now())) throw new ApiError(422, 'past', 'Choose a time to come')
    await onSave(when)
  })
  return (
    <form className="stack" onSubmit={(e) => (e.preventDefault(), void act.run())}>
      <input className="talk-later-time" type="datetime-local" aria-label="Date and time" required value={value} onChange={(e) => setValue(e.target.value)} />
      <ErrorText error={act.error} />
      <div className="actions">
        <Button type="button" onClick={onCancel}>Cancel</Button>
        <Button kind="primary" type="submit" busy={act.busy} disabled={!value}>Save</Button>
      </div>
    </form>
  )
}
