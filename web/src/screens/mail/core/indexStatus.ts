/**
 * Search-by-meaning progress per account, for the small indicator next to
 * each account in the sidebar and the lines in Settings. Polled only while
 * search by meaning is on: every minute, or every 15 seconds while an
 * account is still being indexed.
 */
import { observable } from './reactive'
import * as nc from './api'
import { state } from './state'

export const indexStatus = observable({
  byAccount: {} as Record<string, nc.AccountIndexStatus>,
  /** Trouble for every account (model or vector store down). */
  problem: null as string | null,
})

export type IndexTone = 'ready' | 'working' | 'error'

export interface IndexSummary {
  tone: IndexTone
  /** "Indexing 40%", "Indexed", "Not indexing". */
  label: string
  /** "1,234 indexed · 56 pending · updated 3 min ago". */
  detail: string
}

/** "just now", "3 min ago", "2 h ago", "on 21 Nov". */
export function ago(iso: string | null, now = Date.now()): string {
  if (!iso) return ''
  const s = Math.max(0, (now - Date.parse(iso)) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return `on ${new Date(iso).toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`
}

/** What one account's status means for people. */
export function describeIndex(s: nc.AccountIndexStatus, problem: string | null = null, now = Date.now()): IndexSummary {
  const pending = s.total !== null ? Math.max(0, s.total - s.indexed) : null
  const parts = [`${s.indexed.toLocaleString()} indexed`]
  if (pending) parts.push(`${pending.toLocaleString()} pending`)
  if (s.lastSyncAt) parts.push(`updated ${ago(s.lastSyncAt, now)}`)
  const detail = parts.join(' · ')
  if (s.state === 'error' || s.error || problem) return { tone: 'error', label: s.error ?? problem ?? 'Not indexing', detail }
  // Without a total the first pass has not counted the mailbox yet.
  const working = s.state === 'backfilling' || s.state === 'syncing' || pending === null || pending > 0
  if (working) {
    const pct = s.total ? Math.floor((100 * s.indexed) / s.total) : null
    return { tone: 'working', label: pct !== null ? `Indexing ${pct}%` : 'Indexing', detail }
  }
  return { tone: 'ready', label: 'Indexed', detail }
}

let timer: ReturnType<typeof setTimeout> | null = null

export async function refreshIndexStatus() {
  if (timer) clearTimeout(timer)
  timer = null
  if (!state.semanticAvailable || !state.semanticEnabled) {
    indexStatus.byAccount = {}
    indexStatus.problem = null
    return
  }
  let busy = false
  try {
    const s = await nc.semanticStatus()
    const by: Record<string, nc.AccountIndexStatus> = {}
    for (const a of s.status?.accounts ?? []) by[String(a.account)] = a
    indexStatus.byAccount = by
    indexStatus.problem = s.error || s.status?.error || null
    busy = Object.values(by).some((a) => describeIndex(a).tone === 'working')
  } catch (e) {
    indexStatus.problem = nc.messageOf(e)
  }
  timer = setTimeout(() => void refreshIndexStatus(), busy ? 15_000 : 60_000)
}

/** Start following progress (call refreshIndexStatus again when the switch moves). */
export function startIndexStatus() {
  void refreshIndexStatus()
}
