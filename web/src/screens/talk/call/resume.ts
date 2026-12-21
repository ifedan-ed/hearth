// The call a reload comes back into (call/live.ts): this tab's call is
// kept in sessionStorage (this tab only) while it is on and when its page
// goes, and honoured for RESUME_FOR after. A module of its own, without
// LiveKit, so a page can ask whether there is a call to come back to
// without loading the call (the shell for a chat's, the meeting's page).

const RESUME = 'hearth.call'
const RESUME_FOR = 60_000

// video names the kind of call. The microphone and camera can each
// have been turned off since the person joined it.
export type Resume = { way: string; call: number; room: number; video: boolean; mic: boolean; camera: boolean; at: number }

// resumable gives the call this tab was in when its last page went, if
// that was a moment ago and it was reached by a way starting with prefix
// ("chat:" for any chat's, "meet:<token>" for one meeting's).
export function resumable(prefix: string): Resume | null {
  try {
    const r = JSON.parse(sessionStorage.getItem(RESUME) ?? 'null') as Resume | null
    if (r && (prefix === 'chat:' ? r.way.startsWith(prefix) : r.way === prefix) && Date.now() - r.at < RESUME_FOR) return r
  } catch {
    // Storage refused, or not ours: nothing to come back to.
  }
  return null
}

// remember keeps the call in the tab's memory (null forgets it).
export function remember(r: Resume | null) {
  try {
    if (r) sessionStorage.setItem(RESUME, JSON.stringify(r))
    else sessionStorage.removeItem(RESUME)
  } catch {
    // A private mode may refuse storage: a reload then just leaves.
  }
}
