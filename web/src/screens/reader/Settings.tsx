// The readers' settings sections: a person's read-aloud model, voice and
// speed (Settings, Reader) and the admins' default model and voice
// (Administration, Reader). The models are those LiteLLM offers for
// speech; the server knows the voices of most of them (internal/reader
// voices.go), which are a list to pick from, each with Play sample. A
// model whose voices are not known takes a typed name, which the server
// tries once when it is saved and refuses if the model does.
import { useEffect, useRef, useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow, NotSetUp } from '../../ui/waiting'
import { readerApi, sample, type ReaderSettings } from './api'
import '../settings/settings.css'
import './reader.css'

type Models = Schemas['ReaderModelsOutputBody']
type SpeechModel = Schemas['SpeechModel']

/** Personal is a person's read-aloud model, voice and speed. */
export function Personal() {
  const mine = useData(() => readerApi.settings())
  const models = useData(() => api<Models>('GET', '/reader/models'))
  useUsable(mine.data !== null || mine.error !== null)
  const save = useAction(async (patch: Partial<ReaderSettings>) => {
    mine.setData(await readerApi.saveSettings({ ...mine.data!, ...patch }))
    toast('Saved')
  })
  const d = mine.data
  if (mine.error) return <NotNow error={mine.error} retry={mine.reload} />
  if (!d) return <Loading />
  if (!d.speech) return <p className="muted">Read aloud is not set up on this server.</p>
  return (
    <div className="stack reader-settings">
      <VoiceChoice ids="reader" modelLabel="Read-aloud model" voiceLabel="Voice"
        models={models.data?.models} model={d.model} voice={d.voice} busy={save.busy}
        instance={`Default (${d.defaultModel}, ${d.defaultVoice})`}
        onSave={(model, voice) => save.run({ model, voice })} />
      <label className="setting">
        <span className="setting-label"><strong>Reading speed</strong></span>
        <select value={d.speed} onChange={(e) => void save.run({ speed: Number(e.target.value) })}>
          {[0.75, 1, 1.25, 1.5, 1.75, 2].map((s) => <option key={s} value={s}>{s}×</option>)}
        </select>
      </label>
      <ErrorText error={save.error || models.error} />
    </div>
  )
}

/** Admin is the model and voice everyone uses unless they chose another. */
export function Admin() {
  const { data, setData, error, reload } = useData(() => api<Schemas['Admin']>('GET', '/admin/reader'))
  useUsable(data !== null || error !== null)
  const save = useAction(async (model: string, voice: string) => {
    setData(await api<Schemas['Admin']>('PUT', '/admin/reader', { model, voice }))
    toast('Saved')
  })
  if (error instanceof ApiError && error.code === 'speech_off') return <div className="stack reader-settings"><NotSetUp text="Read aloud is not set up on this server" settings="LITELLM_URL, LITELLM_KEY_FILE" /><LookupState /></div>
  // Look up works without read aloud.
  if (error) return <div className="stack reader-settings"><NotNow error={error} retry={reload} /><LookupState /></div>
  if (!data) return <Loading />
  return (
    <div className="stack reader-settings">
      <VoiceChoice ids="reader-admin" modelLabel="Default read-aloud model" voiceLabel="Default voice"
        models={data.models} model={data.model} voice={data.voice} busy={save.busy}
        onSave={(model, voice) => save.run(model, voice)} />
      <ErrorText error={save.error} />
      <LookupState />
    </div>
  )
}

// The dictionaries' names as `hearth dict` takes them, as an admin reads
// them.
const SOURCES: Record<string, string> = {
  wordnet: 'Open English WordNet', 'wiktionary-en': 'Wiktionary, English', 'wiktionary-es': 'Wiktionary, Spanish', 'wiktionary-fr': 'Wiktionary, French',
}

// LookupState is Look up's dictionaries (imported with `hearth dict
// import`) and whether the translation server answers.
function LookupState() {
  const { data, error, reload } = useData(() => api<Schemas['LookupStateOutputBody']>('GET', '/reader/lookup/state'))
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  const translate = data.translate === 'ok' ? 'Answering' : data.translate === 'off' ? 'Not set up' : data.translate
  return (
    <section className="setting setting-block" aria-label="Look up">
      <strong>Look up</strong>
      <dl className="reader-lookup-state">
        {(data.sources ?? []).map((src) => (
          <div key={src.source}><dt>{SOURCES[src.source] ?? src.source}</dt><dd>{src.version} · {src.entries.toLocaleString()} entries</dd></div>
        ))}
        {!data.sources?.length && <div><dt>Dictionaries</dt><dd>None imported</dd></div>}
        <div><dt>Translation</dt><dd>{translate}</dd></div>
      </dl>
    </section>
  )
}

