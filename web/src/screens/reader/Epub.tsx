// The EPUB reading view: one chapter at a time in Hearth's reading column,
// scrolled, with the person's text size, colours and width. The server
// sends each chapter already cleaned (internal/reader/sanitize.go); it is
// cleaned once more here with DOMPurify, which hands back DOM nodes, so no
// HTML string is ever put into the page (the page enforces Trusted Types).
// Highlights are <mark> elements wrapped around the chapter's text at the
// offsets the server keeps.
import DOMPurify from 'dompurify'
import { useCallback, useEffect, useImperativeHandle, useRef, useState, type Ref } from 'react'
import { Button, ErrorText, Loading } from '../../ui/ui'
import { epubPercent, readerApi, sentences, type EpubAnchor, type EpubPosition, type Mark, type Opened } from './api'
import { useProgress } from './progress'
import { caretAt, firstShown, locate, markedWords, showFound, TextMap, wordsPattern, wrap, passageIn } from './text'
import type { From, ReadSource, Segment, Selected, ViewHandle } from './view'
import './fonts.css'

// What DOMPurify lets through: the server's cleaned HTML only needs these
// addresses (web pages, mail, places in the book, the book's pictures).
const CLEAN = {
  RETURN_DOM_FRAGMENT: true as const,
  ALLOWED_URI_REGEXP: /^(?:(?:https?|mailto):|#|\/api\/v1\/reader\/\d+\/resource\?)/i,
  ADD_ATTR: ['target'],
  FORBID_TAGS: ['style', 'form', 'input', 'button', 'textarea', 'select', 'iframe', 'object', 'embed', 'svg', 'math'],
  FORBID_ATTR: ['style'],
}

type Props = {
  opened: Opened
  marks: Mark[]
  ref?: Ref<ViewHandle>
  onSelect: (s: Selected | null) => void
  onMark: (m: Mark) => void
  onPosition: (percent: number, label: string) => void
  // onTap: a click or tap on the text that was no link, selection or
  // highlight (read aloud starts there while it is on).
  onTap?: (from: From) => void
  // flow: scrolled, or set in pages one turns.
  flow?: 'scroll' | 'pages'
  // reading: read aloud is on (a tap reads from there instead of turning
  // the page).
  reading?: boolean
  // look: the text's size, spacing, typeface and margins; the place is
  // held as it changes.
  look?: string
  // onJump: a link inside the book is about to move the view, so the
  // screen keeps the place for Back.
  onJump?: () => void
}

export default function Epub({ opened, marks, ref, onSelect, onMark, onPosition, onTap, onJump, flow = 'scroll', look, reading }: Props) {
  const paged = flow === 'pages'
  const id = opened.file.id
  const chapters = opened.chapters ?? []
  const weights = chapters.map((c) => c.weight)
  const start = (opened.progress.position ?? {}) as Partial<EpubPosition>
  const [chapter, setChapter] = useState(() => Math.min(Math.max(0, start.chapter ?? 0), Math.max(0, chapters.length - 1)))
  // loaded is the chapter fetched last, which may not be the one asked for.
  const [loaded, setLoaded] = useState<{ chapter: number; html: string } | null>(null)
  const html = loaded?.html ?? null
  const [error, setError] = useState<unknown>(null)
  const [tries, setTries] = useState(0)
  const scroller = useRef<HTMLDivElement>(null)
  const page = useRef<HTMLElement>(null)
  // Where to go once the chapter is drawn: a place in its text, a
  // fraction of the way down, or an element's id.
  const pending = useRef<{ at?: number; offset?: number; target?: string } | null>(start.chapter !== undefined
    ? { at: start.at ?? 0, offset: start.offset, target: (start as { fragment?: string }).fragment } : null)
  // A link's words (?q=), shown where it opened, once.
  const words = useRef((opened as { words?: string }).words)
  // And the passage around them (?near=), which says the very place.
  const near = (opened as { near?: string }).near
  const cache = useRef(new Map<number, string>())
  const save = useProgress(id, !!(opened as { link?: boolean }).link)
  // The chapter's text as drawn (rebuilt only when it is drawn again), and
  // the place to hold on screen while pictures and fonts load or the text
  // size or width changes: the first character shown when scrolling last
  // stopped.
  const map = useRef<TextMap | null>(null)
  const hold = useRef<number>(-1)
  const frame = useRef(0)
  const still = useRef(0)
  // What to do once the chapter asked for is drawn (a place to show in it).
  const drawn = useRef<(() => void) | null>(null)
  // on is the chapter drawn; aloudWaits is read aloud waiting for the
  // chapter it has come to, drawn or failed.
  const on = useRef(-1)
  const aloudWaits = useRef<(() => void) | null>(null)

  // Load the chapter (and keep it: going back is instant).
  useEffect(() => {
    let live = true
    setError(null)
    const have = cache.current.get(chapter)
    if (have !== undefined) {
      setLoaded({ chapter, html: have })
      return
    }
    setLoaded(null)
    readerApi.chapter(id, chapter).then((c) => {
      cache.current.set(chapter, c.html)
      if (live) setLoaded({ chapter, html: c.html })
    }, (e) => {
      if (!live) return
      setError(e)
      aloudWaits.current?.()
    })
    return () => { live = false }
  }, [id, chapter, tries])

  // Draw the chapter with its marks. Drawing again when the marks change
  // keeps the text the same, so the place on screen stays.
  const mine = marks.filter((m) => (m.anchor as EpubAnchor).chapter === chapter)
  const markKey = mine.map((m) => `${m.id}:${m.color}:${m.style}:${m.note ? 1 : 0}`).join(',')
  useEffect(() => {
    const el = page.current
    // The chapter asked for is on its way, or failed: the last one's text
    // is not its.
    if (el && html === null) {
      el.replaceChildren()
      map.current = null
      on.current = -1
    }
    // (A chapter just left is not drawn again with the next one's marks.)
    if (!el || html === null || loaded?.chapter !== chapter) return
    on.current = chapter
    const keep = { top: scroller.current?.scrollTop ?? 0, left: scroller.current?.scrollLeft ?? 0 }
    el.replaceChildren(DOMPurify.sanitize(html, CLEAN) ?? '')
    for (const m of mine) {
      const a = m.anchor as EpubAnchor
      wrap(el, a.start, a.end, () => {
        const e = document.createElement('mark')
        e.className = `rmark c-${m.color} s-${m.style || 'highlight'}${m.note ? ' has-note' : ''}`
        e.dataset.mark = String(m.id)
        e.title = m.note || m.quote
        return e
      })
    }
    map.current = new TextMap(el)
    const sc = scroller.current
    if (!sc) return
    const p = pending.current
    pending.current = null
    if (p?.target) {
      const t = el.querySelector(`[id="${CSS.escape(p.target)}"]`)
      if (t) showBox(t.getBoundingClientRect(), 0)
      else sc.scrollTop = 0
    } else if (p?.offset !== undefined && p.offset >= 0) {
      showOffset(p.offset)
    } else if (p) {
      atFraction(p.at ?? 0)
    } else {
      sc.scrollTop = keep.top
      sc.scrollLeft = keep.left
    }
    const text = map.current
    const passage = words.current && near ? passageIn(text.text, near, words.current) : null
    if (passage) {
      words.current = undefined
      const ranges = passage.map((f) => text.range(f.start, f.end)).filter((r) => !!r)
      showFound(ranges)
      if (ranges[0]) showBox(ranges[0].getBoundingClientRect(), Math.min(96, sc.clientHeight / 4))
    } else if (words.current) {
      const re = wordsPattern(words.current)
      words.current = undefined
      const from = shownFrom(map.current, sc)
      const m = re ? re.exec(map.current.text.slice(Math.max(0, from))) : null
      const r = m ? map.current.range(Math.max(0, from) + m.index, Math.max(0, from) + m.index + m[0].length) : null
      if (r) {
        showFound([r])
        showBox(r.getBoundingClientRect(), Math.min(96, sc.clientHeight / 4))
      }
    }
    hold.current = shownFrom(map.current, sc)
    drawn.current?.()
    drawn.current = null
    aloudWaits.current?.()
    report()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loaded, markKey])

  // shownFrom is the first character on screen: the top line, or in
  // pages the first on the page shown.
  const shownFrom = (m: TextMap, sc: HTMLElement) => {
    const box = sc.getBoundingClientRect()
    return paged ? firstShown(m, box.top + 1, box.left + 1) : firstShown(m, box.top + 1)
  }

  const where = useCallback((): EpubPosition => {
    const sc = scroller.current
    const room = sc ? (paged ? sc.scrollWidth - sc.clientWidth : sc.scrollHeight - sc.clientHeight) : 0
    const done = sc ? (paged ? sc.scrollLeft : sc.scrollTop) : 0
    return { chapter, at: sc && room > 0 ? Math.round(Math.min(1, Math.max(0, done / room)) * 10000) / 10000 : 0 }
  }, [chapter, paged])

  // atFraction goes a fraction of the way through the chapter: down it,
  // or to the page that far in.
  const atFraction = (at: number) => {
    const sc = scroller.current
    if (!sc) return
    if (!paged) {
      sc.scrollTop = at * Math.max(0, sc.scrollHeight - sc.clientHeight)
      return
    }
    const w = sc.clientWidth
    sc.scrollLeft = Math.round((at * Math.max(0, sc.scrollWidth - w)) / w) * w
  }

  // turn goes a page on (1) or back (-1), into the next or the last
  // chapter at its ends.
  const turn = (d: number) => {
    const sc = scroller.current
    if (!sc) return
    const w = sc.clientWidth
    const next = sc.scrollLeft + d * w
    if (next < -1) {
      if (chapter > 0) go(chapter - 1, { at: 1 })
      return
    }
    if (next > sc.scrollWidth - w + 1) {
      if (chapter < chapters.length - 1) go(chapter + 1, { at: 0 })
      return
    }
    sc.scrollLeft = Math.round(next / w) * w
    if (map.current) hold.current = shownFrom(map.current, sc)
  }
  const turnRef = useRef(turn)
  turnRef.current = turn

  // Pages: keys turn them (when nothing that takes keys has the focus),
  // and so does a swipe across.
  useEffect(() => {
    const sc = scroller.current
    if (!paged || !sc) return
    const key = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || t?.closest('input, textarea, select, [contenteditable], dialog')) return
      // Space on a button presses it.
      if (e.key === ' ' && t?.closest('button, a, [role="button"]')) return
      const d = e.key === 'ArrowRight' || e.key === 'PageDown' || (e.key === ' ' && !e.shiftKey) ? 1
        : e.key === 'ArrowLeft' || e.key === 'PageUp' || (e.key === ' ' && e.shiftKey) ? -1 : 0
      if (!d) return
      e.preventDefault()
      turnRef.current(d)
    }
    let from: { x: number; y: number } | null = null
    const start = (e: TouchEvent) => { from = e.touches.length === 1 ? { x: e.touches[0].clientX, y: e.touches[0].clientY } : null }
    const end = (e: TouchEvent) => {
      const t = e.changedTouches[0]
      if (!from || !t || getSelection()?.isCollapsed === false) return
      const dx = t.clientX - from.x
      const dy = t.clientY - from.y
      from = null
      if (Math.abs(dx) > 50 && Math.abs(dx) > 1.5 * Math.abs(dy)) turnRef.current(dx < 0 ? 1 : -1)
    }
    // The page's size for the columns, kept as the window changes.
    const size = () => {
      sc.style.setProperty('--page-w', `${sc.clientWidth}px`)
      sc.style.setProperty('--page-h', `${sc.clientHeight}px`)
    }
    size()
    const ro = new ResizeObserver(size)
    ro.observe(sc)
    window.addEventListener('keydown', key)
    sc.addEventListener('touchstart', start, { passive: true })
    sc.addEventListener('touchend', end)
    return () => {
      ro.disconnect()
      window.removeEventListener('keydown', key)
      sc.removeEventListener('touchstart', start)
      sc.removeEventListener('touchend', end)
    }
  }, [paged])

  // showOffset scrolls so the line holding a character is at the top.
  const showOffset = (offset: number) => {
    const sc = scroller.current
    const r = map.current?.range(offset, Math.min(offset + 1, map.current.text.length))
    if (!sc || !r) return
    showBox(r.getClientRects()[0] ?? r.getBoundingClientRect(), 0)
  }

  // showBox brings a box on the page into view: near px below the top,
  // or in pages, the page it is on.
  const showBox = (box: DOMRect, near: number) => {
    const sc = scroller.current
    if (!sc) return
    if (paged) {
      const w = sc.clientWidth
      sc.scrollLeft = Math.floor((box.left - sc.getBoundingClientRect().left + sc.scrollLeft + 1) / w) * w
    } else sc.scrollTop += box.top - sc.getBoundingClientRect().top - near
  }

  // report tells the screen how far through the book this is, and saves it
  // a moment after scrolling stops, with the first character on screen.
  const report = () => {
    if (on.current !== chapter) return
    const p = where()
    const percent = epubPercent(weights, p)
    onPosition(percent, chapters[p.chapter]?.title || `Part ${p.chapter + 1}`)
    save(() => {
      const sc = scroller.current
      const offset = sc && map.current ? shownFrom(map.current, sc) : -1
      return { position: offset >= 0 ? { ...p, offset } : p, percent }
    })
  }
  const reportRef = useRef(report)
  reportRef.current = report

  // Scrolling: one frame's work per frame; the place to hold is taken
  // when it stops; where settling the text left off (settled) the place
  // held stays, or it would go back a little with each larger size.
  const settled = useRef(-1)
  const onScroll = () => {
    clearTimeout(still.current)
    still.current = window.setTimeout(() => {
      const sc = scroller.current
      if (!sc || (paged ? sc.scrollLeft : sc.scrollTop) === settled.current) return
      settled.current = -1
      if (map.current) hold.current = shownFrom(map.current, sc)
    }, 150)
    if (frame.current) return
    frame.current = requestAnimationFrame(() => {
      frame.current = 0
      reportRef.current()
    })
  }
  useEffect(() => () => {
    cancelAnimationFrame(frame.current)
    clearTimeout(still.current)
  }, [])
  // The chapter's size changes when its pictures and fonts arrive or the
  // text size or width changes: the place held stays at the top. Pages
  // keep their height: there it is the columns' width that tells.
  const settle = useRef(() => {})
  useEffect(() => {
    const el = page.current
    const sc = scroller.current
    if (!el || !sc) return
    const size = () => (paged ? `${sc.clientWidth} ${sc.scrollWidth}` : '') + ` ${el.offsetHeight}`
    let last = size()
    const check = () => {
      const now = size()
      if (now === last) return
      last = now
      if (hold.current < 0) return
      showOffset(hold.current)
      settled.current = paged ? sc.scrollLeft : sc.scrollTop
    }
    settle.current = check
    const ro = new ResizeObserver(check)
    ro.observe(el)
    if (paged) {
      el.addEventListener('load', check, true)
      document.fonts?.addEventListener('loadingdone', check)
    }
    return () => {
      ro.disconnect()
      el.removeEventListener('load', check, true)
      document.fonts?.removeEventListener('loadingdone', check)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => settle.current(), [look])

  const go = (n: number, to?: { at?: number; offset?: number; target?: string }) => {
    if (n < 0 || n >= chapters.length) return
    if (n !== chapter || on.current !== n) {
      pending.current = to ?? { at: 0 }
      setChapter(n)
      return
    }
    // In this chapter: move at once.
    const sc = scroller.current
    const el = to?.target ? page.current?.querySelector(`[id="${CSS.escape(to.target)}"]`) : null
    if (el) showBox(el.getBoundingClientRect(), 0)
    else if (to?.offset !== undefined && to.offset >= 0) showOffset(to.offset)
    else if (sc) atFraction(to?.at ?? 0)
  }

  // A selection inside the chapter becomes a possible highlight.
  useEffect(() => {
    const check = () => {
      const el = page.current
      const sel = getSelection()
      if (!el || !sel || sel.isCollapsed || !sel.rangeCount) return onSelect(null)
      const r = sel.getRangeAt(0)
      if (!el.contains(r.commonAncestorContainer)) return onSelect(null)
      const off = new TextMap(el).offsets(r)
      const quote = sel.toString().trim()
      if (!off || !quote) return onSelect(null)
      onSelect({ anchor: { chapter, start: off.start, end: off.end }, quote, rect: r.getBoundingClientRect(), from: { node: r.startContainer, offset: r.startOffset } })
    }
    let t = 0
    const later = () => {
      clearTimeout(t)
      t = window.setTimeout(check, 250)
    }
    document.addEventListener('selectionchange', later)
    return () => {
      clearTimeout(t)
      document.removeEventListener('selectionchange', later)
    }
  }, [chapter, onSelect])

  // Links inside the book, and clicks on marks.
  const click = (e: React.MouseEvent) => {
    const t = e.target as HTMLElement
    const a = t.closest('a')
    if (a?.dataset.chapter !== undefined) {
      e.preventDefault()
      const target = (a.getAttribute('href') ?? '').replace(/^#/, '')
      onJump?.()
      go(Number(a.dataset.chapter), target ? { target } : { at: 0 })
      return
    }
    if (getSelection()?.isCollapsed === false) return
    const m = t.closest('mark[data-mark]') as HTMLElement | null
    const found = m && marks.find((x) => String(x.id) === m.dataset.mark)
    if (found) onMark(found)
    else if (paged && !reading && scroller.current) {
      // In pages, a tap near a side turns the page that way.
      const box = scroller.current.getBoundingClientRect()
      const x = (e.clientX - box.left) / box.width
      if (x < 0.25) turn(-1)
      else if (x > 0.75) turn(1)
    } else onTap?.({ x: e.clientX, y: e.clientY, target: t })
  }

  // segmentsFrom are the pieces to read aloud of chapter chap, whose text
  // is under el: from the top, from the first one on screen, or from the
  // sentence holding an offset in the chapter's text.
  const segmentsFrom = (from: 'top' | 'screen' | number, chap: number, el: Node, show: (chap: number) => Promise<void>): Segment[] => {
    const sc = scroller.current
    if (!sc) return []
    const map = new TextMap(el)
    const pieces = sentences(map.text, opened.language || 'en')
    const top = sc.getBoundingClientRect().top + 8
    let first = 0
    if (typeof from === 'number') {
      first = pieces.findIndex((p) => p.end > from)
    } else if (from === 'screen') {
      first = pieces.findIndex((p) => {
        const r = map.range(p.start, p.end)
        if (!r) return false
        const b = r.getBoundingClientRect()
        return paged ? b.right > sc.getBoundingClientRect().left + 1 : b.bottom > top
      })
    }
    if (first < 0) first = 0
    return pieces.slice(first).map((p) => ({
      text: p.text,
      key: `${chap}:${p.start}`,
      ranges: () => {
        const r = on.current === chap && page.current?.isConnected ? new TextMap(page.current).range(p.start, p.end) : null
        return r ? [r] : []
      },
      show: () => show(chap),
    }))
  }

  // offsetOf is where from is in the chapter's text, or -1 off the text.
  const offsetOf = (from: From): number => {
    const el = page.current
    const at = 'node' in from ? from : caretAt(from.x, from.y)
    if (!el || !at || !el.contains(at.node)) return -1
    return new TextMap(el).offsetOf(at.node, at.offset)
  }

  useImperativeHandle(ref, (): ViewHandle => ({
    goToMark: (m) => {
      const a = m.anchor as EpubAnchor
      const show = () => {
        const el = page.current?.querySelector(`mark[data-mark="${m.id}"]`)
        if (el) showBox(el.getBoundingClientRect(), (scroller.current?.clientHeight ?? 0) / 3)
      }
      if (a.chapter === chapter) show()
      else {
        pending.current = { at: 0 }
        drawn.current = () => requestAnimationFrame(show)
        setChapter(a.chapter)
      }
    },
    place: () => {
      const p = where()
      const sc = scroller.current
      const offset = sc && map.current ? shownFrom(map.current, sc) : -1
      const percent = epubPercent(weights, p)
      const title = chapters[p.chapter]?.title || `Part ${p.chapter + 1}`
      return { position: offset >= 0 ? { ...p, offset } : p, percent, label: `${title} · ${Math.round(percent)}%` }
    },
    goToPlace: (p) => {
      if ('chapter' in p) go(p.chapter, { at: p.at, offset: p.offset })
    },
    goToFound: (f) => {
      const show = () => {
        const sc = scroller.current
        const m = map.current
        if (!sc || !m) return
        const at = locate(m.text, markedWords(f.text, f.marks), f.offset, f.length)
        const r = m.range(at.start, at.end)
        if (!r) return
        showFound([r])
        const box = r.getBoundingClientRect()
        showBox(box, Math.min(96, sc.clientHeight / 4))
      }
      if (f.chapter === chapter) show()
      else {
        pending.current = { offset: f.offset }
        drawn.current = () => requestAnimationFrame(show)
        setChapter(f.chapter)
      }
    },
    goToEntry: (e) => {
      if ('chapter' in e) go(e.chapter, e.fragment ? { target: e.fragment } : { at: 0 })
    },
    readSource: (from?: From): ReadSource | null => {
      const offset = from ? offsetOf(from) : -1
      if (from && offset < 0) return null
      let at = chapter
      let first = true
      // reading is the chapter reading is in: the view goes on with it
      // when it comes to another, and stays where one turns meanwhile.
      let reading = at
      const show = async (chap: number) => {
        if (chap === reading) return
        reading = chap
        if (on.current === chap) return
        await new Promise<void>((done) => {
          aloudWaits.current = () => {
            aloudWaits.current = null
            done()
          }
          pending.current = { at: 0 }
          setChapter(chap)
        })
      }
      return {
        next: async () => {
          if (first) {
            first = false
            return page.current ? segmentsFrom(from ? offset : 'screen', at, page.current, show) : []
          }
          // The next chapter's words, the view still on this one.
          at += 1
          while (at < chapters.length && !chapters[at].linear) at += 1
          if (at >= chapters.length) return null
          let text = cache.current.get(at)
          if (text === undefined) {
            text = (await readerApi.chapter(id, at)).html
            cache.current.set(at, text)
          }
          return segmentsFrom('top', at, DOMPurify.sanitize(text, CLEAN) ?? document.createDocumentFragment(), show)
        },
      }
    },
    scroller: () => scroller.current,
  }))

  return (
    <div className={`reader-scroll${paged ? ' epub-pages' : ''}`} ref={scroller} onScroll={onScroll} data-flow={flow}>
      <ErrorText error={error} />
      {!!error && <Button onClick={() => setTries(tries + 1)}>Try again</Button>}
      {html === null && !error && <Loading />}
      <article className="reader-page epub" ref={page} onClick={click} lang={opened.language || undefined} aria-label="Chapter" />
      {html !== null && paged && <PageNumber scroller={scroller} />}
      {html !== null && !paged && (
        <nav className="reader-chapter-nav" aria-label="Chapters">
          <Button icon="back" disabled={chapter === 0} onClick={() => go(chapter - 1, { at: 0 })}>Previous chapter</Button>
          <span className="muted">{chapter + 1} / {chapters.length}</span>
          <Button kind="primary" disabled={chapter >= chapters.length - 1} onClick={() => go(chapter + 1, { at: 0 })}>Next chapter</Button>
        </nav>
      )}
    </div>
  )
}

// PageNumber is the page of the chapter shown, in pages: "3 / 12".
function PageNumber({ scroller }: { scroller: React.RefObject<HTMLDivElement | null> }) {
  const [n, setN] = useState({ at: 1, of: 1 })
  useEffect(() => {
    const sc = scroller.current
    if (!sc) return
    const count = () => {
      const w = Math.max(1, sc.clientWidth)
      setN({ at: Math.round(sc.scrollLeft / w) + 1, of: Math.max(1, Math.round(sc.scrollWidth / w)) })
    }
    count()
    sc.addEventListener('scroll', count, { passive: true })
    const ro = new ResizeObserver(count)
    ro.observe(sc)
    return () => {
      sc.removeEventListener('scroll', count)
      ro.disconnect()
    }
  }, [scroller])
  return <span className="reader-pageno" aria-live="polite">{n.at} / {n.of}</span>
}
