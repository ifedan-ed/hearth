// The sources an answer cites, under it, as another app shows them: a
// numbered list in the answer's own numbers (citeorder.ts: 1, 2, 3 in the
// order the answer cites them, one number per source however often it
// is cited), each row the source's kind, title and place. A row, like
// the citation's number in the text, opens the source at the passage
// cited: a book's or PDF's page (?page=N), a Notes page, a message, an
// event, a web page (in a new tab, so the chat stays).
//
// The list is shut at first (Maintainer, 2026-11-29: open, it took a lot of
// room): one compact row, the kinds' icons and "6 sources", which opens
// into it. Each answer keeps the person's last choice in this browser
// (fold.ts, "s:<answer>"). Open, the first rows are shown and a long list
// (an answer with a dozen sources) ends in "N more". A number in the text
// still opens its source directly, whether the list is open or not.
//
// The citations in the text get a preview card from here, on a computer
// (a pointer that hovers) and on keyboard focus: the number, the kind,
// the title and the place, and the row it matches is marked. On a touch
// screen nothing is hover-only (docs/design.md, "Phone"): the same words
// are in the list, and a tap on a number opens the source. The card's
// code is in this chunk, loaded when the page is idle (Conversation.tsx),
// so the Copilot's first use carries none of it.
import { useEffect, useId, useRef, useState, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { Link } from '../../lib/router'
import { Icon, type IconName } from '../../ui/icons'
import type { ChatSource } from './capi'
import { useFold } from './fold'
import { external } from './reveal'
import './Sources.css'

/** Kind is how a source is labelled: its icon and a word for what it is. */
type Kind = { icon: IconName; label: string }

const kinds: Record<ChatSource['kind'], Kind> = {
  file: { icon: 'file', label: 'File' }, folder: { icon: 'folder', label: 'Folder' }, mail: { icon: 'mail', label: 'Mail' },
  event: { icon: 'calendar', label: 'Event' }, contact: { icon: 'user', label: 'Contact' }, task: { icon: 'checkSquare', label: 'Task' },
  page: { icon: 'news', label: 'Space page' }, item: { icon: 'list', label: 'Row' }, board: { icon: 'deck', label: 'Board' },
  card: { icon: 'deck', label: 'Card' }, web: { icon: 'globe', label: 'Web' }, paper: { icon: 'references', label: 'Paper' },
}

/**
 * kindOf names a source more closely than its kind where its link says
 * more: the server cites a book's page, a chapter and a Notes page as
 * files (one numbering per file), and a PubMed record as a paper.
 */
export function kindOf(s: ChatSource): Kind {
  if (s.kind === 'file') {
    if (/[?&]page=\d/.test(s.link)) return { icon: 'book', label: 'Page' }
    if (/[?&]chapter=\d/.test(s.link)) return { icon: 'book', label: 'Chapter' }
    if (s.link.startsWith('/notes/')) return { icon: 'notes', label: 'Note' }
  }
  if (s.kind === 'paper' && s.link.includes('pubmed.ncbi.nlm.nih.gov')) return { icon: 'references', label: 'PubMed' }
  return kinds[s.kind] ?? kinds.file
}

// FIRST is how many rows a long list shows before "N more"; a list one
// longer than that shows whole, as "1 more" would save nothing.
const FIRST = 6
// ICONS is how many kinds' icons the shut row shows, then "...".
const ICONS = 4

// id: the answer's, for remembering whether its list is open.
type Props = { id: string; used: ChatSource[] }

/** Sources is an answer's numbered list of cited sources, and its citations' preview cards. */
export default function Sources({ id, used }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const listId = useId()
  const [open, setOpen] = useFold('s:' + id, false)
  const [all, setAll] = useState(false)
  const hot = useHover(box, used.length)
  const shown = all || used.length <= FIRST + 1 ? used : used.slice(0, FIRST)
  const card = hot ? used[hot.n - 1] : undefined
  const icons = [...new Set(used.map((s) => kindOf(s).icon))]
  return (
    <div className="cp-sources" ref={box}>
      <button type="button" className="cp-sources-row" aria-expanded={open} aria-controls={listId} onClick={() => setOpen(!open)}>
        <span className="cp-sources-icons" aria-hidden>
          {icons.slice(0, ICONS).map((i) => <span key={i} className="cp-sources-icon"><Icon name={i} size={14} /></span>)}
          {icons.length > ICONS && <span className="cp-sources-icon cp-sources-etc">•••</span>}
        </span>
        <span>{used.length} {used.length === 1 ? 'source' : 'sources'}</span>
        <Icon name={open ? 'chevronUp' : 'chevronDown'} size={16} />
      </button>
      <ol id={listId} className="cp-sources-list" aria-label="Sources" hidden={!open}>
        {shown.map((s) => {
          const k = kindOf(s)
          return (
            <li key={s.n} className="cp-src-row">
              <Link href={s.link} className={`cp-src${hot?.n === s.n ? ' cp-src-hot' : ''}`} data-n={s.n}
                {...(external(s.link) ? { target: '_blank', rel: 'noopener noreferrer' } : {})}>
                <span className="cp-src-n">{s.n}</span>
                <Icon name={k.icon} size={16} />
                <span className="cp-src-text">
                  <span className="cp-src-title">{s.title}</span>
                  <span className="cp-src-meta">{k.label}{s.detail && <> · {s.detail}</>}</span>
                </span>
              </Link>
              {/* Show: a cited file in its folder in Files, selected
                  (ChatSource.show, /files/id/<id>); the title above opens
                  the file itself. */}
              {s.show && (
                <Link href={s.show} className="cp-src-show" title="Show in Files" aria-label={`Show ${s.title} in Files`}>
                  <Icon name="folder" size={16} />
                </Link>
              )}
            </li>
          )
        })}
      </ol>
      {open && shown.length < used.length && (
        <button type="button" className="cp-sources-more" onClick={() => setAll(true)}>
          {used.length - shown.length} more
        </button>
      )}
      {card && hot && createPortal(<Card s={card} at={hot.at} />, document.body)}
    </div>
  )
}

/** Hot is the citation pointed at or focused: its number and where it is on screen. */
type Hot = { n: number; at: DOMRect }

// SHOW and HIDE are the card's delays (Fluent's tooltip timing): a
// pointer sweeping over a paragraph does not flash a card at every
// number, and one moving from a number to the next does not close and
// reopen it.
const SHOW = 300
const HIDE = 100

/**
 * useHover follows the citations of the answer the list is under (its
 * .cp-answer), by delegation: one set of listeners however many numbers
 * the text holds, and none in the text's own code. A pointer that hovers
 * shows the card; keyboard focus shows it too (focus-visible only, so a
 * tap does not leave a card behind on a touch screen).
 */
function useHover(box: RefObject<HTMLDivElement | null>, count: number): Hot | null {
  const [hot, setHot] = useState<Hot | null>(null)
  useEffect(() => {
    const answer = box.current?.closest('.cp-answer')
    if (!answer) return
    const hovers = matchMedia('(hover: hover) and (pointer: fine)')
    let timer = 0
    const chipOf = (t: EventTarget | null) => (t as Element | null)?.closest?.<HTMLElement>('.cp-cite') ?? null
    const later = (f: () => void, ms: number) => { clearTimeout(timer); timer = window.setTimeout(f, ms) }
    const show = (chip: HTMLElement, wait: number) => {
      const n = Number(chip.dataset.n)
      if (n >= 1 && n <= count) later(() => setHot({ n, at: chip.getBoundingClientRect() }), wait)
    }
    const hide = () => later(() => setHot(null), HIDE)
    const over = (e: Event) => { const c = chipOf(e.target); if (c && hovers.matches) show(c, SHOW) }
    const out = (e: Event) => { if (chipOf(e.target)) hide() }
    const focus = (e: Event) => { const c = chipOf(e.target); if (c?.matches(':focus-visible')) show(c, 0) }
    // Scrolling moves the number from under its card: the card goes.
    const scrolled = () => { clearTimeout(timer); setHot(null) }
    answer.addEventListener('pointerover', over)
    answer.addEventListener('pointerout', out)
    answer.addEventListener('focusin', focus)
    answer.addEventListener('focusout', out)
    addEventListener('scroll', scrolled, { capture: true, passive: true })
    return () => {
      clearTimeout(timer)
      answer.removeEventListener('pointerover', over)
      answer.removeEventListener('pointerout', out)
      answer.removeEventListener('focusin', focus)
      answer.removeEventListener('focusout', out)
      removeEventListener('scroll', scrolled, { capture: true })
    }
  }, [box, count])
  return hot
}

// CARD_W is the card's width (Sources.css, .cp-card), for keeping it
// within the window before it is drawn.
const CARD_W = 320

/**
 * Card is a citation's preview: under its number (over it when there is
 * no room below), within the window. It is a label, not a control: the
 * number itself opens the source, so the card takes no pointer.
 */
function Card({ s, at }: { s: ChatSource; at: DOMRect }) {
  const k = kindOf(s)
  const left = Math.max(8, Math.min(at.left, innerWidth - CARD_W - 8))
  const style = at.bottom + 160 < innerHeight ? { left, top: at.bottom + 6 } : { left, bottom: innerHeight - at.top + 6 }
  const place = s.detail || (external(s.link) ? host(s.link) : '')
  return (
    <div className="cp-card" role="tooltip" style={style} data-surface="popover">
      <div className="cp-card-kind">
        <span className="cp-src-n">{s.n}</span>
        <Icon name={k.icon} size={16} />
        <span>{k.label}</span>
      </div>
      <div className="cp-card-title">{s.title}</div>
      {place && <div className="cp-card-place">{place}</div>}
    </div>
  )
}

// host is a web address's space, for the card ("pubmed.ncbi.nlm.nih.gov").
function host(link: string): string {
  try {
    return new URL(link).host
  } catch {
    return ''
  }
}
