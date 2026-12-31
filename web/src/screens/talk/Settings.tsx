// Settings, Talk: what others see of the person's presence, and whether
// opening their messages with Hearth's sign-in needs two-factor (shown only
// to someone who has a second factor). Nothing here mentions keys beyond
// that one choice.
import { api, type Schemas } from '../../api/client'
import { useState } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { ErrorText, Loading, Switch, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { previewsOn, setPreviews } from './links'

type Switches = Schemas['TalkSwitches']

export default function TalkSettings({ boot }: ScreenProps) {
  const list = useData(() => api<Schemas['TalkList']>('GET', '/talk/rooms?keysAfter=0'))
  useUsable(list.data !== null || list.error !== null)
  const save = useAction(async (next: Switches) => {
    const me = await api<Schemas['TalkMe']>('PUT', '/talk/settings', next)
    list.setData({ ...list.data!, me })
  })
  const [cards, setCards] = useState(previewsOn)
  if (list.error) return <NotNow error={list.error} retry={list.reload} />
  if (!list.data) return <Loading />
  const me = list.data.me
  const sw = me.switches
  const row = (key: keyof Switches, label: string) => (
    <div className="setting" key={key}>
      <div className="setting-label"><span><strong>{label}</strong></span></div>
      <Switch checked={sw[key]} label={label} disabled={!me.ready || save.busy} onChange={(v) => void save.run({ ...sw, [key]: v })} />
    </div>
  )
  return (
    <div className="stack">
      {row('online', 'Online status')}
      {row('lastSeen', 'Last seen')}
      {row('typing', 'Typing')}
      {boot.user?.twoFactor && me.sealedCopy && row('requireTwoFactor', 'Require two-factor to open messages')}
      {/* This browser's, as the apps' own switch is the phone's. */}
      <div className="setting" style={{ flexWrap: 'nowrap' }}>
        <div className="setting-label"><span><strong>Link previews</strong><br /><span className="muted">In Standard chats</span></span></div>
        <Switch checked={cards} label="Link previews" onChange={(v) => { setPreviews(v); setCards(v) }} />
      </div>
      <ErrorText error={save.error} />
    </div>
  )
}
