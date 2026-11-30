// The microphone button: put it beside any text field (a textarea, an
// input or a contenteditable editor) and it dictates into that field.
// Words still being heard show grey at the cursor and turn black when
// final; "new line", "new paragraph", "full stop", "comma" and "question
// mark" become what they say. The language and model are the person's
// (Settings, Dictate). The button is not shown when the server has no
// speech model set up.
//
// The time from the end of each piece of speech to its final words is
// kept on the button as data-delay-ms, for the tests and for anyone
// measuring.
import { useEffect, useRef, useState, type RefObject } from 'react'
import { Icon } from '../icons'
import { Dictation } from './engine'
import { dictateSettings, type Dictation as Settings } from './settings'
import { targetFor, type DictateTarget } from './target'
import './dictate.css'

type State = 'idle' | 'starting' | 'listening' | 'finishing'

type Props = {
  /** The field the words go into. */
  target: RefObject<HTMLElement | null>
  /** makeTarget, for an editor with its own model (Notes' Tiptap), says
   * how words go in; without it the field is written as the DOM. */
  makeTarget?: () => DictateTarget
  /** Called when dictation ends with its words in: for fields that save
   * on blur, which dictation alone never causes. */
  onEnd?: () => void
  /** small: for a field's label row. */
  small?: boolean
}

export function DictateButton({ target, makeTarget, onEnd, small }: Props) {
  const [settings, setSettings] = useState<Settings | null>(null)
  const [state, setState] = useState<State>('idle')
  const [error, setError] = useState('')
  const [delay, setDelay] = useState<number | null>(null)
  const run = useRef<{ d: Dictation; t: DictateTarget } | null>(null)

  useEffect(() => {
    let live = true
    // Without settings (the server unreachable) the button stays hidden:
    // nothing could be dictated anyway.
    dictateSettings().then((s) => { if (live) setSettings(s) }, () => {})
    return () => {
      live = false
      // Leaving the screen stops the microphone at once.
      run.current?.d.stop()
      run.current?.t.done()
      run.current = null
    }
  }, [])

  if (!settings?.enabled) return null
  const language = settings.languages.find((l) => l.code === settings.language)?.name ?? settings.language

  const start = async () => {
    const el = target.current
    if (!el) return
    setError('')
    const t = makeTarget ? makeTarget() : targetFor(el)
    let d: Dictation
    const finished = () => {
      t.done()
      if (run.current?.d === d) run.current = null
      setState('idle')
      onEnd?.()
    }
    d = new Dictation({
      interim: (text) => t.interim(text),
      final: (text, ms) => {
        t.insert(text)
        setDelay(Math.round(ms))
      },
      error: (msg) => setError(msg),
      ended: finished,
    })
    run.current = { d, t }
    setState('starting')
    try {
      await d.start()
      if (run.current?.d === d) setState('listening')
    } catch (e) {
      run.current = null
      setState('idle')
      setError(e instanceof Error ? e.message : String(e))
    }
  }

  const stop = () => {
    setState('finishing')
    run.current?.d.stop()
  }

  const on = state === 'listening' || state === 'starting'
  const label = on ? 'Stop dictating' : `Dictate (${language})`
  return (
    <span className="dictate">
      <button type="button" className={`icon-btn dictate-btn${on ? ' on' : ''}${small ? ' small' : ''}`} aria-label={label} title={label}
        aria-pressed={on} disabled={state === 'finishing'} data-delay-ms={delay ?? undefined} data-state={state}
        // Keep the cursor in the field: the words go where it is.
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => (state === 'idle' ? void start() : stop())}>
        <Icon name={on ? 'micOn' : 'mic'} size={small ? 16 : 17} />
      </button>
      {error && (
        <span className="dictate-error" role="alert">
          <span>{error}</span>
          <button type="button" className="icon-btn" aria-label="Close" onClick={() => setError('')}><Icon name="x" size={16} /></button>
        </span>
      )}
    </span>
  )
}

// The button is also the module's default, for lazy() (the Copilot's composer).
export default DictateButton
