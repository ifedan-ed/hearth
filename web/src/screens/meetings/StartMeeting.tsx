// Meet now: a name to find the meeting by later, and the service to hold
// it with, one of those the person may use. The meeting opens in a tab of
// its own, on its page (which waits for a service still preparing it).
import { useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { Button, Dialog, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { useConferences } from '../shared/ConferenceChoices'
import { address, mapi, services } from './mapi'

// The service used last is offered first the next time, on this device.
const LAST = 'hearth-meet-with'

export function StartMeeting({ onClose, onStarted }: { onClose: () => void; onStarted: () => void }) {
  const user = currentBoot()?.user
  const usual = `${user?.displayName || user?.username || 'My'}’s meeting`
  const [title, setTitle] = useState(usual)
  const [picked, setPicked] = useState(() => localStorage.getItem(LAST) ?? '')
  const conferences = useConferences('')
  const list = services(conferences.options)
  // The one used last may still be on its way: nothing else is offered in
  // its place before the list is whole.
  const waiting = conferences.loading && !list.some((s) => s.value === picked)
  const service = list.find((s) => s.value === picked)?.value ?? list[0]?.value ?? ''
  const start = useAction(async () => {
    // Opened in the press itself: a browser refuses a tab opened after
    // an answer has been waited for.
    const tab = window.open('', '_blank')
    try {
      const m = await mapi.start({ title: title.trim() || usual, service })
      localStorage.setItem(LAST, service)
      const to = address(m)
      if (tab) tab.location.replace(to)
      else location.assign(to)
      onStarted()
    } catch (e) {
      tab?.close()
      throw e
    }
  })
  return (
    <Dialog open title="Meet now" onClose={onClose}>
      {waiting ? <Loading /> : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void start.run() }}>
          <Field label="Name" value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
          <div className="field">
            <label htmlFor="mtg-with">Meet with</label>
            {list.length ? (
              <select id="mtg-with" value={service} onChange={(e) => setPicked(e.target.value)}>
                {list.map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
              </select>
            ) : <span id="mtg-with" className="field-value">No meeting service is ready</span>}
          </div>
          <ErrorText error={start.error} />
          <div className="actions">
            {conferences.options.some((o) => o.disabled) && <a className="btn btn-ghost" href="/settings/meetings">Meeting accounts</a>}
            <Button type="submit" kind="primary" icon="video" busy={start.busy} disabled={!service}>Start</Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}
