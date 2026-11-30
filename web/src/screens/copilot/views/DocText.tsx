// A document's text on a confirmation card (the file write_document or
// save_answer will write, a note page, a card's description): the
// server marks such a field (ActionField.markdown, from the tool's
// MarkdownFields) and the card draws it here, through Hearth's one
// Markdown renderer, so the person reads the document as it will look
// rather than its markup. Compact (headings a step above the text, not
// page headings) and clipped to a few lines with Show all, so a long
// document does not push Confirm off the screen.
//
// Its own chunk, loaded the first time a card with document text is
// drawn (Confirm.tsx), never with the panel; it imports nothing of
// Confirm or Step (registry.ts says why).
import { useLayoutEffect, useRef, useState } from 'react'
import { Markdown } from '../../../ui/markdown'
import { Button } from '../../../ui/ui'
import './doc.css'

/** DocText is one field's Markdown, clipped until Show all. */
export default function DocText({ text }: { text: string }) {
  const box = useRef<HTMLDivElement>(null)
  const [open, setOpen] = useState(false)
  // clipped: the text is taller than the clip, so Show all is offered.
  const [clipped, setClipped] = useState(false)
  useLayoutEffect(() => {
    const el = box.current
    if (el && !open) setClipped(el.scrollHeight > el.clientHeight + 1)
  }, [text, open])
  return (
    <>
      <div ref={box} className={open || !clipped ? 'cp-doc' : 'cp-doc cp-doc-clip'} data-open={open || undefined}>
        <Markdown className="cp-doc-md" text={text} />
      </div>
      {(clipped || open) && (
        <Button kind="ghost" className="cp-doc-more" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? 'Show less' : 'Show all'}
        </Button>
      )}
    </>
  )
}
