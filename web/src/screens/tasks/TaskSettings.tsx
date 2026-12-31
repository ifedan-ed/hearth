// Settings, Tasks: the list a task goes to when none is named (quick add
// from Today and Upcoming, the Copilot's new tasks). The Inbox unless
// another is chosen; a chosen list that is gone, or that one may no longer
// add to, falls back to the Inbox on the server.
import { useCallback, useEffect, useState } from 'react'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { tapi, type TaskSettings as Settings } from './tapi'
import type { Collection } from '../pim/collections'

export function TaskSettings() {
  const [lists, setLists] = useState<Collection[] | null>(null)
  const [set, setSet] = useState<Settings | null>(null)
  const [choice, setChoice] = useState(0)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(() => Promise.all([tapi.lists(), tapi.settings()]).then(([l, s]) => {
    setLists(l)
    setSet(s)
    setChoice(s.chosen)
    setError(null)
  }, setError), [])
  useEffect(() => { void load() }, [load])
  useUsable(lists !== null || error !== null)
  const save = useAction(async () => {
    setSet(await tapi.setDefault(choice))
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={load} />
  if (!lists || !set) return <Loading />
  const inbox = lists.find((l) => l.id === set.inbox)
  const others = lists.filter((l) => l.writable && l.id !== set.inbox && l.components.includes('VTODO'))
  return (
    <form className="stack narrow" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
      <div className="field">
        <label htmlFor="task-default">Default list</label>
        <select id="task-default" value={choice} onChange={(e) => setChoice(Number(e.target.value))}>
          <option value={0}>{inbox?.name ?? 'Inbox'}</option>
          {others.map((l) => <option key={l.id} value={l.id}>{l.name}{l.owned ? '' : ` (${l.owner})`}</option>)}
        </select>
      </div>
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
    </form>
  )
}
