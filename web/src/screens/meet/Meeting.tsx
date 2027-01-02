// A meeting's page (/meet/<token>, or /join/<token> when another service
// holds it: pim.MeetingPath; internal/talk meetings.go): what
// an event's or a booking's link opens, signed in here or not. One page
// for everyone: a Hearth person joins as themselves, anyone else types a
// name first and joins as a guest (their token kept in this browser, so a
// reload or coming back joins again under the same name). A meeting held
// by another service opens in this tab for a visitor, once they are let
// in, and in a new tab for whoever lets people in, who does it here (this
// page's title and a sound call them back). Talk's call
// (call/live.ts by a meeting's Way, LiveView.tsx) is loaded only
// on Join, so the page before it stays small; it has the meeting's chat
// (call/chat.ts). Before Join the person sees themselves and checks their
// microphone and speaker (Ready.tsx). The link works from when the meeting is made until it
// ends, early arrivals included; with dial-in on the server, it shows the
// numbers and the PIN to join by phone too. The organiser and the Hearth people the
// event invites come straight in and may let others in; anyone else waits
// in the lobby, the page asking every few seconds (each ask is a knock,
// and the one that is let in joins), unless the organiser turned on "Let
// people in directly". The organiser sees when the link stops, may change
// it, and may end the meeting for everyone. After leaving, or a meeting
// ended, someone with Meetings in their account goes there; anyone else
// reads here that they left, with a way back in, or that it has ended.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { connect, disconnect, on } from '../../lib/events'
import { useUsable } from '../../lib/usable'
import { handheld } from '../../lib/viewport'
import { Icon } from '../../ui/icons'
import { LineIcon } from '../../ui/lineIcons'
import { Button, Dialog, ErrorText, Field, IconButton, Loading, Switch, useAction } from '../../ui/ui'
import { Brand } from '../Brand'
import { chime } from '../shared/chime'
import { holdsVisitors, meetingPage, providerName } from '../shared/providers'
import { guestMark } from '../talk/call/names'
import { resumable, type Resume } from '../talk/call/resume'
import type { Capture } from './capture'
import './meet.css'

type View = Schemas['TalkMeetingView']
type Joining = Schemas['TalkJoining']
type Call = Schemas['TalkCall']
type Waiter = Schemas['TalkWaiter']
// waits: it knocks, and nobody has let it in yet.
type Round = { attempt: string; tickets: Set<number>; provider?: string; stop: AbortController; waits: boolean }

const LiveView = lazy(() => import('../talk/call/LiveView'))
// Before Join: the person's own picture, microphone and speaker, for
// Talk's meetings only (another service has its own).
const Ready = lazy(() => import('./Ready'))
// The meeting's chat panel: its own chunk, loaded on the first open.
const ChatPanel = lazy(() => import('../talk/call/ChatPanel'))

// POLL: how often the page asks whether the meeting ended or someone is
// in the call, while nobody here is in it (guests have no event stream).
// Someone who lets people in asks more often while the door is shut, so
// a newcomer is seen soon; in the call the server tells them at once over
// the call's data channel (LOBBY_TOPIC), and POLL is only the fallback.
const POLL = 10_000
const POLL_DOOR = 3_000
// CLOSING: how long before the link stops, which puts everyone out, those in
// the call read it. In the call the page asks now and then whether the time
// has moved (POLL_IN), and as often as before it once the message stands.
const CLOSING = 10 * 60_000
const POLL_IN = 60_000
// KNOCK: how often a waiting visitor asks again (the server lists them as
// waiting while they do).
const KNOCK = 3_000
// LOBBY_TOPIC: the server's word that the lobby changed (talk.LobbyTopic).
const LOBBY_TOPIC = 'hearth.lobby'

// OPENING: how long the page says the service is opening before it offers
// Join again (its address did not answer).
const OPENING = 15_000
// WAITING keeps the token of the meeting this tab waits to be let into, so
// a reload goes on waiting; Cancel and being let in take it away.
const WAITING = 'hearth.meetWaiting'

const keyOf = (token: string) => `hearth.meetGuest.${token}`

// Never offer a Talk call while the external room is being prepared or
// after its account or server disappeared. The invitation keeps polling.
function providerNotice(view: View) {
  if (view.provider === undefined && view.providerState === undefined) return
  const service = providerName(view.provider)
  if (service) {
    switch (view.providerState) {
      case 'pending': return `Preparing ${service}. This page checks again automatically.`
      case 'failed': return view.organising
        ? `The meeting could not be set up with ${service}. Check the meeting service and your account.`
        : `The meeting could not be set up with ${service}. Contact the organiser.`
      case 'uncertain': return view.organising
        ? `Hearth could not confirm the meeting. Check ${service} before creating another one.`
        : `Hearth could not confirm the meeting with ${service}. Contact the organiser.`
      // Switched off by the administrator, or its account disconnected.
      case 'unavailable': return view.organising
        ? `${service} is no longer available here. Set up the meeting again with another service.`
        : `${service} is no longer available for this meeting. Contact the organiser.`
      case 'ready':
      case undefined:
        if (view.calls) return
    }
  }
  return 'The meeting service is unavailable. Try again later.'
}

// appServices have an app of their own on phones, which the phone opens
// for a tap on a link to them but not for a script going there: on a phone
// their address is a link (OpenIn).
const appServices = ['google_meet', 'zoom', 'teams', 'webex']

