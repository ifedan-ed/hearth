// The line in a chat that says who changed how long its messages stay. Its
// own chunk, fetched when a chat shows one.
import { Icon } from '../../ui/icons'
import { after } from './after'

export default function ExpiryLine({ who, secs }: { who: string | undefined; secs?: number }) {
  return (
    <div className="talk-notice" role="note" data-anchor>
      <Icon name="clock" size={14} />{`${who} set messages to ${secs ? `expire after ${after(secs)}` : 'never expire'}`}
    </div>
  )
}
