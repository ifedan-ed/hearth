/**
 * Rules and blocked senders as one Sieve script named "tidings".
 *
 * The name stays "tidings" on purpose: the same mailbox is used from
 * other mail apps, and every app reads and writes
 * one set of rules instead of switching each other's script off.
 *
 * The rules are kept as JSON in a comment at the top of the script, so the
 * app reads back exactly what it wrote; the Sieve below it is generated.
 *
 * A mail server runs one active script. Out-of-office (JMAP
 * VacationResponse) is itself a script, "vacation", on some servers, and
 * the user may have a script of their own: while either is in use, this
 * script includes it, so turning on a rule never turns them off.
 */
import type { Email } from './types'

export type RuleField = 'from' | 'to' | 'subject' | 'list'

export interface Rule {
  field: RuleField
  /** Matched as "contains", case-insensitively. */
  value: string
  /** Target folder: the id, and its name as the fallback if the id is unknown. */
  folderId: string
  folderName: string
  markRead: boolean
}

export interface Filters {
  rules: Rule[]
  /** Addresses whose mail goes to Junk. */
  blocked: string[]
  /** Include the server's "vacation" script (out-of-office is on). */
  vacation: boolean
  /** Another active script of the user's, kept running after ours. */
  include: string | null
}

export const SCRIPT_NAME = 'tidings'
const MARK = '# tidings-filters: '

export const emptyFilters = (): Filters => ({ rules: [], blocked: [], vacation: false, include: null })

/** Whether the script does anything beyond including others. */
export function hasOwnFilters(f: Filters): boolean {
  return f.rules.length > 0 || f.blocked.length > 0
}

/** A Sieve quoted string (RFC 5228 2.4.2). */
export function quote(s: string): string {
  return `"${s.replace(/[\\"]/g, (c) => `\\${c}`).replace(/[\r\n]+/g, ' ')}"`
}

const TESTS: Record<RuleField, (v: string) => string> = {
  from: (v) => `address :contains "from" ${quote(v)}`,
  to: (v) => `address :contains ["to", "cc"] ${quote(v)}`,
  subject: (v) => `header :contains "subject" ${quote(v)}`,
  list: (v) => `header :contains "list-id" ${quote(v)}`,
}

/**
 * The script for a set of filters. Blocked senders come first, then out-
 * of-office (so blocked senders get no auto-reply), then the rules in
 * order (the first that matches wins), then the user's own script.
 */
export function buildScript(f: Filters, junk: { id: string, name: string } | null): string {
  const lines = [
    'require ["fileinto", "mailbox", "mailboxid", "imap4flags", "include"];',
    MARK + JSON.stringify(f),
    '',
  ]
  if (f.blocked.length && junk) {
    lines.push(`if address :is "from" [${f.blocked.map(quote).join(', ')}] {`, `\tfileinto :mailboxid ${quote(junk.id)} ${quote(junk.name)};`, '\tstop;', '}')
  }
  if (f.vacation) lines.push('include :personal "vacation";')
  for (const r of f.rules) {
    lines.push(`if ${TESTS[r.field](r.value)} {`)
    if (r.markRead) lines.push('\taddflag "\\\\Seen";')
    lines.push(`\tfileinto :mailboxid ${quote(r.folderId)} ${quote(r.folderName)};`, '\tstop;', '}')
  }
  if (f.include) lines.push(`include :personal ${quote(f.include)};`)
  return lines.join('\r\n') + '\r\n'
}

/** The filters a script of ours holds, or null for any other script. */
export function readScript(text: string): Filters | null {
  const line = text.split(/\r?\n/).find((l) => l.startsWith(MARK))
  if (!line) return null
  try {
    const raw = JSON.parse(line.slice(MARK.length)) as Partial<Filters>
    return {
      rules: Array.isArray(raw.rules) ? raw.rules : [],
      blocked: Array.isArray(raw.blocked) ? raw.blocked : [],
      vacation: raw.vacation === true,
      include: typeof raw.include === 'string' ? raw.include : null,
    }
  } catch {
    return null
  }
}

/** A JMAP Email/query filter for the mail a rule would have caught. */
export function ruleQuery(r: Pick<Rule, 'field' | 'value'>): Record<string, unknown> {
  switch (r.field) {
    case 'from': return { from: r.value }
    case 'to': return { operator: 'OR', conditions: [{ to: r.value }, { cc: r.value }] }
    case 'subject': return { subject: r.value }
    case 'list': return { header: ['List-Id', r.value] }
  }
}

/** The property a message's List-Id header is read by. */
export const LIST_ID = 'header:List-Id:asText'

/** Whether the script's own test for a rule would match a message ("contains", letter case aside). */
export function ruleMatches(r: Pick<Rule, 'field' | 'value'>, e: Pick<Email, 'from' | 'to' | 'cc' | 'subject'> & { [LIST_ID]?: string | null }): boolean {
  const has = (s: string | null | undefined) => !!s && s.toLowerCase().includes(r.value.toLowerCase())
  switch (r.field) {
    case 'from': return (e.from ?? []).some((a) => has(a.email))
    case 'to': return [...(e.to ?? []), ...(e.cc ?? [])].some((a) => has(a.email))
    case 'subject': return has(e.subject)
    case 'list': return has(e[LIST_ID])
  }
}
