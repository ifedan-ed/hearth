/**
 * Print a message or a whole conversation: a clean page with the headers
 * and the body of each message, without the app around it. Remote images
 * stay blocked, as on screen before "Show images"; inline (cid:)
 * pictures are included.
 */
import type { Email } from './types'
import { formatAddress } from './address'
import { escapeHtml, htmlBodyOf, prepareHtml, prepareText, releaseStyles, toFragment } from './html'
import { longDate } from './format'

function bodyOf(e: Email, cids: Record<string, string>): string {
  const html = htmlBodyOf(e)
  if (html) return prepareHtml(html, cids).html
  const text = (e.textBody ?? []).map((p) => (p.partId ? e.bodyValues?.[p.partId]?.value ?? '' : '')).join('\n')
  return prepareText(text || e.preview).html
}

/** The printable page for these messages: its style and its body (exported for tests). */
export function printDocument(subject: string, parts: { email: Email, body: string }[]): { title: string, style: string, body: string } {
  const line = (label: string, value: string) => value ? `<tr><th>${label}</th><td>${escapeHtml(value)}</td></tr>` : ''
  const list = (a: Email['to']) => (a ?? []).map(formatAddress).join(', ')
  const messages = parts.map(({ email: e, body }) => {
    const files = (e.attachments ?? []).filter((a) => !a.cid && a.name).map((a) => escapeHtml(a.name!))
    return `<section class="msg"><table class="head">${line('From', list(e.from))}${line('To', list(e.to))}${line('Cc', list(e.cc ?? null))}${line('Date', longDate(e.sentAt ?? e.receivedAt))}</table>`
      + `<div class="body">${body}</div>${files.length ? `<p class="files">${files.join(' · ')}</p>` : ''}</section>`
  }).join('')
  const style = `body{font:11pt/1.5 system-ui,-apple-system,"Segoe UI",sans-serif;color:#000;margin:0}
h1{font-size:16pt;margin:0 0 12pt}
.msg{padding:10pt 0;border-top:1px solid #999}
.head{border-collapse:collapse;margin:0 0 8pt;font-size:9.5pt}
.head th{text-align:left;font-weight:600;padding:0 10pt 0 0;vertical-align:top;color:#444}
.head td{padding:0}
.body{overflow-wrap:anywhere}
.body img{max-width:100%;height:auto}
.body table{max-width:100%}
.body pre,.body .plain{white-space:pre-wrap;font:inherit;margin:0}
.body blockquote{margin:6pt 0;padding:0 0 0 10pt;border-left:2px solid #999;color:#444}
details.tq>summary{display:none}
.files{font-size:9.5pt;color:#444}`
  return { title: subject, style, body: `<h1>${escapeHtml(subject)}</h1>${messages}` }
}

/**
 * Print these messages (oldest first) with the browser's print dialog, in
 * a hidden frame of /mail-frame (no script, its own policy), filled with
 * nodes as the reader's frame is. Inline pictures come as blob: URLs the
 * caller resolved (cids, one set per message: two messages may give
 * different pictures the same Content-ID).
 */
export function printEmails(emails: Email[], cids: Record<string, string>[]) {
  const parts = emails.map((email, i) => ({ email, body: bodyOf(email, cids[i]) }))
  const subject = emails.at(-1)?.subject || emails[0]?.subject || '(no subject)'
  const page = printDocument(subject, parts)
  // One hidden frame, replaced by the next print: removing it right after
  // print() would cut the job short in some browsers.
  document.getElementById('mail-print')?.remove()
  const frame = document.createElement('iframe')
  frame.id = 'mail-print'
  frame.setAttribute('aria-hidden', 'true')
  frame.setAttribute('sandbox', 'allow-same-origin allow-modals')
  frame.className = 'mail-print-frame'
  frame.src = '/mail-frame'
  frame.addEventListener('load', () => {
    const doc = frame.contentDocument
    if (!doc) return
    doc.title = page.title
    const style = doc.createElement('style')
    style.textContent = page.style
    doc.head.append(style)
    doc.body.replaceChildren(toFragment(page.body))
    // The message's own inline styles, held until they are in the frame.
    releaseStyles(doc.body)
    frame.contentWindow?.focus()
    frame.contentWindow?.print()
  }, { once: true })
  document.body.appendChild(frame)
}
