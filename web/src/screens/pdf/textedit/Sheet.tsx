// The phone's way to edit a block (Maintainer: editing is best on a computer,
// but it must work on a phone): a tap on a block opens its text in a
// sheet at the bottom of the screen, kept above the on-screen keyboard;
// the page above still shows the draft as the engine lays it out. The
// field's text is 16 px, so the browser does not zoom in on focus.
import { useEffect, useRef, useState } from 'react'
import { Button } from '../../../ui/ui'
import { Notes } from './TextLayer'

type Props = {
  text: string
  // Where the person tapped, in the text: the caret starts there.
  at: number
  page: number
  saving: boolean
  missing: string
  // Those of missing the block's regular face has: offered in it.
  plain: string
  running: boolean
  canShrink: boolean
  notice: string | null
  onChange: (text: string) => void
  onSimilar: () => void
  onRegular: () => void
  onRemove: () => void
  onShrink: () => void
  onKeep: () => void
  onCancel: () => void
  onDone: () => void
}

export function EditSheet({ text, at, page, saving, missing, plain, running, canShrink, notice, onChange, onSimilar, onRegular, onRemove, onShrink, onKeep, onCancel, onDone }: Props) {
  const field = useRef<HTMLTextAreaElement>(null)
  // How far the keyboard covers the bottom of the window.
  const [lift, setLift] = useState(0)
  useEffect(() => {
    const vv = window.visualViewport
    if (!vv) return
    const f = () => setLift(Math.max(0, innerHeight - vv.height - vv.offsetTop))
    f()
    vv.addEventListener('resize', f)
    vv.addEventListener('scroll', f)
    return () => { vv.removeEventListener('resize', f); vv.removeEventListener('scroll', f) }
  }, [])
  // The caret where the person tapped, with that part of the text in view.
  useEffect(() => {
    const f = field.current
    if (!f) return
    f.focus({ preventScroll: true })
    f.setSelectionRange(at, at)
    f.scrollTop = Math.max(0, (f.scrollHeight * at) / Math.max(1, text.length) - f.clientHeight / 2)
  }, [])
  return (
    <div className="pdf-te-sheet" role="dialog" aria-label={`Text on page ${page}`} style={{ bottom: lift }}>
      <textarea ref={field} className="pdf-te-sheet-field" aria-label="Text" value={text} readOnly={saving} rows={5}
        onChange={(e) => onChange(e.target.value)} />
      {(missing || running || notice) && (
        <div className="pdf-te-sheet-notes" role="status">
          <Notes missing={missing} plain={plain} running={running} canShrink={canShrink} notice={notice} onSimilar={onSimilar} onRegular={onRegular} onRemove={onRemove} onShrink={onShrink} onKeep={onKeep} />
        </div>
      )}
      <div className="pdf-te-sheet-actions">
        <Button kind="ghost" onClick={onCancel} disabled={saving}>Cancel</Button>
        <Button kind="primary" onClick={onDone} busy={saving}>Done</Button>
      </div>
    </div>
  )
}
