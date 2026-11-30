// Look up: a selection's meaning and its words in another language, in a
// popover by the selection (a sheet from the bottom on a phone). This file
// and lookup.css are their own chunk, fetched when Look up is first
// pressed (or pointed at), never with the reader.
//
// A word or a set phrase (up to four words) is looked up in the
// dictionaries on the server (internal/dict): definitions with their part
// of speech and an example, then its words in the language chosen. A
// longer selection, or a word the dictionary has no translation for, is
// translated by the translation server (internal/translate), streamed
// sentence by sentence under a spinner. The language is the person's
// last choice, kept with their reading settings.
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useDismiss } from '../../lib/dismiss'
import { useMedia } from '../../lib/media'
import { ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { LANGS, lookup, translate, type Found, type Lang } from './api'
import './lookup.css'

type Props = {
  text: string
  rect: DOMRect
  // The book's language, when it says one Look up knows.
  from?: Lang
  to: Lang
  onTo: (l: Lang) => void
  onClose: () => void
}

// How many senses of each part of speech show before More.
const FIRST = 3

export default function Lookup({ text: selected, rect, from, to, onTo, onClose }: Props) {
  const text = clean(selected)
  const box = useRef<HTMLDivElement>(null)
  const close = useRef<HTMLButtonElement>(null)
  const sheet = useMedia('(max-width: 720px)')
  useDismiss(true, onClose, box, close)
  // The languages offered: never the book's own. A saved choice that is
  // the book's own gives way to the first other.
  const langs = LANGS.filter(([l]) => l !== from)
  const target = langs.some(([l]) => l === to) ? to : langs[0][0]
  const [found, setFound] = useState<Found | null>(null)
  const [error, setError] = useState<unknown>(null)
  // The translation server's answer so far, and whether more is coming.
  const [machine, setMachine] = useState<{ text: string; busy: boolean; error?: unknown } | null>(null)
  const [all, setAll] = useState(false)

  // New words start afresh; a new language keeps the definitions on
  // screen until its answer replaces them.
  useEffect(() => {
    setFound(null)
    setMachine(null)
    setAll(false)
  }, [text])
  useEffect(() => {
    const ac = new AbortController()
    setError(null)
    const viaServer = () => {
      setMachine({ text: '', busy: true })
      translate(text, target, from, (soFar) => setMachine({ text: soFar, busy: true }), ac.signal)
        .then((t) => setMachine({ text: t, busy: false }), (e) => !ac.signal.aborted && setMachine((m) => ({ text: m?.text ?? '', busy: false, error: e })))
    }
    lookup(text, target, from, ac.signal).then((f) => {
      setFound(f)
      if (f.phrase || f.translations.length === 0) viaServer()
      else setMachine(null)
    }, (e) => !ac.signal.aborted && setError(e))
    return () => ac.abort()
  }, [text, target, from])

  // Beside the selection on a computer: under it, or over it when there
  // is no room below; inside the window either way. A phone's sheet is
  // placed by its stylesheet.
  const [size, setSize] = useState({ width: 360, height: 240 })
  useLayoutEffect(() => {
    const el = box.current
    if (!el || sheet) return
    const ro = new ResizeObserver(() => setSize({ width: el.offsetWidth, height: el.offsetHeight }))
    ro.observe(el)
    return () => ro.disconnect()
  }, [sheet])
  const gap = 8
  const below = rect.bottom + gap
  const top = below + size.height <= innerHeight - gap ? below : Math.max(gap, rect.top - size.height - gap)
  const left = Math.max(gap, Math.min(rect.left, document.documentElement.clientWidth - size.width - gap))

  const senses = found?.senses ?? []
  const groups = byPOS(senses)
  const more = !all && groups.some((g) => g.senses.length > FIRST)
  const words = found?.translations ?? []
  const headword = senses[0]?.lemma || words[0]?.lemma || text.trim()
  const translation = machine ? machine.text.trim() : words.map((t) => t.words.join(', ')).join('; ')
  const copy = () => navigator.clipboard.writeText(translation).then(() => toast('Copied'), () => toast('Not copied'))
  const phrase = found?.phrase ?? false

  return (
    <div className={`reader-lookup${sheet ? ' sheet' : ''}`} ref={box} role="dialog" aria-label="Look up" data-surface="popover"
      style={sheet ? undefined : { top, left }} onMouseDown={(e) => e.stopPropagation()}>
      <div className="reader-lookup-head">
        <span className={`reader-lookup-word${phrase ? ' phrase' : ''}`} lang={from}>{phrase ? text.trim() : headword}</span>
        <IconButton ref={close} icon="x" label="Close" onClick={onClose} />
      </div>
      <div className="reader-lookup-body">
        {!found && !error && <Loading />}
        <ErrorText error={error} />
        {groups.length > 0 && (
          <div className="reader-lookup-senses">
            {groups.map((g) => (
              <section key={g.pos} aria-label={g.pos}>
                <h3 className="reader-lookup-pos">{g.pos}</h3>
                <ol>
                  {(all ? g.senses : g.senses.slice(0, FIRST)).map((s, i) => (
                    <li key={i}>
                      <span>{s.definition}</span>
                      {s.examples[0] && <q className="reader-lookup-example">{s.examples[0]}</q>}
                    </li>
                  ))}
                </ol>
              </section>
            ))}
            {more && <button className="reader-lookup-more" onClick={() => setAll(true)}>More definitions</button>}
          </div>
        )}
        {found && !phrase && !groups.length && !words.length && !machine && <p className="reader-lookup-none">No entry</p>}
        {found && (
          <section className="reader-lookup-translate" aria-label="Translate">
            <div className="reader-lookup-trhead">
              <div className="reader-segments" role="radiogroup" aria-label="Translate into">
                {langs.map(([l, name]) => <button key={l} role="radio" aria-checked={target === l} onClick={() => onTo(l)}>{name}</button>)}
              </div>
              <IconButton icon="copy" label="Copy translation" disabled={!translation || !!machine?.busy} onClick={() => void copy()} />
            </div>
            {machine
              ? <div className="reader-lookup-machine" lang={target} aria-live="polite" aria-busy={machine.busy}>
                {machine.text && <p>{machine.text}</p>}
                {machine.busy && <Loading />}
                <ErrorText error={machine.error} />
              </div>
              : <ul className="reader-lookup-words" lang={target}>
                {words.map((t, i) => (
                  <li key={i}>
                    <span className="reader-lookup-tw">{t.words.join(', ')}</span>
                    {(t.sense || t.pos) && <span className="reader-lookup-sense">{[t.pos, t.sense].filter(Boolean).join(' · ')}</span>}
                  </li>
                ))}
              </ul>}
          </section>
        )}
      </div>
      {found && <p className="reader-lookup-source">{sourceLine(groups.length > 0, words.length > 0 && !machine, !!machine)}</p>}
    </div>
  )
}

// clean joins a word a PDF broke over two lines ("diffi-" and
// "culties") and makes its other line ends spaces; a paragraph's break
// stays.
function clean(s: string) {
  return s.replace(/(\p{L})-[ \t]*\n\s*(\p{L})/gu, '$1$2').split(/\n\s*\n/).map((p) => p.replace(/\s+/g, ' ').trim()).filter(Boolean).join('\n\n')
}

// byPOS groups senses by part of speech, in the order the parts come.
function byPOS(senses: Found['senses']) {
  const out: { pos: string; senses: Found['senses'] }[] = []
  for (const s of senses) {
    const g = out.find((x) => x.pos === s.pos)
    if (g) g.senses.push(s)
    else out.push({ pos: s.pos, senses: [s] })
  }
  return out
}

// sourceLine names where what is shown came from: the dictionaries'
// licences ask for it (Settings, About has them in full).
function sourceLine(wordnet: boolean, wiktionary: boolean, machine: boolean) {
  return [wordnet && 'Open English WordNet', wiktionary && 'Wiktionary', machine && 'LibreTranslate'].filter(Boolean).join(' · ')
}
