// The Copilot in a Talk room, on the asking member's device (decisions.md,
// "The Copilot in a Talk room"). Its own chunk, fetched the first time
// someone asks "@Copilot ..." in a room the Copilot is in.
//
// The server never has the room's key. So this device, which opened the
// messages, sends the Copilot the question and the room's most recent
// messages it holds (at most 50, newest kept within 40,000 characters),
// through Hearth's Copilot (POST /talk/rooms/{room}/copilot/ask, refused
// by the server in a room the Copilot is not in). The answer is shown as
// it is written, then sealed by this device and sent into the room as
// the Copilot's message, asked by this member: every member reads it,
// and nobody else's device sends their messages anywhere.
import { api, ApiError, type Schemas } from '../../api/client'
import { streamTurn } from '../copilot/capi'
import { me, newClient, roomOf, roomState, send, setRoom, type Msg } from './store'

// showDraft puts or updates a message of one's own that is not sent yet
// (the Copilot's answer while it is being written).
function showDraft(id: number, m: Msg) {
  const rs = roomState(id)
  setRoom(id, { messages: rs.messages.some((x) => x.client === m.client) ? rs.messages.map((x) => (x.client === m.client ? m : x)) : [...rs.messages, m] })
}

const MAX_LINES = 50
const MAX_LINE = 8_000
const MAX_CHARS = 40_000

// local is a time with this device's offset (2026-11-28T18:34:00+01:00),
// so the Copilot reads the times the chat shows.
function local(iso: string) {
  const d = new Date(iso)
  const off = -d.getTimezoneOffset()
  const p = (n: number) => String(Math.floor(Math.abs(n))).padStart(2, '0')
  const t = new Date(d.getTime() + off * 60_000).toISOString().slice(0, 19)
  return `${t}${off >= 0 ? '+' : '-'}${p(off / 60)}:${p(off % 60)}`
}

// window is what the Copilot is given: the written messages up to the
// question, oldest first, each named by its sender.
function window(msgs: Msg[], upTo: number, names: Record<number, string>) {
  const out: Array<{ from: string; at: string; text: string }> = []
  let chars = 0
  for (let i = msgs.length - 1; i >= 0 && out.length < MAX_LINES; i--) {
    const m = msgs[i]
    if (m.pending || !m.ok || m.notice || m.seq > upTo || !m.text.trim()) continue
    const text = m.text.slice(0, MAX_LINE)
    if (chars + text.length > MAX_CHARS) break
    chars += text.length
    out.push({ from: m.bot ? 'Copilot' : names[m.sender] ?? 'Someone', at: local(m.at), text })
  }
  return out.reverse()
}

// answer asks the Copilot about the question just sent (its seq) and
// sends the answer into the room.
export async function answer(room: number, question: string, seq: number) {
  const r = roomOf(room)
  if (!r?.copilot) return
  const client = newClient()
  const draft: Msg = { seq: 0, sender: me(), at: new Date().toISOString(), kind: 1, client, text: '', ok: true, pending: true, bot: 'copilot' }
  showDraft(room, draft)
  let text = ''
  const ctl = new AbortController()
  try {
    const details = await api<Schemas['TalkDetails']>('GET', `/talk/rooms/${room}`)
    await streamTurn(`/talk/rooms/${room}/copilot/ask`, {
      question: question.replace(/^\s*@copilot\b[\s,:]*/i, '').trim() || 'summarise',
      messages: window(roomState(room).messages, seq, details.people),
    }, (e) => {
      if (e.type === 'text' && e.text) {
        text += e.text
        showDraft(room, { ...draft, text })
      } else if (e.type === 'error') throw new Error(e.error || 'Copilot could not answer')
    }, ctl.signal)
  } catch (e) {
    showDraft(room, { ...draft, text, failed: e instanceof ApiError || e instanceof Error ? e.message : 'Copilot could not answer' })
    return
  }
  if (text.trim()) await send(room, text.trim(), { bot: 'copilot', for: seq }, client)
}

// draftReply writes the Copilot's draft of a reply to the message at seq
// into the composer, as it comes (a Standard room the Copilot is in: the
// server reads the chat itself, POST /talk/rooms/{room}/copilot/draft).
// The draft is the person's to change and send; nothing is sent. Words
// already in the field stay, before it; it takes no others until the draft
// is done.
export async function draftReply(room: number, seq: number, field: HTMLTextAreaElement) {
  const put = (v: string) => {
    field.value = v
    field.dispatchEvent(new Event('input', { bubbles: true }))
  }
  const before = field.value
  let text = ''
  field.focus()
  field.readOnly = true
  try {
    await streamTurn(`/talk/rooms/${room}/copilot/draft`, { seq }, (e) => {
      if (e.type === 'text' && e.text) put((before.trim() ? `${before.trimEnd()}\n\n` : '') + (text += e.text))
      else if (e.type === 'error') throw new Error(e.error || 'Copilot could not answer')
    }, new AbortController().signal)
  } catch (e) {
    put(before)
    throw e
  } finally {
    field.readOnly = false
  }
}
