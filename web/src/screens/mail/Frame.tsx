// A message's body in its frame: /mail-frame, a page with no script and a
// policy of its own (internal/mailapp/frame.go), into which the sanitised
// body goes as nodes (core/html.ts). Remote pictures stay off until "Show
// images", which loads /mail-frame?remote=1, whose policy lets them in.
// The frame grows to its content's height, and wide newsletters are
// scaled down to fit instead of scrolling sideways.
import { useEffect, useMemo, useRef, useState } from 'react'
import { composeHref, followMailtoLinks, openMailto } from '../../lib/mailtoLinks'
import { Icon } from '../../ui/icons'
import { composeFromMailto } from './core/composer'
import { fillFrame, looksLikeHtml, prepareHtml, prepareText, type FrameTheme } from './core/html'
import { client } from './core/state'
import type { Email } from './core/types'

/** Inline (cid:) pictures as blob: URLs, fetched through Hearth. */
export function useCids(email: Email): Record<string, string> {
  const [cids, setCids] = useState<Record<string, string>>({})
  useEffect(() => {
    let gone = false
    const parts = (email.attachments ?? []).filter((p) => p.cid && p.blobId)
    if (parts.length === 0) return
    void Promise.all(parts.map(async (p) => {
      try {
        return [p.cid!.replace(/^<|>$/g, ''), await client(email.acct).blobObjectUrl(p.blobId!, p.name ?? 'image', p.type)] as const
      } catch {
        // A missing inline picture leaves a gap; the rest still shows.
        return null
      }
    })).then((pairs) => {
      if (!gone) setCids(Object.fromEntries(pairs.filter((x): x is readonly [string, string] => !!x)))
    })
    return () => { gone = true }
  }, [email.acct, email.id])
  return cids
}

function theme(): FrameTheme {
  const css = getComputedStyle(document.body)
  const v = (name: string, fallback: string) => css.getPropertyValue(name).trim() || fallback
  return { text: v('--text', '#222'), muted: v('--muted', '#6b6b6b'), link: v('--accent', '#0b57d0'), border: v('--border', '#ccc'), font: css.fontFamily || 'system-ui, sans-serif' }
}

export function Frame({ email }: { email: Email }) {
  const ref = useRef<HTMLIFrameElement>(null)
  const [height, setHeight] = useState(80)
  const [remote, setRemote] = useState(false)
  const cids = useCids(email)
  const body = useMemo(() => {
    const html = email.htmlBody?.find((p) => p.type === 'text/html')
    if (html?.partId && email.bodyValues?.[html.partId]) return prepareHtml(email.bodyValues[html.partId].value, cids, remote)
    const text = (email.textBody ?? []).map((p) => (p.partId ? email.bodyValues?.[p.partId]?.value ?? '' : '')).join('\n')
    // A plain part that is really HTML (core/html.ts looksLikeHtml) is shown as HTML.
    if (looksLikeHtml(text)) return prepareHtml(text, cids, remote)
    return prepareText(text || email.preview)
  }, [email, cids, remote])

  // Fill the frame once its (empty, script-free) page has loaded, and
  // again when the body changes; then keep its height to the content.
  useEffect(() => {
    const el = ref.current
    if (!el) return
    let resize: ResizeObserver | null = null
    let stopLinks: (() => void) | null = null
    let lastWidth = 0
    const fit = () => {
      const doc = el.contentDocument
      if (!doc?.body) return
      const root = doc.documentElement
      const available = el.clientWidth
      // Hidden (a phone showing the list): nothing to measure.
      if (available === 0) return
      if (available !== lastWidth) {
        // The zoom is worked out only when the width changes: changing it
        // resizes the body, which would fire the observer again.
        lastWidth = available
        root.style.zoom = ''
        const needed = Math.max(doc.body.scrollWidth, root.scrollWidth)
        root.style.zoom = needed > available + 4 ? String(Math.max(0.4, available / needed)) : ''
      }
      // body.scrollHeight is the content alone (documentElement's is never
      // less than the frame's own height, so it could only grow).
      const next = Math.ceil(doc.body.scrollHeight * Number(root.style.zoom || 1)) + 2
      setHeight((h) => (Math.abs(next - h) > 1 ? next : h))
    }
    const fill = () => {
      const doc = el.contentDocument
      if (!doc?.body || doc.URL === 'about:blank') return
      fillFrame(doc, body, theme())
      // A mailto: link in the message opens the composer here (in a new
      // tab with Ctrl or the middle button), never the system's mail
      // program: the frame is a document of its own, so the shell's
      // listener does not hear it. WebKit runs no listener in a frame
      // without scripts, so each such link also points at the composer's
      // address for the whole tab, which it follows there instead.
      for (const a of doc.querySelectorAll<HTMLAnchorElement>('a[href]')) {
        const href = a.getAttribute('href')!.trim()
        if (!/^mailto:/i.test(href)) continue
        a.dataset.mailto = href
        a.setAttribute('href', composeHref(href))
        a.setAttribute('target', '_top')
      }
      stopLinks?.()
      stopLinks = followMailtoLinks(doc, (link, newTab) => (newTab ? openMailto(link, true) : void composeFromMailto(link)))
      resize?.disconnect()
      lastWidth = 0
      fit()
      resize = new ResizeObserver(fit)
      resize.observe(doc.body)
      resize.observe(el)
      // Pictures arrive later and change the height.
      doc.querySelectorAll('img').forEach((img) => img.addEventListener('load', fit, { once: true }))
    }
    fill()
    el.addEventListener('load', fill)
    return () => {
      el.removeEventListener('load', fill)
      resize?.disconnect()
      stopLinks?.()
    }
  }, [body, remote])

  return (
    <div className={`mail-frame${body.designed ? ' designed' : ''}`}>
      {body.hasRemote && !remote && (
        <div className="mail-frame-remote">
          <Icon name="imageOff" size={16} />
          <span>Images hidden</span>
          <button type="button" className="btn btn-ghost" onClick={() => setRemote(true)}>Show</button>
        </div>
      )}
      {/* A new frame for "Show images" rather than a new address in the old
          one: changing a frame's address adds to the tab's history, and
          Back would then step the frame back instead of leaving the mail. */}
      <iframe key={remote ? 'remote' : 'local'} ref={ref} title="Message" src={remote ? '/mail-frame?remote=1' : '/mail-frame'}
        sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox allow-top-navigation-by-user-activation" referrerPolicy="no-referrer" style={{ height }} />
    </div>
  )
}
