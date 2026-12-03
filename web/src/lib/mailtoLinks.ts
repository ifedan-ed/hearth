// mailto: links anywhere in Hearth open Hearth's own composer: a mail's
// body, a contact, a file's preview, Talk, Spaces, Notes, the Copilot's
// answers. The shell listens on the document while the person has Mail
// (followInApp) and sends a click on such a link to
// /mail/compose?uri=<link>, where Mail reads the whole link
// (screens/mail/core/mailto.ts); the browser's handler for mailto: (Mail
// settings, Email links) opens the same address from other programs.
// Kept small and apart from Mail's code: it is on the first page.
import { navigate } from './router'

/** The composer's address for a mailto: link. */
export const composeHref = (link: string) => `/mail/compose?uri=${encodeURIComponent(link)}`

// Whether the composer is there to open (the person has Mail).
let composerThere = false

/**
 * Open the composer for a link: here, or in a new tab (Ctrl, Cmd or
 * Shift, or the middle button). Without Mail the browser has the link.
 */
export function openMailto(link: string, newTab = false) {
  if (!composerThere) location.href = link
  else if (newTab) window.open(composeHref(link), '_blank', 'noopener')
  else navigate(composeHref(link))
}

/**
 * Follow mailto: links clicked in `doc` with `open`: a plain or
 * middle-button click on a link, not one a screen handled itself
 * (defaultPrevented) and not one in text being edited, whose links are
 * for editing. Returns the function that stops it.
 */
export function followMailtoLinks(doc: Document, open: (link: string, newTab: boolean) => void = openMailto): () => void {
  const on = (e: MouseEvent) => {
    // The target may be a node of a frame's document (a mail's body),
    // from another window: no instanceof here.
    const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLElement | null | undefined
    // A mail's body keeps the link in data-mailto (screens/mail/Frame.tsx).
    const href = (a?.getAttribute('data-mailto') ?? a?.getAttribute('href'))?.trim() ?? ''
    if (!/^mailto:/i.test(href) || e.defaultPrevented || e.button > 1 || a!.isContentEditable) return
    e.preventDefault()
    open(href, e.button === 1 || e.ctrlKey || e.metaKey || e.shiftKey)
  }
  doc.addEventListener('click', on)
  doc.addEventListener('auxclick', on)
  return () => {
    doc.removeEventListener('click', on)
    doc.removeEventListener('auxclick', on)
  }
}

/**
 * The shell's listener, for a person who has Mail. The shell lasts as
 * long as the page (signing out loads another), so the composer stays
 * there once set.
 */
export function followInApp(): () => void {
  composerThere = true
  return followMailtoLinks(document)
}
