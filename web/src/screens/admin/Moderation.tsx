// Comment moderation (Administration, Spaces): comments under Spaces'
// pages, tuned
// like a spam filter (internal/moderation): on or off, the model (a
// LiteLLM chat model, the instance's default unless chosen; Together's
// are not offered), each category's allow and block thresholds, and what
// a comment does while the model is down. Below, every comment held for
// review, to approve or reject.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useRows } from '../../ui/find'
import { Button, Empty, ErrorText, Loading, Switch, toast, useAction } from '../../ui/ui'
import { NotNow, NotSetUp, Waiting } from '../../ui/waiting'
import { HeldRow, type HeldComment } from '../spaces/held'
import '../settings/settings.css'
import './moderation.css'

type View = Schemas['ModerationView']
type Settings = Schemas['ModerationSettings']

const names: Record<string, string> = { abuse: 'Abuse', spam: 'Spam', sexual: 'Sexual', violence: 'Violence', self_harm: 'Self-harm' }

export function Moderation() {
  const { data, setData, error, reload } = useData(() => api<View>('GET', '/admin/moderation'))
  const held = useData(() => api<{ comments: HeldComment[] }>('GET', '/admin/comments/held'))
  const pages = useRows(held.data?.comments, () => '', '', { name: 'held' })
  const [form, setForm] = useState<Settings | null>(null)
  useEffect(() => { if (data) setForm({ enabled: data.enabled, model: data.model, thresholds: data.thresholds, ifDown: data.ifDown }) }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    setData(await api<View>('PUT', '/admin/moderation', form))
    toast('Saved')
  })
  const head = <h2 className="section-title">Comment moderation</h2>
  if (error) return <section className="stack">{head}<NotNow error={error} retry={reload} /></section>
  if (!data || !form) return <Loading />
  const set = (patch: Partial<Settings>) => setForm({ ...form, ...patch })
  const setThreshold = (i: number, key: 'allow' | 'block', v: number) =>
    set({ thresholds: form.thresholds.map((t, j) => (j === i ? { ...t, [key]: v } : t)) })
  const models = data.model && !data.models.includes(data.model) ? [data.model, ...data.models] : data.models
  return (
    <section className="stack" aria-label="Comment moderation">
      {head}
      <form className="stack mod-settings" onSubmit={(e) => void save.run(e)}>
        {!data.possible && <NotSetUp text="No model proxy (LiteLLM) is set up on this server" settings="LITELLM_URL, LITELLM_KEY_FILE" />}
        <div className="setting">
          <span className="setting-label"><strong>Moderate comments</strong></span>
          <Switch label="Moderate comments" checked={form.enabled} onChange={(on) => set({ enabled: on })} />
        </div>
        <label className="setting">
          <span className="setting-label"><strong>Model</strong></span>
          <select value={form.model} onChange={(e) => set({ model: e.target.value })}>
            <option value="">Default chat model</option>
            {models.map((m) => <option key={m} value={m}>{m}</option>)}
          </select>
        </label>
        <label className="setting">
          <span className="setting-label"><strong>If the model is down</strong></span>
          <select value={form.ifDown} onChange={(e) => set({ ifDown: e.target.value as Settings['ifDown'] })}>
            <option value="hold">Hold for review</option>
            <option value="post">Post</option>
          </select>
        </label>
        <table className="mod-thresholds">
          <thead><tr><th scope="col">Category</th><th scope="col">Allow below</th><th scope="col">Block from</th></tr></thead>
          <tbody>
            {form.thresholds.map((t, i) => (
              <tr key={t.category}>
                <th scope="row">{names[t.category] ?? t.category}</th>
                <td><div className="field"><input type="number" min={0} max={1} step={0.05} aria-label={`${names[t.category]} allow`} value={t.allow} onChange={(e) => setThreshold(i, 'allow', Number(e.target.value))} /></div></td>
                <td><div className="field"><input type="number" min={0} max={1} step={0.05} aria-label={`${names[t.category]} block`} value={t.block} onChange={(e) => setThreshold(i, 'block', Number(e.target.value))} /></div></td>
              </tr>
            ))}
          </tbody>
        </table>
        <ErrorText error={save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
      </form>
      <h3>Held comments</h3>
      {held.data === null ? <Waiting error={held.error} retry={held.reload} /> : held.data.comments.length === 0
        ? <Empty icon="comment" text="Nothing held" />
        : pages.rows.map((c) => <HeldRow key={c.id} c={c} api="/admin/comments" onChanged={() => void held.reload()} />)}
      {pages.pager}
    </section>
  )
}
