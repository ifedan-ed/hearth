/**
 * Reading mailto: links (RFC 6068) for the composer: a link clicked
 * anywhere in Hearth (lib/mailtoLinks.ts) or handed over by the browser
 * once Hearth is its mail handler (/mail/compose?uri=<link>).
 *
 * `mailto:ann@x.org,bob@y.org?cc=c%40z.org&subject=Hi%20there&body=Line%201%0D%0ALine%202`
 *
 * - Addresses come in the path (comma-separated) and in to=, cc= and
 *   bcc= headers; header names are case-insensitive and a repeated
 *   header adds to the one before (addresses merged without duplicates,
 *   body parts joined by a line break; the first subject stands).
 * - Values are percent-encoded UTF-8, split on the raw "&" and "=" before
 *   decoding, so encoded ones stay in the value. A byte run that is not
 *   UTF-8 (an old Latin-1 link, "%E9t%E9") reads as Latin-1, and a stray
 *   "%" stays as it is: a hand-written link never fails as a whole.
 * - "+" is a literal plus, never a space (that is form encoding).
 * - Line breaks in the body (%0D%0A, %0A, %0D) are kept as lines; the
 *   subject is one line.
 * - in-reply-to= names the message answered (its Message-ID); every
 *   other header is ignored, as the RFC advises for unknown and unsafe
 *   ones (from=, attach=, x-...): a link never picks the sender or
 *   attaches a file.
 */
import type { EmailAddress } from './types'
import { parseAddressList } from './address'

export interface MailtoFields {
  to: EmailAddress[]
  cc: EmailAddress[]
  bcc: EmailAddress[]
  subject: string
  body: string
  /** Message-IDs (without angle brackets) the message answers. */
  inReplyTo: string[]
}

const utf8 = new TextDecoder('utf-8', { fatal: true })

/** How many bytes a UTF-8 sequence starting with `lead` takes; 0 when none can. */
function seqLength(lead: number): number {
  if (lead < 0x80) return 1
  if (lead >= 0xc2 && lead <= 0xdf) return 2
  if (lead >= 0xe0 && lead <= 0xef) return 3
  if (lead >= 0xf0 && lead <= 0xf4) return 4
  return 0
}

/**
 * The text of a run of percent-escaped bytes: UTF-8 where the bytes are
 * UTF-8, any other byte as its Latin-1 character.
 */
function decodeBytes(bytes: number[]): string {
  let out = ''
  for (let i = 0; i < bytes.length;) {
    const n = seqLength(bytes[i])
    if (n > 0 && i + n <= bytes.length) {
      try {
        out += utf8.decode(new Uint8Array(bytes.slice(i, i + n)))
        i += n
        continue
      } catch {
        // Not UTF-8 after all: the lead byte alone, as Latin-1, below.
      }
    }
    out += String.fromCharCode(bytes[i])
    i++
  }
  return out
}

/** Percent-decoding that never throws; "+" stays a plus. */
export function percentDecode(value: string): string {
  return value.replace(/(?:%[0-9A-Fa-f]{2})+/g, (run) => {
    const bytes: number[] = []
    for (let i = 0; i < run.length; i += 3) bytes.push(parseInt(run.slice(i + 1, i + 3), 16))
    return decodeBytes(bytes)
  })
}

/** Message-IDs as a header gives them: `<a@x> <b@y>`, or a bare `a@x`. */
function messageIds(value: string): string[] {
  const bracketed = [...value.matchAll(/<([^<>\s]+)>/g)].map((m) => m[1])
  if (bracketed.length) return bracketed
  return value.split(/\s+/).filter((v) => v.includes('@'))
}

export function parseMailto(link: string): MailtoFields | null {
  const raw = link.trim()
  if (!/^mailto:/i.test(raw)) return null
  const rest = raw.slice('mailto:'.length)
  const q = rest.indexOf('?')
  const path = q === -1 ? rest : rest.slice(0, q)
  const query = q === -1 ? '' : rest.slice(q + 1)
  const out: MailtoFields = { to: [], cc: [], bcc: [], subject: '', body: '', inReplyTo: [] }
  const bodies: string[] = []
  // An address is written to once: the first field that names it.
  const seen = new Set<string>()
  const addTo = (list: EmailAddress[], value: string) => {
    for (const a of parseAddressList(value).addresses) {
      const key = a.email.toLowerCase()
      if (seen.has(key)) continue
      seen.add(key)
      list.push(a)
    }
  }
  // Each address in the path is encoded on its own and the commas between
  // them are not; an encoded comma can only sit inside a quoted name,
  // which parses the same once decoded, so the path is decoded whole.
  addTo(out.to, percentDecode(path))
  for (const pair of query.split('&')) {
    if (!pair) continue
    const eq = pair.indexOf('=')
    const key = percentDecode(eq === -1 ? pair : pair.slice(0, eq)).trim().toLowerCase()
    const value = eq === -1 ? '' : percentDecode(pair.slice(eq + 1))
    if (key === 'to') addTo(out.to, value)
    else if (key === 'cc') addTo(out.cc, value)
    else if (key === 'bcc') addTo(out.bcc, value)
    else if (key === 'subject') out.subject ||= value.replace(/[\r\n]+/g, ' ').trim()
    else if (key === 'body') bodies.push(value.replace(/\r\n?/g, '\n'))
    else if (key === 'in-reply-to') {
      for (const id of messageIds(value)) if (!out.inReplyTo.includes(id)) out.inReplyTo.push(id)
    }
  }
  out.body = bodies.join('\n')
  return out
}

/**
 * The mailto: link in an address's query, under `name` (the handler's
 * `uri`, /mail/compose?uri=%s). Browsers put the link in percent-encoded;
 * one put in as it is would bring its own "?" and "&" into the query, so
 * a value that starts as a plain "mailto:" runs to the end. Read from the
 * raw query, not URLSearchParams, which would turn a "+" into a space.
 */
export function linkFromQuery(search: string, name = 'uri'): string | null {
  const m = new RegExp(`[?&]${name}=`).exec(search)
  if (!m) return null
  const value = search.slice(m.index + m[0].length)
  if (/^mailto:/i.test(value)) return value
  return percentDecode(value.split('&')[0])
}

const HANDLER_KEY = 'hearth-mail:mailto-handler'

/** The URL the browser opens for a mailto: link; %s is the link. */
export function handlerUrl(origin: string): string {
  return `${origin}/mail/compose?uri=%s`
}

/** Whether this browser lets a page offer itself for mailto: links. */
export function canRegisterHandler(): boolean {
  return typeof navigator !== 'undefined' && typeof navigator.registerProtocolHandler === 'function'
}

/**
 * Offer Hearth as the browser's mail handler. The browser then asks the
 * person (or shows an icon in the address bar). Browsers no longer report
 * whether a handler is set, so Hearth can only remember that it asked.
 */
export function registerHandler(origin: string): boolean {
  if (!canRegisterHandler()) return false
  navigator.registerProtocolHandler('mailto', handlerUrl(origin))
  try { localStorage.setItem(HANDLER_KEY, '1') } catch { /* private mode */ }
  return true
}

export function handlerRequested(): boolean {
  try { return localStorage.getItem(HANDLER_KEY) === '1' } catch { return false }
}
