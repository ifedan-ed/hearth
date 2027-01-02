// Bars of an open chat that are there only when used: the field of Find in
// chat, under the header; the message a reply quotes, over its words; the
// chip of an AI picture being made for the chat and the bar of its
// scheduled messages, over the composer. Their own chunk.
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import type { usePicture } from './pictureJobs'
import { warm, type Quote } from './Talk'
import './bars.css'

const loadLater = () => import('./later-ui')

export function FindBar({ value, onChange }: { value: string; onChange: (v: string | null) => void }) {
  return (
    <div className="talk-find" data-ring-above>
      <div className="search-field">
        <Icon name="search" size={18} />
        <input type="search" autoFocus placeholder="Find in chat" aria-label="Find in chat" value={value} onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => e.key === 'Escape' && onChange(null)} />
      </div>
    </div>
  )
}

export function ScheduledBar({ n, onClick }: { n: number; onClick: () => void }) {
  return (
    <button type="button" className="talk-scheduled-bar" onPointerEnter={warm(loadLater)} onFocus={warm(loadLater)} onClick={onClick}>
      <Icon name="scheduled" size={16} /><span>{n === 1 ? '1 scheduled message' : `${n} scheduled messages`}</span>
    </button>
  )
}

export function PictureChip({ state, onClick }: { state: NonNullable<ReturnType<typeof usePicture>>['state']; onClick: () => void }) {
  return (
    <button type="button" className="talk-scheduled-bar talk-picture-chip" onClick={onClick}>
      {state === 'making' ? <span className="talk-chip-spin" aria-hidden /> : <Icon name="sparkles" size={16} />}
      {state === 'making' ? 'Making picture' : state === 'made' ? 'Picture ready' : 'Picture not made'}
    </button>
  )
}

export function QuoteBar({ quote, onCancel }: { quote: Quote; onCancel?: () => void }) {
  return (
    <div className="talk-quote-bar">
      <span className="talk-quote"><span className="talk-quote-from">{quote.from}</span><span className="talk-quote-text">{quote.text}</span></span>
      <IconButton icon="x" label="Cancel reply" type="button" onClick={onCancel} />
    </div>
  )
}
