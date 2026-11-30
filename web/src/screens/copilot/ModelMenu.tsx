// The model picker: which model answers the next question, or answers a
// question again (the list and the person's own model: models.ts), and,
// from the composer, whether the image model makes pictures in this chat.
// Its own chunk, fetched when first opened.
//
// A menu beside its button on a wide screen; a sheet from the bottom on
// a phone, where a menu beside a small button would be too tight to tap.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { Icon } from '../../ui/icons'
import { Switch } from '../../ui/ui'
import './ModelMenu.css'
import { touchScreen } from './keys'
import { capi } from './capi'
import { recent, used, type Models } from './models'

type MenuProps = {
  models: Models
  // value: the model chosen ('' is the person's own).
  value: string
  anchor: HTMLElement
  onPick: (model: string) => void
  onClose: () => void
  // pictures: whether the image model makes pictures in this chat
  // (undefined: the person's setting, read here) and its setter, from the
  // composer; the switch shows only then, and when an image model is set
  // up.
  pictures?: [boolean | undefined, (on: boolean) => void]
}

/** ModelMenu is the list, opened from a button (anchor). */
export default function ModelMenu({ models, value, anchor, onPick, onClose, pictures: chatPictures }: MenuProps) {
  const [pictures, onPictures] = chatPictures ?? []
  // The person's pictures setting, for the chat's switch (asked when the
  // menu opens from the composer).
  const [mine, setMine] = useState<boolean | null>(null)
  useEffect(() => {
    if (onPictures) void capi.settings().then((s) => setMine(s.defaultImageModel ? s.makePictures : null), () => {})
  }, [onPictures])
  const shownPictures = mine === null ? null : pictures ?? mine
  const [q, setQ] = useState('')
  const [at, setAt] = useState(0)
  const box = useRef<HTMLDivElement>(null)
  const search = useRef<HTMLInputElement>(null)
  const rows = useMemo(() => {
    const seen = recent()
    const all = [...models.info].sort((a, b) => {
      const ra = seen.indexOf(a.name), rb = seen.indexOf(b.name)
      if (ra !== rb) return (ra < 0 ? 99 : ra) - (rb < 0 ? 99 : rb)
      return a.name.localeCompare(b.name)
    })
    const words = q.trim().toLowerCase()
    return all.filter((m) => !words || m.name.toLowerCase().includes(words))
  }, [models, q])
  const chosen = value || models.mine

  // Beside the button, above it when there is more room above (the
  // composer sits at the foot of the screen). A phone's sheet is placed
  // by the style sheet instead.
  useLayoutEffect(() => {
    const el = box.current
    if (!el || matchMedia('(max-width: 720px)').matches) return
    const r = anchor.getBoundingClientRect()
    const up = r.top > innerHeight - r.bottom
    el.style.left = Math.max(8, Math.min(r.left, innerWidth - el.offsetWidth - 8)) + 'px'
    if (up) el.style.bottom = innerHeight - r.top + 6 + 'px'
    else el.style.top = r.bottom + 6 + 'px'
    el.style.maxHeight = (up ? r.top : innerHeight - r.bottom) - 20 + 'px'
  }, [anchor])

  useEffect(() => {
    // On a touch screen the keyboard would cover the sheet: the list first.
    if (!touchScreen()) search.current?.focus({ preventScroll: true })
    const out = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node) && !anchor.contains(e.target as Node)) onClose()
    }
    document.addEventListener('pointerdown', out, true)
    return () => document.removeEventListener('pointerdown', out, true)
  }, [anchor, onClose])

  const pick = (name: string) => {
    used(name)
    onPick(name)
    onClose()
  }
  const key = (e: KeyboardEvent) => {
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose(); anchor.focus() }
    else if (e.key === 'ArrowDown') { e.preventDefault(); setAt((i) => Math.min(i + 1, rows.length - 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setAt((i) => Math.max(i - 1, 0)) }
    else if (e.key === 'Enter' && rows[at]) { e.preventDefault(); pick(rows[at].name) }
  }
  return (
    <>
      <div className="cp-sheet-scrim" onClick={onClose} />
      <div ref={box} className="cp-models" data-surface="menu" role="dialog" aria-label="Choose a model" onKeyDown={key}>
        <input ref={search} type="search" className="cp-models-search" placeholder="Search models" aria-label="Search models"
          value={q} onChange={(e) => { setQ(e.target.value); setAt(0) }} />
        <ul role="listbox" aria-label="Models">
          {rows.map((m, i) => (
            <li key={m.name} role="option" aria-selected={m.name === chosen} className={i === at ? 'cp-models-at' : undefined}
              onClick={() => pick(m.name)} onPointerMove={() => setAt(i)}>
              <span className="cp-models-name">{m.name}</span>
              {m.name === models.mine && <span className="cp-models-tag">Default</span>}
              {m.vision && <Icon name="eye" size={16} label="Sees pictures" />}
              {m.name === chosen && <Icon name="check" size={18} />}
            </li>
          ))}
          {rows.length === 0 && <li className="cp-models-none">No models match</li>}
        </ul>
        {shownPictures !== null && onPictures && (
          <label className="cp-models-pictures">
            <span>Make pictures</span>
            <Switch checked={shownPictures} onChange={onPictures} label="Make pictures" />
          </label>
        )}
      </div>
    </>
  )
}