// checked is a meeting service's address: https, elsewhere, no password.
function checked(address: string) {
  const url = new URL(address)
  if (url.protocol !== 'https:' || url.origin === location.origin || url.username || url.password) throw new Error()
  return url.href
}

// depart sends a page to the meeting service. The address lets whoever has
// it in as this person: it stays out of Hearth's page, storage and errors,
// and the invitation is never a referrer. (On a phone the link the person
// taps has to hold it: OpenIn.)
function depart(doc: Document, address: string) {
  const link = doc.createElement('a')
  link.target = '_self'
  link.rel = 'noopener noreferrer'
  link.referrerPolicy = 'no-referrer'
  link.href = checked(address)
  link.click()
}

// meetingTab reserves a tab during the click, for whoever lets people in:
// they never wait themselves, so it is blank for a moment only. The opener
// is detached at once; closing the tab cancels.
function meetingTab(service: string, cancel: () => void) {
  const tab = window.open('', '_blank')
  if (!tab) return null
  try {
    tab.opener = null
    if (tab.opener !== null) throw new Error()
    const doc = tab.document
    doc.title = `Joining ${service}`
    const active = () => {
      try { return !tab.closed && tab.document === doc && tab.opener === null } catch { return false }
    }
    tab.addEventListener('pagehide', cancel, { once: true })
    return {
      close: () => {
        if (!active()) return
        tab.removeEventListener('pagehide', cancel)
        tab.close()
      },
      launch: (address: string) => {
        if (!active()) throw new Error()
        tab.removeEventListener('pagehide', cancel)
        depart(doc, address)
      },
    }
  } catch {
    tab.close()
    return null
  }
}

// What a meeting service's refusals say here: never the answer's words.
const SERVICE_ERRORS: Record<string, string> = {
  conference_pending: 'The meeting is being prepared. Try again shortly.',
  conference_unavailable: 'The meeting service is unavailable. Try again later.',
  meeting_service_busy: 'The meeting service has no room free now. Try again in a few minutes.',
  meeting_service_setup: 'The meeting service is not fully set up. Ask your administrator.',
}

// Provider failures can carry an address. Only show our own retry advice.
const providerError = (provider?: string, blocked = false) => new ApiError(0, 'meeting_join_failed', blocked
  ? 'Allow pop-ups for Hearth, then try again.'
  : `Could not open ${providerName(provider) ?? 'the meeting'}. Try again.`)

