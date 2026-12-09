// The PDF workspace's tool row on a phone (Maintainer, 2026-11-30: the row of
// every tool scrolled sideways and ran off the screen): the few main tools
// in one row that always fits (Select, Edit text, Annotate, Sign, Pages),
// Save as the row's primary action, and everything else under More (⋯).
// Annotate holds the drawing tools (Highlight, Draw, Text box, Stamp,
// Comment). The menus are popovers under the row, inside the toolbar, so
// a tool is found by its label in the toolbar either way.
import { useEffect, useState, type ReactNode } from 'react'
import { useBackCloses } from '../../lib/viewport'
import { Icon, type IconName } from '../../ui/icons'

// An item is one tool: a button in the row, or in a menu. pressed marks
// the tool (or panel) that is on.
// off: the props that switch the tool off when the PDF's own security
// settings refuse it (Workspace's off()): a press then says why instead
// of running it.
export type PhoneItem = { label: string; icon: IconName; pressed?: boolean; disabled?: boolean; off?: object; run: () => void }

type Props = {
  // The row's tools before Annotate and after it.
  before: PhoneItem[]
  after: PhoneItem[]
  // annotate: the drawing tools (none when the file cannot be changed).
  annotate: PhoneItem[]
  more: PhoneItem[]
  // moreExtra: controls that are not one press (the page number, zoom),
  // at the head of More.
  moreExtra: ReactNode
  // end: what stands at the row's end (a badge, Save).
  end: ReactNode
}

export function PhoneTools({ before, after, annotate, more, moreExtra, end }: Props) {
  const [open, setOpen] = useState<'annotate' | 'more' | null>(null)
  const close = () => setOpen(null)
  // A phone's back closes a menu, as every overlay's does.
  useBackCloses(open !== null, close)
  useEffect(() => {
    if (!open) return
    const k = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(null) }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [open])
  const on = annotate.find((a) => a.pressed)
  const row = (it: PhoneItem) => (
    <button key={it.label} type="button" className="pdf-tool" aria-pressed={!!it.pressed} title={it.label} aria-label={it.label} disabled={it.disabled} onClick={() => { close(); it.run() }} {...it.off}>
      <Icon name={it.icon} size={20} />
    </button>
  )
  const item = (it: PhoneItem) => (
    <button key={it.label} type="button" className="pdf-pop-item" aria-pressed={it.pressed === undefined ? undefined : it.pressed} disabled={it.disabled}
      onClick={() => { close(); it.run() }} {...it.off}>
      <Icon name={it.icon} size={20} /><span>{it.label}</span>
    </button>
  )
  const toggle = (which: 'annotate' | 'more') => setOpen(open === which ? null : which)
  return (
    <div className="pdf-tools pdf-tools-phone" role="toolbar" aria-label="PDF tools">
      {before.map(row)}
      {annotate.length > 0 && (
        <button type="button" className="pdf-tool" aria-label="Annotate" title="Annotate" aria-pressed={!!on || open === 'annotate'} aria-expanded={open === 'annotate'}
          onClick={() => toggle('annotate')}>
          <Icon name={on?.icon ?? 'highlight'} size={20} />
        </button>
      )}
      {after.map(row)}
      <span className="pdf-spacer" />
      <button type="button" className="pdf-tool" aria-label="More" title="More" aria-expanded={open === 'more'} aria-pressed={open === 'more'} onClick={() => toggle('more')}>
        <Icon name="more" size={20} />
      </button>
      {end}
      {open && (
        <>
          <div className="menu-scrim" onClick={close} />
          <div className="pdf-pop" role="group" aria-label={open === 'annotate' ? 'Annotate' : 'More'} data-surface="menu">
            {open === 'more' && moreExtra && <div className="pdf-pop-extra">{moreExtra}</div>}
            {(open === 'annotate' ? annotate : more).map(item)}
          </div>
        </>
      )}
    </div>
  )
}