// VoiceChoice is a model and its voice. A model with known voices saves
// as soon as it or its voice is picked (keeping the voice when the new
// model has it, else its first); one without waits for a typed name and
// Save. instance, for a person, is the option "the admins' choice" (the
// Copilot's settings use it for "my Reader voice").
export function VoiceChoice({ ids, modelLabel, voiceLabel, models, model, voice, busy, instance, onSave }: {
  ids: string
  modelLabel: string
  voiceLabel: string
  models: SpeechModel[] | undefined
  model: string
  voice: string
  busy: boolean
  instance?: string
  // onSave saves a model and voice; true when it was saved.
  onSave: (model: string, voice: string) => Promise<boolean>
}) {
  // draft is a model picked whose voice is still to be typed.
  const [draft, setDraft] = useState<{ model: string; voice: string } | null>(null)
  const shown = draft?.model ?? model
  const own = shown !== 'instance'
  const info = models?.find((m) => m.name === shown)
  const listed = info?.voices ?? []
  const typed = own && !!models && listed.length === 0
  const pick = (m: string) => {
    if (m === 'instance') {
      setDraft(null)
      void onSave(m, '')
      return
    }
    const voices = models?.find((x) => x.name === m)?.voices ?? []
    if (voices.length) {
      setDraft(null)
      void onSave(m, voices.some((v) => v.id === voice) ? voice : voices[0].id)
    } else {
      setDraft({ model: m, voice: m === model ? voice : '' })
    }
  }
  const saveTyped = async () => {
    if (draft && (await onSave(draft.model, draft.voice.trim()))) setDraft(null)
  }
  const current = draft?.voice ?? voice
  return (
    <>
      <label className="setting">
        <span className="setting-label"><strong>{modelLabel}</strong></span>
        <select value={shown} onChange={(e) => pick(e.target.value)}>
          {instance && <option value="instance">{instance}</option>}
          {models && own && !info && <option value={shown}>{shown} (not offered)</option>}
          {(models ?? (own ? [{ name: shown, voices: [] }] : [])).map((m) => <option key={m.name} value={m.name}>{m.name}</option>)}
        </select>
      </label>
      {own && listed.length > 0 && (
        <div className="setting">
          <label className="setting-label" htmlFor={`${ids}-voice`}><strong>{voiceLabel}</strong></label>
          <span className="reader-voice">
            <select id={`${ids}-voice`} value={voice} disabled={busy} onChange={(e) => void onSave(shown, e.target.value)}>
              {!listed.some((v) => v.id === voice) && <option value={voice}>{voice}</option>}
              {listed.map((v) => <option key={v.id} value={v.id}>{v.label}</option>)}
            </select>
            <SampleButton model={shown} voice={voice} />
          </span>
        </div>
      )}
      {typed && (
        <form className="setting" onSubmit={(e) => { e.preventDefault(); void saveTyped() }}>
          <label className="setting-label" htmlFor={`${ids}-voice`}><strong>{voiceLabel}</strong></label>
          <span className="reader-voice">
            <input id={`${ids}-voice`} value={current} maxLength={64} required autoComplete="off" spellCheck={false}
              onChange={(e) => setDraft({ model: shown, voice: e.target.value })} />
            <SampleButton model={shown} voice={current.trim()} />
            <Button type="submit" busy={busy} disabled={!draft || !draft.voice.trim()}>Save</Button>
          </span>
        </form>
      )}
    </>
  )
}

// SampleButton plays a sentence in a voice (POST /reader/voices/sample),
// and stops it when pressed again. Each sample is fetched when asked and
// let go when it ends.
function SampleButton({ model, voice }: { model: string; voice: string }) {
  const [state, setState] = useState<'idle' | 'loading' | 'playing'>('idle')
  const [error, setError] = useState<unknown>(null)
  const audio = useRef<HTMLAudioElement | null>(null)
  const abort = useRef<AbortController | null>(null)
  const end = () => {
    abort.current?.abort()
    abort.current = null
    const a = audio.current
    if (a) {
      a.onended = null
      a.pause()
      if (a.src) URL.revokeObjectURL(a.src)
      a.removeAttribute('src')
    }
    setState('idle')
  }
  // A new voice, or leaving the screen, stops a sample playing.
  useEffect(() => end, [model, voice])
  const play = async () => {
    if (state !== 'idle') return end()
    setError(null)
    setState('loading')
    const ctl = new AbortController()
    abort.current = ctl
    try {
      const blob = await sample(model, voice, ctl.signal)
      if (ctl.signal.aborted) return
      const a = audio.current ?? (audio.current = new Audio())
      a.src = URL.createObjectURL(blob)
      a.onended = end
      await a.play()
      setState('playing')
    } catch (e) {
      if (!ctl.signal.aborted) {
        end()
        setError(e)
      }
    }
  }
  return (
    <>
      <Button icon={state === 'playing' ? 'stop' : 'play'} busy={state === 'loading'} disabled={!voice} onClick={() => void play()}>
        {state === 'playing' ? 'Stop' : 'Play sample'}
      </Button>
      {error !== null && <ErrorText error={error} />}
    </>
  )
}