// meetings: whoever opened the page has Hearth's Meetings to go back to
// (PublicBoot.meetings).
export default function Meeting({ token, meetings }: { token: string; meetings: boolean }) {
  useUsable()
  // gone: how this person came out of the meeting: left it, or its call was
  // ended for everyone. ?left is on the address another service sends them
  // back to (internal/talk conference.go); a lost connection is neither.
  const [gone, setGone] = useState<'' | 'left' | 'over'>(() => new URLSearchParams(location.search).has('left') ? 'left' : '')
  const leftBy = useRef<typeof gone>('')
  useEffect(() => {
    if (!gone) return
    if (meetings) location.replace('/meetings')
    // Off the address, so a reload opens the meeting's page as it is.
    else if (location.search) history.replaceState(history.state, '', location.pathname)
  }, [gone, meetings])
  const [guest, setGuest] = useState(() => localStorage.getItem(keyOf(token)) ?? '')
  const [view, setView] = useState<View | null>(null)
  const [error, setError] = useState<unknown>(null)
  // inCall: a call is on in this tab (live.ts says, once it is loaded).
  const [inCall, setInCall] = useState(false)
  // The meeting's chat beside the call: open or not, and the messages not
  // read yet (live.ts keeps the count; the chat's own chunk counts).
  const [chatOpen, setChatOpen] = useState(false)
  // One thing beside the call at a time (talk/call/Extras.tsx).
  useEffect(() => {
    const shut = () => setChatOpen(false)
    addEventListener('hearth:call-side', shut)
    return () => removeEventListener('hearth:call-side', shut)
  }, [])
  const [unread, setUnread] = useState(0)
  // removing: the guest somebody who lets people in is putting out.
  const [removing, setRemoving] = useState<{ who: number; name: string } | null>(null)
  // hid: the closing time whose message was put away.
  const [hid, setHid] = useState<string>()
  // status: what the visitor waits for (to be let in, or the service to
  // open in this tab); refused: turned away.
  const [status, setStatus] = useState<'' | 'lobby' | 'opening'>('')
  const [joining, setJoining] = useState<boolean | null>(null)
  const [joinError, setJoinError] = useState<unknown>(null)
  const [refused, setRefused] = useState(false)
  const [launched, setLaunched] = useState(false)
  // appLink: the service's address on a phone, once this person may come in.
  const [appLink, setAppLink] = useState('')
  // What Ready has open (null until it is there), and whether it opens
  // anything by itself: not after a call, nor on the way back into one.
  const ready = useRef<Capture | null>(null)
  const [quiet, setQuiet] = useState(() => !!resumable(`meet:${token}`))
  const [devices, setDevices] = useState<HTMLElement | null>(null)
  // camera: Join takes the person's picture along, and shows it.
  const [camera, setCamera] = useState(false)
  const pendingTab = useRef<ReturnType<typeof meetingTab>>(null)
  // sound: made at the press that starts the meeting, as a browser plays
  // nothing before one; heard: who waited when it last played.
  const sound = useRef<AudioContext | null>(null)
  const heard = useRef<number[]>([])
  const watching = useRef<(() => void) | null>(null)
  // Each press of Join has its own set of tickets. A cancelled request
  // can still return the same call as a later press.
  const knock = useRef<Round | null>(null)
  const pending = useRef(new Set<Round>())
  const handed = useRef(0)
  const leaving = useRef(new Map<number, Promise<void>>())
  const base = `/talk/meet/${encodeURIComponent(token)}`
  const headers = useCallback((): Record<string, string> => (guest ? { 'X-Talk-Guest': guest } : {}), [guest])
  // Polls and the lobby listener share a request. A decision from a
  // host supersedes any older read still on its way back.
  const reading = useRef<Promise<void> | null>(null)
  const update = useCallback((v: View) => {
    reading.current = null
    setError(null)
    setView((previous) => {
      if (previous?.ended) return previous
      // One invitation belongs to one service. A partial response from
      // another server during an upgrade must not turn it into a Talk call.
      if (previous?.provider && previous.provider !== v.provider) {
        return { ...v, provider: previous.provider, providerState: undefined, calls: false }
      }
      return v
    })
  }, [])
  const load = useCallback((afterLeave = false) => {
    if (reading.current && !afterLeave) return reading.current
    const request: Promise<void> = api<View>('GET', base, undefined, { headers: headers() }).then((v) => {
      if (reading.current !== request) return
      // A guest's token no longer known (another meeting's, or forgotten):
      // the name is asked again.
      if (guest && !v.me) {
        localStorage.removeItem(keyOf(token))
        setGuest('')
      }
      update(v)
    }, (e) => {
      if (reading.current !== request) return
      reading.current = null
      setError(e)
    })
    reading.current = request
    return request
  }, [base, guest, headers, token, update])
  useEffect(() => {
    void load()
    return () => { reading.current = null }
  }, [load])
  // An older link to another service's meeting: the address shown, and
  // copied from here, is the one that opens in a browser on phones.
  useEffect(() => {
    if (view?.provider && location.pathname.startsWith('/meet/')) history.replaceState(history.state, '', meetingPage(token, view.provider))
  }, [view?.provider, token])
  // Someone waits: the tab's title says so and two notes play, as whoever
  // lets people in may be in the meeting's own tab.
  const waiting = view?.admits && !view.ended ? view.waiting ?? [] : []
  const atDoor = waiting.length === 1 ? `${waiting[0].name}${guestMark(waiting[0].who)} is waiting - ` : waiting.length ? `${waiting.length} waiting - ` : ''
  useEffect(() => {
    document.title = view ? `${atDoor}${view.title} - Hearth Suite` : 'Hearth Suite'
  }, [view, atDoor])
  useEffect(() => {
    const now = waiting.map((w) => w.who)
    if (sound.current && now.some((who) => !heard.current.includes(who))) chime(sound.current)
    heard.current = now
  }, [view])
  useEffect(() => () => void sound.current?.close(), [])
  // Asked again now and then: while nobody here is in the call, and in it
  // by whoever lets people in (the call's data channel tells them first).
  // Theirs goes on behind the meeting's own tab.
  const admits = !!view?.admits && !view.door
  useEffect(() => {
    if (view?.ended || (inCall && !admits)) return
    // A host coming back to this tab sees new arrivals now.
    const refresh = () => { if (admits || document.visibilityState === 'visible') void load() }
    const t = setInterval(refresh, admits && !inCall ? POLL_DOOR : POLL)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [inCall, admits, view?.ended, load])
  // closes: when the link stops, or the call for having lasted as long as
  // the organiser's meetings may (callEnds, only when that comes first).
  const closes = view?.callEnds ?? view?.until
  const closing = inCall && !!view && !view.ended && !!closes && Date.parse(closes) - Date.now() < CLOSING
  // Read at once: the view from before the call does not know callEnds.
  useEffect(() => { if (inCall) void load() }, [inCall, load])
  useEffect(() => {
    if (!inCall) return
    const t = setInterval(() => void load(), closing ? POLL : POLL_IN)
    return () => clearInterval(t)
  }, [inCall, closing, load])
  // A browser slows the timers of a tab long behind another; Hearth's
  // notification that someone waits comes through at once.
  const listens = admits && !inCall && !view?.ended
  useEffect(() => {
    if (!listens) return
    connect()
    const off = on('notification', () => void load())
    return () => { off(); disconnect() }
  }, [listens, load])
  useEffect(() => {
    if (!inCall || !admits) return
    let active = true
    let off = () => {}
    void import('../talk/call/live').then((live) => {
      if (active) off = live.onData(LOBBY_TOPIC, () => void load())
    })
    return () => { active = false; off() }
  }, [inCall, admits, load])

  const leave = useCallback((id: number, page: boolean, attempt: string, cancel: boolean) => fetch(`/api/v1${base}/calls/${id}/leave`, {
    method: 'POST', credentials: 'same-origin', keepalive: page,
    headers: { 'X-CSRF-Token': csrfToken(), 'X-Talk-Attempt': attempt, 'X-Talk-Cancel': String(cancel), ...headers() },
  }).then(() => page ? undefined : load(true), () => {}), [base, headers, load])

  // A ticket can start an empty call on the server. Give it back even
  // on pagehide or a failed import. If another Join is waiting, let it
  // decide which ticket it needs before leaving any of them.
  const release = useCallback((id: number, attempt: string) => {
    if (handed.current === id || leaving.current.has(id)) return
    if (knock.current) {
      knock.current.tickets.add(id)
      return
    }
    leaving.current.set(id, leave(id, true, attempt, true).finally(() => { leaving.current.delete(id) }))
  }, [leave])
  // stopWaiting takes the visitor off the organiser's list at once, also
  // as the page closes.
  const stopWaiting = useCallback(() => {
    void fetch(`/api/v1${base}/stop-waiting`, {
      method: 'POST', credentials: 'same-origin', keepalive: true, headers: { 'X-CSRF-Token': csrfToken(), ...headers() },
    }).catch(() => {})
  }, [base, headers])
  const finish = useCallback(() => {
    const round = knock.current
    if (!round) return
    knock.current = null
    if (round.waits) stopWaiting()
    round.stop.abort()
    pendingTab.current?.close()
    pendingTab.current = null
    round.tickets.forEach((id) => release(id, round.attempt))
    setStatus('')
    setJoining(null)
  }, [release, stopWaiting])
  useEffect(() => {
    const provider = knock.current?.provider
    if (provider && (!view?.me || view.provider !== provider || providerNotice(view) || view.ended || view.lobby === 'refused')) finish()
  }, [view, finish])
  useEffect(() => {
    addEventListener('pagehide', finish)
    return () => {
      removeEventListener('pagehide', finish)
      finish()
      watching.current?.()
      watching.current = null
    }
  }, [finish])

  // listen gets the sound ready, from a press.
  const listen = () => {
    try { sound.current ??= new AudioContext() } catch { /* no sound here: the title says it */ }
    void sound.current?.resume()
  }
  const byLink = handheld() && appServices.includes(view?.provider ?? '')

  // Each attempt is a lobby knock. An admitted visitor takes the
  // provider's short-lived address or joins Talk by the meeting's Way.
  // Cancel ends the round, including any pending provider request.
  const enter = async (video: boolean, round: Round, restore?: Resume) => {
    if (!view?.me || !view.calls || view.ended || providerNotice(view)) return
    setRefused(false)
    const service = providerName(round.provider)
    let tab: ReturnType<typeof meetingTab> = null
    if (service && view.admits && !byLink) {
      setLaunched(false)
      tab = meetingTab(service, () => { if (knock.current === round) finish() })
      if (!tab) {
        setJoinError(providerError(view.provider, true))
        return
      }
      pendingTab.current = tab
      listen()
    }
    // A previous leave already sent may end an empty call. Let it
    // finish before asking the server for another ticket.
    if (leaving.current.size) await Promise.all(leaving.current.values())
    if (knock.current !== round) return
    const ticket = () => api<Joining>('POST', `${base}/call`, { video }, { headers: { 'X-Talk-Attempt': round.attempt, ...headers() } })
    let first: Joining | null = null
    while (!first) {
      round.waits = true
      try {
        if (service) {
          const action = round.provider === 'plugnmeet' ? 'plugnmeet' : 'conference'
          const result = await api<{ url: string }>('POST', `${base}/${action}`, undefined, { headers: headers(), signal: round.stop.signal })
          if (knock.current !== round) return
          round.waits = false
          if (tab) {
            tab.launch(result.url)
            pendingTab.current = null
            setLaunched(true)
            return
          }
          if (byLink) setAppLink(checked(result.url))
          else depart(document, result.url)
          sessionStorage.removeItem(WAITING)
          if (byLink) return
          setStatus('opening')
          // Leaving the page ends the round. Still here: Join is offered.
          await new Promise((r) => setTimeout(r, OPENING))
          return
        }
        first = await ticket()
        round.waits = false
      } catch (e) {
        const lobby = e instanceof ApiError && e.code === 'talk_meeting_lobby'
        if (knock.current !== round) {
          // Cancelled while this knock was on its way: it came after the
          // word that the visitor stopped waiting.
          if (lobby && !knock.current) stopWaiting()
          return
        }
        round.waits = lobby
        if (lobby) {
          // Someone who may no longer let people in waits here too.
          tab?.close()
          tab = pendingTab.current = null
          sessionStorage.setItem(WAITING, token)
          setStatus('lobby')
          await new Promise((r) => setTimeout(r, KNOCK))
          if (knock.current !== round) return
          continue
        }
        setStatus('')
        // Cut off by a reload, it still waits: the page goes on with it.
        if (e instanceof ApiError) sessionStorage.removeItem(WAITING)
        // Over while waiting: the page says so.
        if (e instanceof ApiError && e.status === 410) return void load(true)
        if (service && e instanceof ApiError && e.code in SERVICE_ERRORS) {
          setJoinError(new ApiError(e.status, e.code, SERVICE_ERRORS[e.code]))
          void load(true)
          return
        }
        if (e instanceof ApiError && e.code === 'talk_meeting_turned_away') setRefused(true)
        else setJoinError(service ? providerError(round.provider) : e)
        return
      }
    }
    sessionStorage.removeItem(WAITING)
    const id = first.call.id
    if (knock.current !== round) return release(id, round.attempt)
    round.tickets.add(id)
    setStatus('')
    const live = await import('../talk/call/live')
    if (knock.current !== round) return
    if (!watching.current) {
      let wasIn = false
      watching.current = live.subscribe(() => {
        const l = live.getLive()
        setInCall(!!l)
        if (l) setQuiet(true)
        setUnread(l?.unread ?? 0)
        if (l?.phase === 'in') wasIn = true
        // The call closed for everyone; Connection lost says otherwise.
        else if (wasIn && l?.note === 'Call ended') leftBy.current = 'over'
        if (!l) {
          wasIn = false
          setGone(leftBy.current)
          leftBy.current = ''
          handed.current = 0
          setChatOpen(false)
        }
      })
    }
    let given: Joining | null = first
    await live.enterBy(0, video, {
      title: view.title, direct: false, mini: false, noAnswer: 0, layer: () => {}, chat: true, resume: `meet:${token}`, restore,
      start: restore ? undefined : ready.current?.take(),
      breakouts: { base: (c: Call) => `${base}/calls/${c.id}`, headers },
      // The first join is the knock that got in; a later one (back after
      // a lost connection) asks again.
      join: async () => {
        if (given && knock.current !== round) throw new Error('Meeting join cancelled')
        const j = given ?? await ticket()
        if (given) {
          handed.current = j.call.id
          round.tickets.delete(j.call.id)
          finish()
        }
        given = null
        return { j, key: null }
      },
      leave: (c, page) => leave(c.id, page, round.attempt, c.id !== id || live.getLive()?.phase !== 'in'),
    })
  }

  const join = async (video: boolean, restore?: Resume) => {
    if (knock.current || inCall) return
    // Overlapping retries in this tab can claim the very same ticket.
    // Separate tabs share the guest's name and identity, never this id.
    const attempt = view?.provider ? '' : pending.current.values().next().value?.attempt ?? crypto.randomUUID()
    const round: Round = { attempt, tickets: new Set(), provider: view?.provider, stop: new AbortController(), waits: false }
    pending.current.add(round)
    knock.current = round
    setJoinError(null)
    setJoining(video)
    try {
      await enter(video, round, restore)
    } catch (e) {
      if (knock.current === round) setJoinError(view?.provider ? providerError(view.provider) : e)
    } finally {
      if (knock.current === round) finish()
      pending.current.delete(round)
    }
  }

  // A reload during the call comes back into it (call/resume.ts):
  // once the page knows who this is, the call is joined again as it was.
  const resumed = useRef(false)
  useEffect(() => {
    if (resumed.current || !view?.me || view.provider !== undefined || providerNotice(view) || view.ended || !view.calls || inCall) return
    resumed.current = true
    const r = resumable(`meet:${token}`)
    if (r) void join(r.video, r)
    // Or goes on waiting in the lobby, with what the preview has on.
    else if (view.lobby && view.lobby !== 'refused' && sessionStorage.getItem(WAITING) === token) void join(false)
  })
  // A reload while waiting for another service's meeting goes on waiting.
  useEffect(() => {
    if (resumed.current || !view?.me || !view.provider) return
    resumed.current = true
    if (view.lobby === 'waiting' && sessionStorage.getItem(WAITING) === token) void join(true)
  })
  // Whoever comes straight in has the link at once: one tap.
  const straight = byLink && !!view?.me && view.calls && !view.ended && !providerNotice(view) && (!view.lobby || view.lobby === 'admitted')
  useEffect(() => {
    if (straight && !appLink) void join(true)
  }, [straight])
  const cancel = () => {
    sessionStorage.removeItem(WAITING)
    finish()
  }

  // On the way to Meetings.
  if (gone && meetings) return <Frame><Loading /></Frame>
  if (error && !view) {
    // 422: the address cannot be a meeting's (a letter lost in copying).
    const gone = error instanceof ApiError && (error.status === 404 || error.status === 422)
    return <Frame><div className="meet-card"><h1>{!gone ? 'The meeting could not be opened' : error.status === 404 ? 'This meeting is not there' : 'This meeting link is not right'}</h1>{!gone && <ErrorText error={error} />}</div></Frame>
  }
  if (!view) return <Frame><Loading /></Frame>
  const notice = providerNotice(view)
  const turnedAway = refused || view.lobby === 'refused'
  const preparing = view.provider === undefined && !notice && view.calls && !!view.me && !view.ended && !turnedAway && !gone
  return (
    <Frame>
      <div className="meet-card">
        {!inCall && waiting.length > 0 && <Lobby base={base} waiting={waiting} onChange={update} first />}
        <span className="meet-icon"><LineIcon name="video" size={28} /></span>
        <h1>{view.title}</h1>
        <p className="meet-when">{whenText(view)}</p>
        {view.organiser && <p className="meet-muted">Organised by {view.organiser}</p>}
        {view.recording && !view.ended && <p className="meet-muted meet-recorded"><Icon name="dot" size={16} />This meeting may be recorded</p>}
        {preparing && !inCall && (
          <Suspense fallback={<div className="meet-preview" />}>
            <Ready key={String(quiet)} name={view.me ?? ''} quiet={quiet} hold={ready} under={devices} onCamera={setCamera} />
          </Suspense>
        )}
        {view.ended ? (
          <p className="meet-ended" role="status">This meeting has ended</p>
        ) : gone && !turnedAway ? (
          <div className="meet-form">
            <p className="meet-ended" role="status">{gone === 'left' ? 'You left the meeting' : 'The call has ended'}</p>
            <Button kind="primary" onClick={() => setGone('')}>Join again</Button>
          </div>
        ) : notice ? (
          <p className="meet-muted" role="status">{notice}</p>
        ) : !view.calls ? (
          <p className="meet-muted">Calls are not set up on this server</p>
        ) : !view.me ? (
          <GuestName base={base} onJoined={(s) => (localStorage.setItem(keyOf(token), s.token), setGuest(s.token))} />
        ) : turnedAway ? (
          <p className="meet-ended" role="status">{gone ? 'You were removed from this meeting' : 'You were not let into this meeting'}</p>
        ) : status ? (
          <div className="meet-form">
            <p className="meet-waiting" role="status"><span className="meet-spinner" aria-hidden="true" />{status === 'lobby' ? 'Waiting for someone to let you in' : `Opening ${providerName(view.provider)}`}</p>
            {status === 'lobby' && <Button onClick={cancel}>Cancel</Button>}
          </div>
        ) : (
          <JoinAs view={view} camera={view.provider !== undefined || camera} join={() => join(view.provider !== undefined || !!ready.current?.get().camera.on)} joining={joining} error={joinError} cancel={cancel} launched={launched} link={appLink} onOpen={listen} />
        )}
        {preparing && <div ref={setDevices} className="meet-form" />}
        {view.organising && !view.ended && <Door base={base} view={view} onChange={update} />}
        {view.provider === undefined && !notice && view.dialIn && !view.ended && <DialIn dial={view.dialIn} />}
        {view.organising && !view.ended && <Organiser base={base} view={view} onChange={update} onEnded={() => setGone('over')} />}
        {view.organising && (view.recorder || view.recording) && <Recordings base={base} />}
      </div>
      {inCall && (
        <Suspense fallback={null}>
          <LiveView full onLeave={() => { leftBy.current = 'left' }}
            tools={<ChatButton open={chatOpen} unread={unread} onClick={() => (dispatchEvent(new Event('hearth:call-side')), setChatOpen(!chatOpen))} />}
            aside={chatOpen && <ChatPanel onClose={() => setChatOpen(false)} />}
            onTile={(who, name) => view.admits && who < 0 && (
              <button type="button" className="call-ctl meet-remove" aria-label={`Remove ${name}`} title="Remove" onClick={() => setRemoving({ who, name })}>
                <Icon name="x" size={20} />
              </button>
            )} />
        </Suspense>
      )}
      {inCall && removing && <Remove base={base} guest={removing} onChange={update} onClose={() => setRemoving(null)} />}
      {(closing && hid !== closes || inCall && waiting.length > 0) && (
        <div className="meet-lobby-float" data-surface="card">
          {closing && hid !== closes && <Closing base={base} view={view} until={closes} onChange={update} onHide={() => setHid(closes)} />}
          {waiting.length > 0 && <Lobby base={base} waiting={waiting} onChange={update} />}
        </div>
      )}
    </Frame>
  )
}

// Closing says in the call when the meeting closes; the organiser can keep
// it open, unless it is an admin's limit that closes it.
function Closing({ base, view, until, onChange, onHide }: { base: string; view: View; until: string; onChange: (v: View) => void; onHide: () => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const limited = !!view.callEnds
  const keep = async () => {
    setBusy(true)
    setError(null)
    try {
      onChange(await api<View>('PUT', `${base}/until`, { until: new Date(Date.parse(until) + 3_600_000).toISOString() }))
    } catch (err) { setError(err) }
    setBusy(false)
  }
  return (
    <section className="meet-closing" aria-label="Closing time">
      <p role="status">This meeting closes at {new Date(until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}{!view.organising && !limited && '. The organiser can keep it open'}</p>
      <IconButton icon="x" label="Dismiss" onClick={onHide} />
      {view.organising && !limited && <Button kind="primary" busy={busy} onClick={() => void keep()}>Keep open another hour</Button>}
      <ErrorText error={error} />
    </section>
  )
}

function Frame({ children }: { children: ReactNode }) {
  return (
    <div className="meet-page">
      <header className="meet-bar"><Brand small /></header>
      <main className="meet-main">{children}</main>
    </div>
  )
}

// whenText is the meeting's time in this browser's zone.
function whenText(v: View): string {
  const day = new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
  const time = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' })
  const s = new Date(v.startsAt)
  if (!v.endsAt) return `${day.format(s)}, ${time.format(s)}`
  const e = new Date(v.endsAt)
  const sameDay = s.toDateString() === e.toDateString()
  return sameDay ? `${day.format(s)}, ${time.format(s)} to ${time.format(e)}` : `${day.format(s)}, ${time.format(s)} to ${day.format(e)}, ${time.format(e)}`
}

// GuestName asks a visitor without an account here for the name the
// others see.
function GuestName({ base, onJoined }: { base: string; onJoined: (s: Schemas['TalkMeetingGuestSession']) => void }) {
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      onJoined(await api<Schemas['TalkMeetingGuestSession']>('POST', `${base}/guest`, { name: name.trim() }))
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <form className="meet-form" onSubmit={(e) => void submit(e)}>
      <Field label="Your name" autoFocus maxLength={100} autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} />
      <ErrorText error={error} />
      <Button kind="primary" type="submit" busy={busy} disabled={!name.trim()}>Continue</Button>
    </form>
  )
}

// JoinAs shows the visitor which service they are about to join.
function JoinAs({ view, camera, join, joining, error, cancel, launched, link, onOpen }: {
  view: View; camera: boolean; join: () => Promise<void>; joining: boolean | null; error: unknown; cancel: () => void; launched: boolean
  link: string; onOpen: () => void
}) {
  const n = view.call?.people.length ?? 0
  const service = providerName(view.provider)
  // Ahead of time the organiser starts the meeting, whenever they like;
  // nobody else is there to join yet.
  const verb = view.organising && n === 0 && Date.now() <= Date.parse(view.startsAt) ? 'Start' : 'Join'
  return (
    <div className="meet-form">
      <p className="meet-muted">Joining as {view.me}</p>
      {!view.provider && n > 0 && <p className="meet-in" role="status">{n === 1 ? '1 person is in the call' : `${n} people are in the call`}</p>}
      {!launched && !link && (view.lobby === 'ask' || view.lobby === 'waiting') && <p className="meet-muted">You’ll wait in the lobby until someone lets you in.</p>}
      {service && link && <OpenIn service={service} link={link} admits={view.admits} onOpen={onOpen} />}
      {service && !link && (launched
        ? <p className="meet-in" role="status">{service} opened in a new tab.</p>
        : <p className="meet-muted">Joining opens {service}{view.admits && ' in a new tab'}{view.provider === 'bigbluebutton' || view.provider === 'jitsi' || view.provider === 'plugnmeet'
          ? ' and shares your name with the meeting service.' : '. The meeting service may ask you to sign in.'}</p>)}
      {service && (launched || link) && view.admits && !view.door && <p className="meet-in">You let people in here: keep this page open.</p>}
      <ErrorText error={error} />
      {!link && <Button kind="primary" icon={camera ? 'video' : 'phone'} busy={joining !== null} onClick={() => void join()}>{launched ? 'Join again' : verb}</Button>}
      {joining !== null && <Button onClick={cancel}>Cancel</Button>}
    </div>
  )
}

// OpenIn is the way in on a phone to a service with an app of its own: a
// real link, tapped by the person, so the phone may hand it to the app.
// Whoever lets people in keeps this page.
function OpenIn({ service, link, admits, onOpen }: { service: string; link: string; admits: boolean; onOpen: () => void }) {
  return (
    <>
      <p className="meet-in" role="status">{service} is ready</p>
      <a className="btn btn-primary" href={link} target={admits ? '_blank' : undefined} rel="noopener noreferrer" referrerPolicy="no-referrer" onClick={onOpen}>
        <Icon name="video" size={18} /><span>Open in {service}</span>
      </a>
    </>
  )
}

// DialIn is how to join by phone (internal/talk dialin.go): each number
// to call, and the PIN to key in then #. A caller waits in the lobby like
// a guest, named by their number's last digits.
function DialIn({ dial }: { dial: Schemas['TalkDialIn'] }) {
  const pin = dial.pin.replace(/(\d{3})(?=\d)/g, '$1 ')
  return (
    <section className="meet-dial" aria-label="Join by phone">
      <h2>Join by phone</h2>
      <dl>
        {dial.numbers.map((n) => (
          <div key={n.number}>
            <dt>{n.label}</dt>
            <dd><a href={`tel:${n.number},,,${dial.pin}%23`}>{n.number}</a></dd>
          </div>
        ))}
        <div>
          <dt>PIN</dt>
          <dd className="meet-dial-pin">{pin} #</dd>
        </div>
      </dl>
    </section>
  )
}

// ChatButton is the meeting's Chat among the call's controls, drawn as
// they are (live.css), with the count of messages not read yet.
function ChatButton({ open, unread, onClick }: { open: boolean; unread: number; onClick: () => void }) {
  const label = open ? 'Close the chat' : unread ? `Chat, ${unread} new` : 'Chat'
  return (
    <span className="call-ctl-badged">
      <button type="button" className={`call-ctl big${open ? ' active' : ''}`} aria-label={label} title={label} aria-pressed={open || undefined} onClick={onClick}>
        <LineIcon name="chat" size={24} />
      </button>
      {unread > 0 && !open && <span className="call-badge" aria-hidden="true">{unread > 99 ? '99+' : unread}</span>}
    </span>
  )
}

// Lobby is who waits to come in, for someone who may let them in: each
// one let in or turned away, or everyone let in at once. first: at the top
// of the page, with buttons as wide as it; over a call it stays small.
function Lobby({ base, waiting: list, onChange, first }: { base: string; waiting: Waiter[]; onChange: (v: View) => void; first?: boolean }) {
  const [error, setError] = useState<unknown>(null)
  const decide = async (admit: boolean, who?: number) => {
    setError(null)
    try {
      onChange(await api<View>('POST', `${base}/lobby`, who ? { who: [who], admit } : { admit }))
    } catch (err) { setError(err) }
  }
  return (
    <section className={`meet-lobby${first ? ' meet-lobby-first' : ''}`} aria-label="Waiting to join">
      <h2>Waiting to join</h2>
      <ul>
        {list.map((w) => (
          <li key={w.who}>
            <span className="meet-lobby-name">{w.name}<span className="meet-muted">{guestMark(w.who)}</span></span>
            <Button kind="primary" onClick={() => void decide(true, w.who)} aria-label={`Let ${w.name} in`}>{first ? `Let ${w.name} in` : 'Let in'}</Button>
            <Button onClick={() => void decide(false, w.who)} aria-label={`Turn ${w.name} away`}>Turn away</Button>
          </li>
        ))}
      </ul>
      {list.length > 1 && <Button onClick={() => void decide(true)}>Let everyone in</Button>}
      <ErrorText error={error} />
    </section>
  )
}

// Remove asks before a guest is put out: they cannot come back.
function Remove({ base, guest, onChange, onClose }: { base: string; guest: { who: number; name: string }; onChange: (v: View) => void; onClose: () => void }) {
  const remove = useAction(async () => {
    onChange(await api<View>('POST', `${base}/lobby`, { who: [guest.who], admit: false }))
    onClose()
  })
  return (
    <Dialog open title={`Remove ${guest.name}?`} onClose={onClose}>
      <p>They leave the call and cannot come back.</p>
      <ErrorText error={remove.error} />
      <div className="actions">
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="danger" busy={remove.busy} onClick={() => void remove.run()}>Remove</Button>
      </div>
    </Dialog>
  )
}

// local is an instant as a datetime-local field shows it, in this
// browser's zone.
function local(iso: string): string {
  const d = new Date(iso)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

// Door is the organiser's "Let people in directly", under Start, and what
// that means now, where nothing but Hearth decides who comes in.
function Door({ base, view, onChange }: { base: string; view: View; onChange: (v: View) => void }) {
  const [error, setError] = useState<unknown>(null)
  const door = async (open: boolean) => {
    setError(null)
    try {
      onChange(await api<View>('PUT', `${base}/door`, { open }))
    } catch (err) { setError(err) }
  }
  return (
    <>
      <div className="meet-door">
        <span>Let people in directly</span>
        <Switch label="Let people in directly" checked={view.door} onChange={(v) => void door(v)} />
      </div>
      {holdsVisitors(view.provider) && <p className="meet-muted meet-door-now" role="status">{view.door ? 'People with the link come straight in' : 'People wait until you let them in'}</p>}
      <ErrorText error={error} />
    </>
  )
}

// Organiser is the organiser's part: when the link stops (the event's end
// and an hour, or a time of their own), and ending it for everyone.
function Organiser({ base, view, onChange, onEnded }: { base: string; view: View; onChange: (v: View) => void; onEnded: () => void }) {
  const [until, setUntil] = useState(view.until ? local(view.until) : '')
  const [sure, setSure] = useState(false)
  const [error, setError] = useState<unknown>(null)
  // A moved event moves the time: it is shown, unless another is being typed.
  const shown = useRef(until)
  useEffect(() => {
    const now = view.until ? local(view.until) : ''
    if (until === shown.current) setUntil(now)
    shown.current = now
  }, [view.until])
  const save = async (to: string | null) => {
    setError(null)
    try {
      const v = await api<View>('PUT', `${base}/until`, to ? { until: new Date(to).toISOString() } : {})
      onChange(v)
      setUntil(v.until ? local(v.until) : '')
    } catch (err) { setError(err) }
  }
  const end = async () => {
    try {
      await api('POST', `${base}/end`)
      onChange({ ...view, ended: true, call: undefined })
      onEnded()
    } catch (err) { setError(err) }
  }
  const record = async (allow: boolean) => {
    setError(null)
    try {
      onChange(await api<View>('PUT', `${base}/recording`, { allow }))
    } catch (err) { setError(err) }
  }
  return (
    <section className="meet-organiser" aria-label="Organiser">
      {view.provider && (view.recorder || view.recording) && <>
        <div className="meet-door">
          <span>Allow recording</span>
          <Switch label="Allow recording" checked={!!view.recording} disabled={!view.recorder} onChange={(v) => void record(v)} />
        </div>
        <p className="meet-muted">Changing this closes the meeting if it is running. Everyone can join again.</p>
      </>}
      <Field label="Link works until" type="datetime-local" value={until} onChange={(e) => setUntil(e.target.value)} />
      <div className="meet-actions">
        <Button disabled={!until} onClick={() => void save(until)}>Save</Button>
        {view.untilSet && <Button onClick={() => void save(null)}>An hour after the end</Button>}
      </div>
      {sure ? (
        <div className="meet-actions">
          <Button kind="danger" onClick={() => void end()}>End for everyone</Button>
          <Button onClick={() => setSure(false)}>Cancel</Button>
        </div>
      ) : (
        <Button kind="danger" onClick={() => setSure(true)}>End meeting</Button>
      )}
      <ErrorText error={error} />
    </section>
  )
}

// Recordings lists the organiser's recordings of this meeting, saved in
// their Files once the meeting service has made them (a few minutes after
// each recording stops). Asked once when the page opens.
function Recordings({ base }: { base: string }) {
  const [list, setList] = useState<Schemas['Saved'][]>([])
  useEffect(() => {
    let live = true
    api<Schemas['MeetRecordingsOutputBody']>('GET', `${base}/recordings`)
      .then((r) => { if (live) setList(r.recordings ?? []) })
      .catch(() => undefined)
    return () => { live = false }
  }, [base])
  if (!list.length) return null
  return (
    <section className="meet-recordings" aria-label="Recordings">
      <h2>Recordings</h2>
      <ul>
        {list.map((r) => (
          <li key={r.file}><a href={`/files/id/${r.file}`}><Icon name="film" size={16} />{r.name}</a></li>
        ))}
      </ul>
    </section>
  )
}
