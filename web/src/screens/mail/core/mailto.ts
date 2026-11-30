/**
 * Parsing mailto: links (RFC 6068) for the composer, when the browser hands
 * Tidings a link as the default mail handler.
 *
 * `mailto:ann@x.org,bob@y.org?cc=c@z.org&subject=Hi%20there&body=Line%201%0D%0ALine%202`
 * Addresses may also come as `to=` parameters. Values are percent-encoded;
 * "+" is a literal plus (not a space) in mailto, unlike in form encoding.
 */
import type { EmailAddress } from './types'
import { parseAddressList } from './address'

export interface MailtoFields {
  to: EmailAddress[]
  cc: EmailAddress[]
  bcc: EmailAddress[]
  subject: string
  body: string
}

function decode(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    // A stray "%" in a hand-written link: keep the text as it is.
    return value
  }
}

export function parseMailto(link: string): MailtoFields | null {
  const raw = link.trim()
  if (!/^mailto:/i.test(raw)) return null
  const rest = raw.slice('mailto:'.length)
  const q = rest.indexOf('?')
  const path = q === -1 ? rest : rest.slice(0, q)
  const query = q === -1 ? '' : rest.slice(q + 1)
  const out: MailtoFields = { to: [], cc: [], bcc: [], subject: '', body: '' }
  const addTo = (list: EmailAddress[], value: string) => {
    const seen = new Set(list.map((a) => a.email.toLowerCase()))
    for (const a of parseAddressList(value).addresses) {
      if (!seen.has(a.email.toLowerCase())) {
        seen.add(a.email.toLowerCase())
        list.push(a)
      }
    }
  }
  addTo(out.to, decode(path))
  for (const pair of query.split('&')) {
    if (!pair) continue
    const eq = pair.indexOf('=')
    const key = decode(eq === -1 ? pair : pair.slice(0, eq)).toLowerCase()
    const value = eq === -1 ? '' : decode(pair.slice(eq + 1))
    if (key === 'to') addTo(out.to, value)
    else if (key === 'cc') addTo(out.cc, value)
    else if (key === 'bcc') addTo(out.bcc, value)
    else if (key === 'subject') out.subject = value
    else if (key === 'body') out.body = value.replace(/\r\n/g, '\n')
  }
  return out
}

const HANDLER_KEY = 'hearth-mail:mailto-handler'

/** The URL the browser opens for a mailto: link; %s is the link. */
export function handlerUrl(appUrl: string): string {
  return `${appUrl}${appUrl.includes('?') ? '&' : '?'}mailto=%s`
}

/** Whether this browser lets a page offer itself for mailto: links. */
export function canRegisterHandler(): boolean {
  return typeof navigator !== 'undefined' && typeof navigator.registerProtocolHandler === 'function'
}

/**
 * Offer Tidings as the browser's mail handler. The browser then asks the
 * user (or shows an icon in the address bar). Browsers no longer report
 * whether a handler is set, so the app can only remember that it asked.
 */
export function registerHandler(appUrl: string): boolean {
  if (!canRegisterHandler()) return false
  navigator.registerProtocolHandler('mailto', handlerUrl(appUrl))
  try { localStorage.setItem(HANDLER_KEY, '1') } catch { /* private mode */ }
  return true
}

export function handlerRequested(): boolean {
  try { return localStorage.getItem(HANDLER_KEY) === '1' } catch { return false }
}
