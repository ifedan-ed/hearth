// Recording a call (internal/talk recording.go): the word in the call's
// top bar that it is being recorded, which everyone sees, and a host's
// Record and Stop recording among the controls. While nothing is recorded
// the lock of an encrypted call stands in the word's place: the recorder
// sees and hears the call. The server says whether
// the person may; without a recorder nobody may, and nothing shows. Its
// own chunk, mounted by Extras.tsx once the call is on.
import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { api, type Schemas } from '../../../api/client'
import { LineIcon as Icon } from '../../../ui/lineIcons'
import { toast } from '../../../ui/ui'
import * as live from './live'
import { useRecording } from './recorded'

// The recorder's browser takes some seconds to come into the call; after
// this long without it the control is offered again.
const COMING = 30_000

// path is the call's own on the server: a meeting's under its link, else
// the chat's. An interview's call has none: asked as a chat's, its visitor
// would be taken for someone whose session ended.
function path() {
  const l = live.getLive()
  const c = l?.call
  if (!c) return null
  const w = live.breakoutWay()
  const base = w ? w.base(c) : l.room ? `/talk/rooms/${c.room}/calls/${c.id}` : ''
  return base.startsWith('/talk/') ? { url: base + '/recording', headers: w?.headers() } : null
}

// sayInMeeting writes in a meeting's own chat that its call is recorded,
// for the apps, which show no sign of it. That chat is between the people
// in the call and takes nothing from the server, so the host's page writes
// it; in a chat's call the server does (talk StartRecording).
async function sayInMeeting() {
  if (live.getLive()?.room !== 0) return
  const name = live.lkRoom()?.localParticipant.name
  await (await import('./chat')).send(`${name || 'The host'} started recording the call`)
}

export default function Recording({ top }: { top: Element | null }) {
  const on = useRecording()
  const l = live.getLive()
  const call = l?.call?.id
  const [can, setCan] = useState(false)
  const [asked, setAsked] = useState(false)
  useEffect(() => {
    const p = path()
    let current = true
    if (p) api<Schemas['TalkCallRecording']>('GET', p.url, undefined, { headers: p.headers }).then((r) => current && setCan(r.can), () => {})
    return () => {
      current = false
    }
  }, [call])
  // What was asked for has happened, or has not come in time.
  useEffect(() => setAsked(false), [on])
  useEffect(() => {
    if (!asked) return
    const t = setTimeout(() => setAsked(false), COMING)
    return () => clearTimeout(t)
  }, [asked])
  const press = async () => {
    const p = path()
    if (!p) return
    setAsked(true)
    try {
      await api(on ? 'DELETE' : 'POST', p.url, undefined, { headers: p.headers })
      if (!on) void sayInMeeting()
    } catch (e) {
      setAsked(false)
      toast(e instanceof Error ? e.message : 'Not recorded')
    }
  }
  const label = asked ? (on ? 'Stopping the recording' : 'Starting to record') : on ? 'Stop recording' : 'Record'
  const lock = l?.endToEnd ? 'Encrypted end to end' : 'Encrypted'
  return (
    <>
      {can && !l?.part && (
        <button type="button" className={`call-ctl big${on ? ' active' : ''}`} aria-label={label} title={label} aria-pressed={on} disabled={asked} onClick={() => void press()}>
          <span className={on ? 'call-rec-stop' : 'call-rec-start'} />
        </button>
      )}
      {on && top && createPortal(<span className="call-rec" role="status"><span className="call-rec-dot" />Recording</span>, top)}
      {!on && l?.encrypted && top && createPortal(<span className="call-lock" title={lock} aria-label={lock}><Icon name="lock" size={16} /></span>, top)}
    </>
  )
}
