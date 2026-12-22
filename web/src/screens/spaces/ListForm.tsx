// A list's form (forms are part of lists): the list's name and
// introduction, the questions the form asks, and its thank-you once sent.
// Anyone who may add items answers it; with "only their own items" they
// see just their own answers in the list.
import { useMemo, useState } from 'react'
import { api, ApiError } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Empty, Loading, useAction } from '../../ui/ui'
import { ValuesForm } from '../tables/columns'
import { listHref, type FormView } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'
import { NotNow, refused, steady } from './steady'
import './list.css'

export default function ListForm({ ctx, listId }: { ctx: SpaceCtx; listId: number }) {
  const { data, error, reload } = useData(() => steady(() => api<FormView>('GET', `/spaces/${ctx.space.id}/lists/${listId}/form`)), [ctx.space.id, listId])
  // round changes after each answer, so the next one starts empty.
  const [round, setRound] = useState(0)
  const [sent, setSent] = useState(false)
  // A stable empty answer per round (ValuesForm restarts when it changes).
  const empty = useMemo<Record<string, unknown>>(() => ({}), [round])
  useUsable(data !== null || !!error)
  const submit = useAction(async (values: Record<string, unknown>) => {
    await api('POST', `/spaces/${ctx.space.id}/lists/${listId}/items`, { data: values })
    setSent(true)
  })
  if (error && !refused(error)) return <SpacePage title="Form"><NotNow retry={reload} /></SpacePage>
  if (error) {
    const gone = error instanceof ApiError && error.status === 404
    return <SpacePage title="Form"><Empty icon="form" text={gone ? 'This form does not exist or is not shared with you' : 'The form could not be opened'} /></SpacePage>
  }
  if (!data) return <Loading />
  const { list } = data
  return (
    <SpacePage title={list.title} actions={<Link href={listHref(ctx.space.slug, listId)} className="btn btn-secondary"><span>Answers</span></Link>}>
      <div className="list-form">
        {sent ? (
          <div className="list-form-done" role="status">
            <p>{list.form.thanks || 'Thank you'}</p>
            <Button kind="primary" onClick={() => { setSent(false); setRound((r) => r + 1) }}>Submit another</Button>
          </div>
        ) : !data.canAdd ? <Empty icon="form" text="This form takes no answers from you" /> : (
          <ValuesForm key={round} columns={data.columns} values={empty} lookupItems={data.lookups} submitLabel="Submit"
            busy={submit.busy} error={submit.error} onSubmit={(v) => void submit.run(v)}
            intro={list.form.intro ? <p className="list-form-intro">{list.form.intro}</p> : undefined} />
        )}
      </div>
    </SpacePage>
  )
}
