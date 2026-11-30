/**
 * Leaving a mailing list from the message itself.
 *
 * In order of preference: one-click (RFC 8058: an https link plus the
 * List-Unsubscribe-Post header) is done by Hearth with a POST, so it
 * finishes without opening anything; else a mailto: link sends the
 * request mail from this account; else the list's web page opens.
 */
import * as nc from './api'
import type { Email } from './types'
import { emptyDraft } from './compose'
import { escapeHtml } from './html'
import { parseMailto } from './mailto'
import { identityFor, send } from './outgoing'
import { refOf } from './state'
import { setKeyword } from './store'

export interface UnsubscribeWay { kind: 'oneClick' | 'mailto' | 'web', url: string }

export function unsubscribeWay(e: Pick<Email, 'header:List-Unsubscribe:asURLs' | 'header:List-Unsubscribe-Post:asText'>): UnsubscribeWay | null {
  const urls = (e['header:List-Unsubscribe:asURLs'] ?? []).map((u) => u.trim())
  const https = urls.find((u) => /^https:\/\//i.test(u))
  const mailto = urls.find((u) => /^mailto:/i.test(u))
  const oneClick = /List-Unsubscribe\s*=\s*One-Click/i.test(e['header:List-Unsubscribe-Post:asText'] ?? '')
  if (https && oneClick) return { kind: 'oneClick', url: https }
  if (mailto) return { kind: 'mailto', url: mailto }
  if (https) return { kind: 'web', url: https }
  return null
}

/** Do it; returns what to tell the user. */
export async function unsubscribe(email: Email, way: UnsubscribeWay): Promise<string> {
  if (way.kind === 'oneClick') {
    await nc.unsubscribe(way.url)
  } else if (way.kind === 'mailto') {
    const fields = parseMailto(way.url)
    if (!fields || fields.to.length === 0) throw new Error('The unsubscribe address is not valid.')
    const draft = emptyDraft(email.acct, identityFor(email.acct, null))
    draft.to = fields.to
    draft.subject = fields.subject || 'unsubscribe'
    draft.text = fields.body || 'unsubscribe'
    draft.html = `<p>${escapeHtml(draft.text)}</p>`
    await send(draft, null)
  } else {
    window.open(way.url, '_blank', 'noopener,noreferrer')
    return 'Opened the unsubscribe page'
  }
  await setKeyword([refOf(email)], '$unsubscribed', true)
  return 'Unsubscribed'
}
