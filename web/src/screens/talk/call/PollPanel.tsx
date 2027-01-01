// A call's polls beside it (polls.ts): a host's form for a new one, and the
// room's polls, newest first, to vote in, with the votes coming in for the
// host who asked and the results for everyone once it is closed. A panel as
// the breakout rooms' (extras.css). Its own chunk, loaded when it is opened.
import { useEffect, useState, useSyncExternalStore, type FormEvent } from 'react'
import { Button, ErrorText, Field, IconButton, useAction } from '../../../ui/ui'
import * as polls from './polls'
import './polls.css'

export default function PollPanel({ host, onClose }: { host: boolean; onClose: () => void }) {
  const { polls: list } = useSyncExternalStore(polls.subscribe, polls.getPolls)
  const [asking, setAsking] = useState(host && !list.length)
  useEffect(() => {
    polls.setOpen(true)
    return () => polls.setOpen(false)
  }, [])
  return (
    <section className="call-panel" aria-label="Polls" data-surface="panel">
      <header className="call-panel-head">
        <h2>Polls</h2>
        <IconButton icon="x" label="Close" onClick={onClose} />
      </header>
      <div className="call-panel-body">
        {asking ? <Ask onDone={() => setAsking(false)} />
          : host && <div className="actions"><Button icon="plus" onClick={() => setAsking(true)}>New poll</Button></div>}
        {!asking && [...list].reverse().map((p) => <One key={p.id} p={p} />)}
      </div>
    </section>
  )
}

function Ask({ onDone }: { onDone: () => void }) {
  const [q, setQ] = useState('')
  const [choices, setChoices] = useState(['', ''])
  const [multi, setMulti] = useState(false)
  const [anon, setAnon] = useState(false)
  const act = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await polls.ask(q, choices, multi, anon)
    onDone()
  })
  return (
    <form className="stack" onSubmit={(e) => void act.run(e)}>
      <Field label="Question" required maxLength={polls.MAX_QUESTION} value={q} onChange={(e) => setQ(e.target.value)} />
      {choices.map((c, i) => (
        <Field key={i} label={`Choice ${i + 1}`} maxLength={polls.MAX_CHOICE} value={c} onChange={(e) => setChoices(choices.map((x, j) => (j === i ? e.target.value : x)))} />
      ))}
      {choices.length < polls.MAX_CHOICES && <div><Button type="button" icon="plus" onClick={() => setChoices([...choices, ''])}>Add a choice</Button></div>}
      <div>
        <label className="call-poll-choice"><input type="checkbox" checked={multi} onChange={(e) => setMulti(e.target.checked)} /> People may pick several</label>
        <label className="call-poll-choice"><input type="checkbox" checked={anon} onChange={(e) => setAnon(e.target.checked)} /> Anonymous</label>
      </div>
      <ErrorText error={act.error} />
      <div className="actions">
        <Button type="button" onClick={onDone}>Cancel</Button>
        <Button kind="primary" type="submit" busy={act.busy} disabled={!q.trim() || choices.filter((c) => c.trim()).length < 2}>Ask</Button>
      </div>
    </form>
  )
}

function One({ p }: { p: polls.Poll }) {
  const [pick, setPick] = useState(p.pick)
  const act = useAction((f: () => Promise<unknown>) => f())
  const away = !p.closed && !polls.reachable(p)
  const same = pick.length === p.pick.length && pick.every((i) => p.pick.includes(i))
  const choose = (i: number) => setPick(!p.multi ? [i] : pick.includes(i) ? pick.filter((x) => x !== i) : [...pick, i])
  return (
    <article className="call-poll" aria-label={`Poll: ${p.q}`}>
      <h3>{p.q}</h3>
      <p>{[p.closed ? 'Closed' : p.mine ? 'You asked' : `Asked by ${p.byName || 'a host'}`, p.multi && 'Pick one or more', p.anon && 'Anonymous'].filter(Boolean).join(', ')}</p>
      {!p.closed && (
        <fieldset disabled={away}>
          <legend className="sr-only">{p.q}</legend>
          {p.choices.map((c, i) => (
            <label key={i} className="call-poll-choice">
              <input type={p.multi ? 'checkbox' : 'radio'} name={p.id} checked={pick.includes(i)} onChange={() => choose(i)} /> <span>{c}</span>
            </label>
          ))}
        </fieldset>
      )}
      {(p.closed || p.mine) && <>
        <ul>
          {p.choices.map((c, i) => (
            <li key={i}>
              <span className="call-poll-line"><span>{c}</span><span>{p.counts[i]} ({polls.share(p, i)}%)</span></span>
              <meter min={0} max={100} value={polls.share(p, i)} aria-hidden="true" />
              {!!p.names[i]?.length && <span className="call-poll-names">{p.names[i].join(', ')}</span>}
            </li>
          ))}
        </ul>
        <p>{polls.votersOf(p)}</p>
      </>}
      {away && <p>You can vote when {p.byName || 'the host who asked'} is back in this room.</p>}
      <ErrorText error={act.error} />
      {!p.closed && (
        <div className="actions">
          {p.mine && <Button busy={act.busy} onClick={() => void act.run(() => polls.close(p))}>Close and share results</Button>}
          <Button kind="primary" disabled={away || !pick.length || same} onClick={() => void act.run(() => polls.vote(p, pick))}>{p.pick.length ? same ? 'Voted' : 'Change vote' : 'Vote'}</Button>
        </div>
      )}
    </article>
  )
}
