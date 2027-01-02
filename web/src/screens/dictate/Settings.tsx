// Dictate's settings sections: a person's spoken language and speech
// model (Settings, Dictate) and the admins' default model
// (Administration, Dictate). The models are those LiteLLM offers for
// speech to text (internal/dictate).
import { useRef } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { setDictateSettings, type Dictation } from '../../ui/dictate/settings'
import { ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow, NotSetUp } from '../../ui/waiting'
import './settings.css'

type Models = Schemas['DictateModelsOutputBody']

/** Personal is a person's language and model. */
export function Personal() {
  const mine = useData(() => api<Dictation>('GET', '/me/dictate'))
  const models = useData(() => api<Models>('GET', '/dictate/models'))
  useUsable(mine.data !== null)
  // The choice shows at once, so a second one made before the answer
  // carries the first too; only the last answer is taken.
  const last = useRef(0)
  const save = useAction(async (patch: Partial<Dictation>) => {
    const d = { ...mine.data!, ...patch }
    const n = ++last.current
    mine.setData(d)
    try {
      const next = await api<Dictation>('PUT', '/me/dictate', { model: d.model, language: d.language })
      if (n !== last.current) return
      mine.setData(next)
      setDictateSettings(next)
    } catch (e) {
      void mine.reload()
      throw e
    }
  })
  const d = mine.data
  if (mine.error) return <NotNow error={mine.error} retry={mine.reload} />
  if (!d) return <Loading />
  if (!d.enabled) return <p className="muted">Dictate is not set up on this server.</p>
  return (
    <div className="stack dictate-settings">
      <label className="setting">
        <span className="setting-label"><strong>Language</strong></span>
        <select value={d.language} onChange={(e) => void save.run({ language: e.target.value })}>
          {d.languages.map((l) => <option key={l.code} value={l.code}>{l.name}</option>)}
        </select>
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Speech model</strong></span>
        <select value={d.model} onChange={(e) => void save.run({ model: e.target.value })}>
          <option value="instance">Default ({d.defaultModel})</option>
          {(models.data?.models ?? (d.model === 'instance' ? [] : [d.model])).map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      <ErrorText error={save.error || models.error} />
    </div>
  )
}

/** Admin is the model everyone uses unless they chose another. */
export function Admin() {
  const { data, setData, error, reload } = useData(() => api<Schemas['AdminModel']>('GET', '/admin/dictate'))
  useUsable(data !== null || error !== null)
  const save = useAction(async (model: string) => {
    setData(await api<Schemas['AdminModel']>('PUT', '/admin/dictate', { model }))
    toast('Saved')
  })
  if (error instanceof ApiError && error.code === 'dictate_off') return <NotSetUp text="Dictate is not set up on this server" settings="LITELLM_URL, LITELLM_KEY_FILE" />
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack dictate-settings">
      <label className="setting">
        <span className="setting-label"><strong>Default speech model</strong></span>
        <select value={data.model} onChange={(e) => void save.run(e.target.value)}>
          {!data.models.includes(data.model) && <option value={data.model}>{data.model} (not offered)</option>}
          {data.models.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      <ErrorText error={save.error} />
    </div>
  )
}
