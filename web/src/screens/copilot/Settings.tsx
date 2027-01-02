// The Copilot's settings: a person's choices within what the admins
// allow (Settings, Copilot), and the admins' switches, default model,
// the models people may choose besides it (Administration, Copilot), which the
// Office editor's AI Tools share (a person's own model comes first in
// both); and the
// deployment's limits on each tool (none until an admin sets one); the
// web search tool and the image model, each off until chosen. Chats are
// named by the model they answer with: no setting.
import { useRef, useState } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { ApiError, type Schemas } from '../../api/client'
import { ErrorText, Loading, Switch, toast, useAction } from '../../ui/ui'
import { NotNow, NotSetUp } from '../../ui/waiting'
import { VoiceChoice } from '../reader/Settings'
import { sapi, type AdminView } from './sapi'
import '../settings/settings.css'

/**
 * Personal is a person's choices within what the admins allow: the chat
 * model, whether the image model makes pictures (off by default: the
 * Copilot's SVG figures are more accurate) and with which, web search, how
 * chats show the steps above an answer, the voice answers are read
 * aloud in (the Reader's voices), and what of theirs the Copilot may reach.
 * Each control saves when changed.
 */
export function Personal() {
  const mine = useData(() => sapi.settings())
  const voices = useData(() => sapi.speechModels().then((r) => r.models, () => null))
  useUsable(mine.data !== null || mine.error !== null)
  const save = useAction(async (change: Change) => {
    const next = await sapi.setMine(change)
    mine.setData(next)
    // A chat open beside this page (the panel) draws its steps the new
    // way at once: the chat's fold.ts keeps the choice under this key
    // and listens for this event (named here, as this page shares no
    // code with the chat).
    if (change.steps) {
      try { localStorage.setItem('hearth.copilot.steps', next.steps) } catch { /* storage refused: the chat learns it on its next read */ }
      dispatchEvent(new Event('hearth-copilot-steps'))
    }
    toast('Saved')
  })
  const d = mine.data
  if (mine.error) return <NotNow error={mine.error} retry={mine.reload} />
  if (!d) return <Loading />
  if (!d.available) return <p className="muted">The Copilot is not available on this server.</p>
  const run = (c: Change) => void save.run(c)
  return (
    <div className="stack cp-settings">
      <label className="setting">
        <span className="setting-label"><strong>Model</strong></span>
        <select value={d.model} onChange={(e) => run({ model: e.target.value })}>
          <option value="instance">Default ({d.defaultModel})</option>
          {d.model !== 'instance' && !d.models.includes(d.model) && d.model !== d.defaultModel && <option value={d.model}>{d.model}</option>}
          {d.models.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      {d.defaultImageModel && (
        <div className="setting">
          <span className="setting-label"><strong>Make pictures</strong></span>
          <Switch checked={d.makePictures} onChange={(v) => run({ makePictures: v })} label="Make pictures" />
        </div>
      )}
      {d.defaultImageModel && d.makePictures && (
        <label className="setting">
          <span className="setting-label"><strong>Image model</strong></span>
          <select value={d.imageModel} onChange={(e) => run({ imageModel: e.target.value })}>
            <option value="instance">Default ({d.defaultImageModel})</option>
            {d.imageModels.map((m) => <option key={m} value={m}>{m}</option>)}
          </select>
        </label>
      )}
      {d.webSearchPossible && (
        <div className="setting">
          <span className="setting-label"><strong>Web search</strong></span>
          <Switch checked={d.webSearch} onChange={(v) => run({ webSearch: v })} label="Web search" />
        </div>
      )}
      <label className="setting">
        <span className="setting-label"><strong>Show steps</strong></span>
        <select value={d.steps} onChange={(e) => run({ steps: e.target.value as Change['steps'] })}>
          <option value="collapsed">Summary</option>
          <option value="expanded">Listed</option>
          <option value="hidden">Hidden</option>
        </select>
      </label>
      <TextSetting id="cp-instructions" label="Instructions" value={d.instructions} busy={save.busy}
        placeholder="Answer in British English. I teach maths in Lagos." onSave={(v) => run({ instructions: v })} />
      <div className="setting">
        <span className="setting-label"><strong>Use memory</strong></span>
        <Switch checked={d.memoryOn} onChange={(v) => run({ memoryOn: v })} label="Use memory" />
      </div>
      {d.memoryOn && (
        <TextSetting id="cp-memory" label="Memory" value={d.memory} busy={save.busy} placeholder="Nothing remembered yet"
          onSave={(v) => run({ memory: v })} />
      )}
      {voices.data && (
        <VoiceChoice ids="copilot" modelLabel="Read answers aloud" voiceLabel="Voice" models={voices.data}
          model={d.voiceModel === 'reader' ? 'instance' : d.voiceModel} voice={d.voice} busy={save.busy} instance="My Reader voice"
          onSave={(model, voice) => save.run(model === 'instance' ? { voiceModel: 'reader', voice: '' } : { voiceModel: model, voice })} />
      )}
      <section className="stack" aria-labelledby="cp-access-title">
        <h2 id="cp-access-title" className="section-title">Uses</h2>
        {access.map(([key, label]) => (
          <div key={key} className="setting">
            <span className="setting-label"><strong>{label}</strong></span>
            <Switch checked={d[key]} onChange={(v) => run({ [key]: v })} label={label} />
          </div>
        ))}
        {d.mail && (
          <div className="setting">
            <span className="setting-label"><strong>Draft replies to new mail</strong></span>
            <Switch checked={d.draftReplies} onChange={(v) => run({ draftReplies: v })} label="Draft replies to new mail" />
          </div>
        )}
      </section>
      <ErrorText error={save.error} />
    </div>
  )
}

type Change = Schemas['CopilotChange']

/**
 * TextSetting is a person's text the Copilot reads every turn (their
 * instructions, its memory of them): a box of at most 4,000 characters
 * and Save, enabled once it differs from what is saved; an emptied box
 * saved clears it.
 */
function TextSetting({ id, label, value, placeholder, busy, onSave }: {
  id: string; label: string; value: string; placeholder: string; busy: boolean; onSave: (v: string) => void
}) {
  const [text, setText] = useState(value)
  const [was, setWas] = useState(value)
  // A save (or another tab's) brings a new value: the box follows it.
  if (value !== was) {
    setWas(value)
    setText(value)
  }
  return (
    <div className="field cp-text-setting">
      <label htmlFor={id}>{label}</label>
      <textarea id={id} rows={4} maxLength={4000} value={text} placeholder={placeholder} onChange={(e) => setText(e.target.value)} />
      <div className="actions">
        <button type="button" className="btn btn-secondary" disabled={busy || text.trim() === value.trim()} onClick={() => onSave(text)}>Save</button>
      </div>
    </div>
  )
}

// access are the person's areas the Copilot may reach, each its switch.
const access: ['mail' | 'files' | 'calendar' | 'notes', string][] = [
  ['mail', 'Mail'], ['files', 'Files'], ['calendar', 'Calendar, contacts and tasks'], ['notes', 'Notes'],
]

/** Admin is the Copilot's switch, the Office assistant's, and the model. */
export function Admin() {
  const { data, setData, error, reload } = useData(() => sapi.admin())
  useUsable(data !== null || error !== null)
  // Each save sends all three as last read: one at a time.
  const save = useAction(async (patch: Partial<AdminView>) => {
    const next = { ...data!, ...patch }
    setData(await sapi.setAdmin({ enabled: next.enabled, office: next.office, model: next.model }))
    toast('Saved')
  })
  const saveSearch = useAction(async (tool: string) => {
    setData(await sapi.setWebSearch(tool))
    toast('Saved')
  })
  const saveImage = useAction(async (model: string) => {
    setData(await sapi.setImageModel(model))
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  if (!data.possible) return <NotSetUp text="No model proxy (LiteLLM) is set up on this server" settings="LITELLM_URL, LITELLM_KEY_FILE" />
  return (
    <div className="stack cp-settings">
      <label className="setting">
        <span className="setting-label"><strong>Copilot</strong></span>
        <input type="checkbox" checked={data.enabled} disabled={save.busy} onChange={(e) => void save.run({ enabled: e.target.checked })} />
      </label>
      <label className="setting">
        <span className="setting-label"><strong>AI Tools in the Office editor</strong></span>
        <input type="checkbox" checked={data.office} disabled={save.busy} onChange={(e) => void save.run({ office: e.target.checked })} />
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Default model</strong></span>
        <select value={data.model} disabled={save.busy} onChange={(e) => void save.run({ model: e.target.value })}>
          {!data.models.includes(data.model) && <option value={data.model}>{data.model} (not offered)</option>}
          {data.models.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Web search</strong></span>
        <select value={data.webSearch} onChange={(e) => void saveSearch.run(e.target.value)}>
          <option value="">Off</option>
          {data.webSearch && !data.searchTools.includes(data.webSearch) && <option value={data.webSearch}>{data.webSearch} (not offered)</option>}
          {data.searchTools.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Image model</strong></span>
        <select value={data.imageModel} onChange={(e) => void saveImage.run(e.target.value)}>
          <option value="">Off</option>
          {data.imageModel && !data.imageModels.includes(data.imageModel) && <option value={data.imageModel}>{data.imageModel} (not offered)</option>}
          {data.imageModels.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      {data.error && <p className="error-text">{data.error}</p>}
      <ErrorText error={save.error || saveSearch.error || saveImage.error} />
      <PeopleModels data={data} onSaved={setData} />
      <Limits data={data} onSaved={setData} />
    </div>
  )
}

/**
 * PeopleModels are the chat and image models people may choose in
 * Settings, Copilot besides the defaults (which they always may). Each
 * tick saves the whole set.
 */
function PeopleModels({ data, onSaved }: { data: AdminView; onSaved: (v: AdminView) => void }) {
  const save = useAction(async (models: string[], imageModels: string[]) => {
    onSaved(await sapi.setPeopleModels(models, imageModels))
    toast('Saved')
  })
  const flip = (list: string[], m: string, on: boolean) => (on ? [...list, m] : list.filter((x) => x !== m))
  const chat = data.models.filter((m) => m !== data.model)
  const images = data.imageModel ? data.imageModels.filter((m) => m !== data.imageModel) : []
  return (
    <>
      {chat.length > 0 && (
        <section className="stack" aria-labelledby="cp-people-models">
          <h2 id="cp-people-models" className="section-title">Models people may choose</h2>
          {chat.map((m) => (
            <label key={m} className="setting">
              <span className="setting-label">{m}</span>
              <input type="checkbox" checked={data.peopleModels.includes(m)} disabled={save.busy}
                onChange={(e) => void save.run(flip(data.peopleModels, m, e.target.checked), data.peopleImageModels)} />
            </label>
          ))}
        </section>
      )}
      {images.length > 0 && (
        <section className="stack" aria-labelledby="cp-people-images">
          <h2 id="cp-people-images" className="section-title">Image models people may choose</h2>
          {images.map((m) => (
            <label key={m} className="setting">
              <span className="setting-label">{m}</span>
              <input type="checkbox" checked={data.peopleImageModels.includes(m)} disabled={save.busy}
                onChange={(e) => void save.run(data.peopleModels, flip(data.peopleImageModels, m, e.target.checked))} />
            </label>
          ))}
        </section>
      )}
      <ErrorText error={save.error} />
    </>
  )
}

/**
 * Limits are a deployment's caps on each tool: calls per person per day.
 * An empty field is no limit (the start). A field saves when it is left
 * or Enter is pressed, sending the whole set.
 */
function Limits({ data, onSaved }: { data: AdminView; onSaved: (v: AdminView) => void }) {
  const [draft, setDraft] = useState<Record<string, string>>({})
  // The set as last sent: a second field left before the first is saved
  // takes its limit along.
  const sent = useRef(data.limits)
  const shown = (name: string) => draft[name] ?? (data.limits[name] ? String(data.limits[name]) : '')
  const save = useAction(async (name: string) => {
    const text = shown(name).trim()
    const n = Number(text)
    const next = { ...sent.current }
    if (text === '') delete next[name]
    else if (Number.isInteger(n) && n > 0) next[name] = n
    else throw new ApiError(422, 'number', 'A whole number from 1, or empty for no limit')
    const had = sent.current[name]
    if (next[name] === had) return
    sent.current = next
    try {
      onSaved(await sapi.setLimits(next))
    } catch (e) {
      // This field's earlier limit again; the others as sent meanwhile.
      const { [name]: _, ...rest } = sent.current
      sent.current = had ? { ...rest, [name]: had } : rest
      throw e
    }
    setDraft(({ [name]: _, ...rest }) => rest)
    toast('Saved')
  })
  return (
    <section className="stack cp-limits" aria-labelledby="cp-limits-title">
      <h2 id="cp-limits-title" className="section-title">Limits per person per day</h2>
      {[{ name: 'questions', title: 'Questions' }, ...data.tools].map((t) => (
        <label key={t.name} className="setting">
          <span className="setting-label"><strong>{t.title}</strong></span>
          <input type="number" inputMode="numeric" min={1} step={1} className="quota-input" placeholder="No limit"
            value={shown(t.name)} onChange={(e) => setDraft((d) => ({ ...d, [t.name]: e.target.value }))}
            onBlur={() => void save.run(t.name)} onKeyDown={(e) => { if (e.key === 'Enter') void save.run(t.name) }} />
        </label>
      ))}
      <ErrorText error={save.error} />
    </section>
  )
}
