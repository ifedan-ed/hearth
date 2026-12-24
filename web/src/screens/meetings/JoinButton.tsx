// The way into a meeting: Start for its organiser until it is due, Join
// from then on and for everyone else, in a tab of its own so the call does
// not take this list's place. One that cannot be joined says how it stands.
import { Icon } from '../../ui/icons'
import { Badge } from '../../ui/ui'
import { address, type Meeting } from './mapi'

const states: Partial<Record<NonNullable<Meeting['state']>, string>> = {
  preparing: 'Being prepared', failed: 'Not set up', uncertain: 'Not confirmed', unavailable: 'Not available', ended: 'Ended',
}

export function JoinButton({ m, primary }: { m: Meeting; primary?: boolean }) {
  if (m.state !== 'open') return <Badge tone={m.state === 'preparing' || m.state === 'ended' ? 'neutral' : 'warn'}>{states[m.state]}</Badge>
  const word = m.organising && m.token && !m.now ? 'Start' : 'Join'
  return (
    <a className={`btn ${primary ? 'btn-primary' : 'btn-secondary'} mtg-join`} href={address(m)} target="_blank" rel="noopener" aria-label={`${word} ${m.title}`}>
      <Icon name="video" size={18} /><span>{word}</span>
    </a>
  )
}
