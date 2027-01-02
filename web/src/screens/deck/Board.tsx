// One board: its stacks side by side (each scrolling on its own; on a
// phone one stack fills the width and they snap sideways), cards moved
// by dragging (mouse, finger after a long press) or the keyboard (Space
// picks a card or stack up, the arrows move it, Space drops it, Escape
// puts it back). Every change shows at once (optimistic) and is undone
// if the server refuses; changes by others arrive through the event
// stream and are merged in (board.ts).
import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react'
import { ApiError } from '../../api/client'
import { onCatchUp } from '../../lib/events'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useSeen } from '../../lib/seen'
import { useKept } from '../../lib/kept'
import { useTitle } from '../../lib/title'
import { NavToggle } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { NoAccess } from '../../shell/noaccess'
import { ask, Button, Empty, IconButton, Loading, toast } from '../../ui/ui'
import { closePanel } from '../../ui/leave'
import { afterFor, cardsIn, filterCount, hold, matches, merge, moveCard, moveStack, noFilter, passes, stacksOf, type CardFilter, type Pending } from './board'
import { BoardPanel } from './BoardPanel'
import { CardPanel } from './CardPanel'
import { dapi, type Board, type BoardView, type Card, type Change, type Stack } from './dapi'
import { MoveCardDialog } from './dialogs'
import { FilterChips, FilterDialog } from './Filter'
import { startDrag, type Drop } from './drag'
import { CardTile, StackList } from './Stack'

type Props = {
  id: number
  cardId: number
  me: number
  // summary: the board as the navigation has it (for the move dialog's
  // list of boards and the board's menu).
  summary?: Board
  listen: (f: ((c: Change) => void) | null) => void
  onBoardMenu: (e: React.MouseEvent, b: Board) => void
  onBoardsChanged: () => Promise<void>
}

// Grabbed is what the keyboard (or a drag) is moving and where it would go.
type Moving = { kind: 'card'; id: number; drop: Drop | null } | { kind: 'stack'; id: number; drop: Drop | null }

export function BoardScreen({ id, cardId, me, summary, listen, onBoardMenu, onBoardsChanged }: Props) {
  const [view, setView] = useSeen<BoardView | null>(`board:${id}`, null)
  // fresh: the board the server has answered for since it was opened. One
  // drawn from memory cannot say that a card is gone.
  const [fresh, setFresh] = useState(0)
  const [error, setError] = useState<unknown>(null)
  const [filter, setFilter] = useKept('cards', '')
  const [cardFilter, setCardFilter] = useKept<CardFilter>('cardFilter', noFilter)
  const [filtering, setFiltering] = useState(false)
  const [showArchived, setShowArchived] = useKept('archived', false)
  const [archived, setArchived] = useState<Card[] | null>(null)
  const [moving, setMoving] = useState<Moving | null>(null)
  const [keyMove, setKeyMove] = useState(false)
  const [announce, setAnnounce] = useState('')
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [panel, setPanel] = useState(false)
  const [moveDialog, setMoveDialog] = useState<Card | null>(null)
  const [boards, setBoards] = useState<Board[]>([])
  const [adding, setAdding] = useState<number | null>(null)
  const [newStack, setNewStack] = useState(false)
  const [renaming, setRenaming] = useState<number | null>(null)
  // detailTick: the open card's comments, files or history changed.
  const [detailTick, setDetailTick] = useState(0)
  const pending = useRef<Pending>(new Map())
  const scroller = useRef<HTMLDivElement>(null)

  const load = useCallback(async () => {
    try {
      setView(await dapi.board(id))
      setFresh(id)
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [id, setView])
  useEffect(() => { void load() }, [load])
  // The stream is back after failing: what changed meanwhile was not sent.
  useEffect(() => onCatchUp(() => { void load(); setDetailTick((n) => n + 1) }), [load])
  useUsable(view !== null || !!error)
  useTitle(view && `${view.board.title} - Deck`)

  // Changes by anyone, merged in as they come.
  const cardRef = useRef(cardId)
  cardRef.current = cardId
  useEffect(() => {
    listen((c) => {
      if (c.board !== id) {
        // A card moved here from another board arrives with this board's id.
        return
      }
      if (c.gone) {
        // One's own delete has already left the board.
        if (c.by === me) return
        toast('This board is no longer available to you')
        navigate('/deck', true)
        return
      }
      if (c.reload || c.acl) {
        void load()
        return
      }
      hold(pending.current, c)
      setView((v) => (v ? dropGhosts(merge(v, c, pending.current), c, me) : v))
      if (c.detail && c.detail === cardRef.current) setDetailTick((n) => n + 1)
      if (c.removed?.cards?.includes(cardRef.current)) navigate(`/deck/board/${id}`, true)
    })
    return () => listen(null)
  }, [id, me, listen, load])

  useEffect(() => {
    if (!showArchived) { setArchived(null); return }
    void dapi.archived(id).then(setArchived, (e) => toast(e instanceof ApiError ? e.message : 'Could not read archived cards'))
  }, [showArchived, id, view?.cards])

  // A link to a card that is neither on the board nor in its archive (it
  // was deleted): said over the board, whose address it then is.
  // Only as the address is opened: a card archived while open is not one.
  const arrived = useRef(0)
  useEffect(() => {
    if (!cardId || !view || fresh !== id || arrived.current === cardId) return
    if (view.cards.some((c) => c.id === cardId)) { arrived.current = cardId; return }
    let live = true
    void dapi.archived(id).then((list) => {
      if (!live) return
      arrived.current = cardId
      if (list.some((c) => c.id === cardId)) setShowArchived(true)
      else {
        toast("This card doesn't exist any more")
        navigate(`/deck/board/${id}`, true)
      }
    }, () => {})
    return () => { live = false }
  }, [cardId, view, id, fresh])

  // The boards a card may move to (for the move dialog).
  useEffect(() => {
    if (moveDialog) void dapi.boards().then((bs) => setBoards(bs.filter((b) => !b.deletedAt && !b.archived && b.perm.edit)))
  }, [moveDialog])

  const labels = useMemo(() => new Map((view?.labels ?? []).map((l) => [l.id, l])), [view?.labels])
  const words = useMemo(() => filter.toLowerCase().split(/\s+/).filter(Boolean), [filter])
  const stacks = useMemo(() => (view ? stacksOf(view) : []), [view])
  const shown = useCallback((stackId: number): Card[] => {
    if (!view) return []
    const list = showArchived ? (archived ?? []).filter((c) => c.stackId === stackId).sort((a, b) => a.position - b.position) : cardsIn(view, stackId)
    const now = Date.now()
    return list.filter((c) => matches(c, words, (l) => labels.get(l)?.title ?? '') && passes(c, cardFilter, now))
  }, [view, showArchived, archived, words, labels, cardFilter])
  // While cards are left out, a drop's place among those shown is not
  // its place in the stack: moving waits until the filter is cleared.
  const narrowed = words.length > 0 || filterCount(cardFilter) > 0

  const perm = view?.board.perm
  const canEdit = !!perm?.edit && !view?.board.archived && !showArchived
  const canManage = !!perm?.manage && !view?.board.archived

  // run applies a change to cards at once, then sends it; the answer (or
  // a reload, if it failed) puts the board right. Says whether it was
  // taken; a failure is shown here.
  const run = async (ids: number[], local: (v: BoardView) => BoardView, send: () => Promise<Card[] | void>, failed = 'That did not work') => {
    ids.forEach((i) => pending.current.set(i, pending.current.get(i)))
    setView((v) => (v ? local(v) : v))
    try {
      const cards = await send()
      const meanwhile = ids.flatMap((i) => pending.current.get(i) ?? [])
      ids.forEach((i) => pending.current.delete(i))
      setView((v) => (v ? merge(v, { board: id, by: me, cards: [...(cards ?? []), ...meanwhile], removed: {} }) : v))
      return true
    } catch (e) {
      ids.forEach((i) => pending.current.delete(i))
      toast(e instanceof ApiError ? e.message : failed)
      void load()
      return false
    }
  }

  const doMoveCard = (card: Card, stackId: number, after: number) =>
    run([card.id], (v) => moveCard(v, card.id, stackId, after), async () => (await dapi.moveCard(card.id, stackId, after)).cards)

  const doMoveStack = async (stackId: number, after: number) => {
    setView((v) => (v ? moveStack(v, stackId, after) : v))
    try {
      const moved = await dapi.moveStack(stackId, after)
      setView((v) => (v ? merge(v, { board: id, by: me, stacks: moved, removed: {} }) : v))
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'The stack was not moved')
      void load()
    }
  }

  // dropAt finishes a move (by pointer or keyboard).
  const dropAt = (m: Moving, d: Drop | null) => {
    if (!view || !d) return
    if (m.kind === 'card' && 'stack' in d) {
      const card = view.cards.find((c) => c.id === m.id)
      if (!card) return
      const list = cardsIn(view, d.stack)
      const after = afterFor(list, card.id, d.index)
      const at = list.findIndex((c) => c.id === card.id)
      const prev = at > 0 ? list[at - 1].id : 0
      if (d.stack === card.stackId && after === prev) return
      void doMoveCard(card, d.stack, after)
    } else if (m.kind === 'stack' && !('stack' in d)) {
      const after = afterFor(stacks, m.id, d.index)
      const at = stacks.findIndex((s) => s.id === m.id)
      if (after === (at > 0 ? stacks[at - 1].id : 0)) return
      void doMoveStack(m.id, after)
    }
  }

  const cardPointer = (card: Card) => (e: PointerEvent<HTMLElement>) => {
    if (!canEdit || narrowed) return
    startDrag(e, {
      kind: 'card', el: e.currentTarget, scroller: scroller.current,
      onStart: () => setMoving({ kind: 'card', id: card.id, drop: null }),
      onOver: (d) => setMoving((m) => (m ? { ...m, drop: d } : m)),
      onDrop: (d) => { setMoving(null); dropAt({ kind: 'card', id: card.id, drop: d }, d) },
    })
  }
  const stackPointer = (st: Stack) => (e: PointerEvent<HTMLElement>) => {
    if (!canManage || (e.target as HTMLElement).closest('button,input')) return
    startDrag(e, {
      kind: 'stack', el: e.currentTarget.closest('.deck-stack') as HTMLElement, scroller: scroller.current,
      onStart: () => setMoving({ kind: 'stack', id: st.id, drop: null }),
      onOver: (d) => setMoving((m) => (m ? { ...m, drop: d } : m)),
      onDrop: (d) => { setMoving(null); dropAt({ kind: 'stack', id: st.id, drop: d }, d) },
    })
  }

  // Keyboard moves: Space picks up, arrows aim, Space or Enter drops.
  const cardKey = (card: Card) => (e: KeyboardEvent<HTMLElement>) => {
    if (e.target !== e.currentTarget || !view) return
    const grabbed = keyMove && moving?.kind === 'card' && moving.id === card.id
    if (!grabbed) {
      if (e.key === 'Enter') { e.preventDefault(); open(card) }
      if (e.key === ' ' && canEdit && !narrowed) {
        e.preventDefault()
        const list = cardsIn(view, card.stackId)
        const at = list.findIndex((c) => c.id === card.id)
        setKeyMove(true)
        setMoving({ kind: 'card', id: card.id, drop: { stack: card.stackId, index: at } })
        setAnnounce(`${card.title} picked up. Arrows move it, Space drops it, Escape cancels.`)
      }
      return
    }
    const d = moving!.drop as { stack: number; index: number }
    const si = stacks.findIndex((s) => s.id === d.stack)
    const others = cardsIn(view, d.stack).filter((c) => c.id !== card.id)
    // The aim in "others" places, kept within the stack.
    let k = d.index > others.length ? others.length : d.index
    let stack = d.stack
    switch (e.key) {
      case 'ArrowUp': k = Math.max(0, k - 1); break
      case 'ArrowDown': k = Math.min(others.length, k + 1); break
      case 'ArrowLeft': if (si > 0) { stack = stacks[si - 1].id; k = Math.min(k, cardsIn(view, stack).length) } break
      case 'ArrowRight': if (si < stacks.length - 1) { stack = stacks[si + 1].id; k = Math.min(k, cardsIn(view, stack).length) } break
      case ' ': case 'Enter': {
        e.preventDefault()
        setKeyMove(false)
        setMoving(null)
        const target = cardsIn(view, d.stack).filter((c) => c.id !== card.id)
        const after = d.index === 0 ? 0 : target[Math.min(d.index, target.length) - 1].id
        const prevList = cardsIn(view, card.stackId)
        const at = prevList.findIndex((c) => c.id === card.id)
        if (!(d.stack === card.stackId && after === (at > 0 ? prevList[at - 1].id : 0))) void doMoveCard(card, d.stack, after)
        setAnnounce(`${card.title} dropped.`)
        requestAnimationFrame(() => document.querySelector<HTMLElement>(`[data-card="${card.id}"] .deck-card`)?.focus())
        return
      }
      case 'Escape': setKeyMove(false); setMoving(null); setAnnounce('Move cancelled.'); return
      default: return
    }
    e.preventDefault()
    setMoving({ kind: 'card', id: card.id, drop: { stack, index: k } })
    const name = stacks.find((s) => s.id === stack)?.title ?? ''
    setAnnounce(`Position ${k + 1} of ${(stack === d.stack ? others.length : cardsIn(view, stack).length) + 1} in ${name}`)
  }
  const stackKey = (st: Stack) => (e: KeyboardEvent<HTMLElement>) => {
    const grabbed = keyMove && moving?.kind === 'stack' && moving.id === st.id
    const others = stacks.filter((s) => s.id !== st.id)
    if (!grabbed) {
      if (e.key === ' ' && canManage) {
        e.preventDefault()
        setKeyMove(true)
        setMoving({ kind: 'stack', id: st.id, drop: { index: stacks.findIndex((s) => s.id === st.id) } })
        setAnnounce(`${st.title} picked up. Left and right move it, Space drops it.`)
      }
      return
    }
    const d = moving!.drop as { index: number }
    let k = d.index
    switch (e.key) {
      case 'ArrowLeft': k = Math.max(0, k - 1); break
      case 'ArrowRight': k = Math.min(others.length, k + 1); break
      case ' ': case 'Enter': {
        e.preventDefault()
        setKeyMove(false)
        setMoving(null)
        const after = k === 0 ? 0 : others[k - 1].id
        const at = stacks.findIndex((s) => s.id === st.id)
        if (after !== (at > 0 ? stacks[at - 1].id : 0)) void doMoveStack(st.id, after)
        setAnnounce(`${st.title} dropped.`)
        return
      }
      case 'Escape': setKeyMove(false); setMoving(null); return
      default: return
    }
    e.preventDefault()
    setMoving({ kind: 'stack', id: st.id, drop: { index: k } })
    setAnnounce(`Position ${k + 1} of ${stacks.length}`)
  }

  const open = (c: Card) => navigate(`/deck/board/${id}/card/${c.id}`, !!cardId)

  // addCard says whether the card was added (its title is given back to
  // the field if not).
  const addCard = async (stackId: number, title: string) => {
    if (!title.trim() || !view) return true
    const temp = -Date.now()
    const list = cardsIn(view, stackId)
    const ghost: Card = { id: temp, boardId: id, stackId, title, description: '', position: (list.at(-1)?.position ?? 0) + 1024, archived: false,
      labels: [], assignees: [], comments: 0, attachments: 0, links: 0, createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(), version: 0 }
    setView((v) => (v ? { ...v, cards: [...v.cards, ghost] } : v))
    try {
      const c = await dapi.createCard(stackId, title)
      setView((v) => (v ? merge({ ...v, cards: v.cards.filter((x) => x.id !== temp) }, { board: id, by: me, cards: [c], removed: {} }) : v))
      return true
    } catch (e) {
      setView((v) => (v ? { ...v, cards: v.cards.filter((x) => x.id !== temp) } : v))
      toast(e instanceof ApiError ? e.message : 'The card was not added')
      return false
    }
  }

  const deleteCard = (c: Card) => run([c.id], (v) => ({ ...v, cards: v.cards.filter((x) => x.id !== c.id) }), async () => {
    await dapi.deleteCard(c.id)
    if (cardId === c.id) navigate(`/deck/board/${id}`, true)
    toast(`${c.title} deleted`, { label: 'Undo', run: () => void run([c.id], (v) => v, async () => [await dapi.restoreCard(c.id)]) })
  })
  const setArchivedCard = (c: Card, on: boolean) => run([c.id], (v) => ({ ...v, cards: v.cards.map((x) => (x.id === c.id ? { ...x, archived: on } : x)) }), async () => {
    const r = await dapi.updateCard(c.id, { archived: on })
    if (on) toast(`${c.title} archived`, { label: 'Undo', run: () => void setArchivedCard(r, false) })
    if (showArchived) setArchived(await dapi.archived(id))
    return [r]
  })
  const cardMenu = (c: Card) => (e: React.MouseEvent) => {
    e.preventDefault()
    e.stopPropagation()
    const mine = c.assignees.some((a) => a.kind === 'user' && a.id === me)
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Open', icon: 'info', run: () => open(c) },
      { label: mine ? 'Unassign myself' : 'Assign to me', icon: 'user', hidden: !canEdit, run: () => void run([c.id], (v) => v, async () => [await dapi.setAssignees(c.id, mine
        ? c.assignees.filter((a) => !(a.kind === 'user' && a.id === me))
        : [...c.assignees, { kind: 'user', id: me }])]) },
      { label: c.doneAt ? 'Mark as not done' : 'Mark as done', icon: 'check', hidden: !canEdit, run: () => void run([c.id],
        (v) => ({ ...v, cards: v.cards.map((x) => (x.id === c.id ? { ...x, doneAt: c.doneAt ? undefined : new Date().toISOString() } : x)) }),
        async () => [await dapi.updateCard(c.id, { done: !c.doneAt })]) },
      { label: 'Move card', icon: 'move', hidden: !canEdit, run: () => setMoveDialog(c) },
      { label: c.archived ? 'Unarchive card' : 'Archive card', icon: c.archived ? 'unarchive' : 'archive', hidden: !perm?.edit || !!view?.board.archived, run: () => void setArchivedCard(c, !c.archived) },
      'sep',
      { label: 'Delete card', icon: 'trash', danger: true, hidden: !canEdit, run: () => void deleteCard(c) },
    ] })
  }

  const stackMenu = (st: Stack) => (e: React.MouseEvent) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Rename stack', icon: 'pencil', hidden: !canManage, run: () => setRenaming(st.id) },
      { label: 'Archive all cards', icon: 'archive', hidden: !canEdit, run: async () => {
        if (!(await ask(`Archive every card in ${st.title}?`, 'Archive all', false))) return
        try {
          const r = await dapi.archiveStack(st.id)
          setView((v) => (v ? { ...v, cards: v.cards.filter((c) => c.stackId !== st.id) } : v))
          toast(`${r.count} ${r.count === 1 ? 'card' : 'cards'} archived`)
        } catch (err) {
          toast(err instanceof ApiError ? err.message : 'Not archived')
        }
      } },
      'sep',
      { label: 'Delete stack', icon: 'trash', danger: true, hidden: !canManage, run: async () => {
        setView((v) => (v ? { ...v, stacks: v.stacks.filter((s) => s.id !== st.id) } : v))
        try {
          await dapi.deleteStack(st.id)
          toast(`${st.title} deleted`, { label: 'Undo', run: async () => {
            try { await dapi.restoreStack(st.id) } catch (err) { toast(err instanceof ApiError ? err.message : 'Not restored') }
            void load()
          } })
        } catch (err) {
          toast(err instanceof ApiError ? err.message : 'Not deleted')
          void load()
        }
      } },
    ] })
  }

  // A later read that fails leaves the board, and what is being written on
  // it, where it is, unless the board is no longer this account's to see.
  if (error && (!view || (error instanceof ApiError && [403, 404].includes(error.status)))) {
    return (
      <div className="deck-page">
        <div className="deck-head"><NavToggle /><h1>Deck</h1></div>
        <NoAccess what="board" error={error} />
      </div>
    )
  }
  if (!view) return <div className="deck-page"><div className="deck-head"><NavToggle /></div><Loading /></div>
  const b = view.board
  const openCard = cardId ? view.cards.find((c) => c.id === cardId) ?? archived?.find((c) => c.id === cardId) : undefined
  const dragId = moving?.kind === 'card' ? moving.id : 0
  const stackDrop = moving?.kind === 'stack' && moving.drop && !('stack' in moving.drop) ? moving.drop.index : null
  return (
    <div className={`deck-page deck-board${moving && !keyMove ? ' is-dragging' : ''}`} style={{ ['--board' as string]: '#' + b.color }}>
      <div className="deck-head">
        <NavToggle />
        <span className="deck-dot big" style={{ background: '#' + b.color }} />
        <h1>{b.title}</h1>
        {b.archived && <span className="badge">Archived</span>}
        <div className="deck-head-tools">
          <input className="deck-filter" type="search" placeholder="Search cards" aria-label="Search cards" value={filter} onChange={(e) => setFilter(e.target.value)} />
          <IconButton icon="filter" label={filterCount(cardFilter) ? `Filter cards (${filterCount(cardFilter)} on)` : 'Filter cards'} aria-pressed={filterCount(cardFilter) > 0}
            onClick={() => setFiltering(true)} />
          {canManage && <IconButton icon="columnAdd" label="Add stack" onClick={() => setNewStack(true)} />}
          <IconButton icon={showArchived ? 'unarchive' : 'archive'} label={showArchived ? 'Show active cards' : 'Show archived cards'} aria-pressed={showArchived}
            onClick={() => setShowArchived((x) => !x)} />
          <IconButton icon="people" label="Board details" aria-pressed={panel} onClick={() => { setPanel((x) => !x); if (cardId) navigate(`/deck/board/${id}`, true) }} />
          {summary && <IconButton icon="more" label="Board actions" onClick={(e) => onBoardMenu(e, summary)} />}
        </div>
      </div>
      {filterCount(cardFilter) > 0 && <FilterChips view={view} me={me} filter={cardFilter} onChange={setCardFilter} />}
      <div className="sr-only" aria-live="assertive">{announce}</div>
      <div className="deck-stacks" ref={scroller}>
        {stacks.length === 0 && !newStack && (
          <Empty icon="deck" text="No stacks yet">{canManage && <Button kind="primary" icon="plus" onClick={() => setNewStack(true)}>Add stack</Button>}</Empty>
        )}
        {stacks.map((st, si) => {
          const list = shown(st.id)
          const over = moving?.kind === 'card' && moving.drop && 'stack' in moving.drop && moving.drop.stack === st.id
            ? (keyMove ? keyIndex(list, moving.id, moving.drop.index) : moving.drop.index) : null
          return (
            <section key={st.id} className={`deck-stack${moving?.kind === 'stack' && moving.id === st.id ? ' dragging' : ''}${stackDrop === si ? ' drop-before' : ''}${stackDrop === stacks.length && si === stacks.length - 1 ? ' drop-after' : ''}`}
              aria-label={st.title} data-stack={st.id}>
              <header className="deck-stack-head" onPointerDown={stackPointer(st)}>
                {renaming === st.id ? (
                  <form className="deck-inline" onSubmit={async (e) => {
                    e.preventDefault()
                    const t = new FormData(e.currentTarget).get('title') as string
                    setRenaming(null)
                    if (!t.trim() || t === st.title) return
                    setView((v) => (v ? { ...v, stacks: v.stacks.map((s) => (s.id === st.id ? { ...s, title: t } : s)) } : v))
                    try { await dapi.renameStack(st.id, t) } catch (err) { toast(err instanceof ApiError ? err.message : 'Not renamed'); void load() }
                  }}>
                    <input name="title" defaultValue={st.title} aria-label="Stack title" maxLength={100} autoFocus onBlur={(e) => e.currentTarget.form?.requestSubmit()}
                      onKeyDown={(e) => { if (e.key === 'Escape') setRenaming(null) }} />
                  </form>
                ) : (
                  <h2 tabIndex={canManage ? 0 : -1} onKeyDown={stackKey(st)} onDoubleClick={() => canManage && setRenaming(st.id)}
                    aria-roledescription={canManage ? 'Stack, press Space to move' : undefined}>{st.title}</h2>
                )}
                <span className="deck-count">{list.length}</span>
                {(canEdit || canManage) && <IconButton icon="more" label={`Actions for ${st.title}`} onClick={stackMenu(st)} />}
              </header>
              <StackList stackId={st.id} cards={list} over={over}
                tile={(c) => (
                  <CardTile card={c} labels={labels} canEdit={canEdit && c.id > 0} dragging={c.id === dragId && !keyMove} grabbed={c.id === dragId && keyMove}
                    onOpen={() => c.id > 0 && open(c)} onMenu={cardMenu(c)} onPointerDown={cardPointer(c)} onKeyDown={cardKey(c)} />
                )} />
              {canEdit && (adding === st.id ? (
                <form className="deck-add-card" onSubmit={(e) => {
                  e.preventDefault()
                  const input = e.currentTarget.elements.namedItem('title') as HTMLTextAreaElement
                  const title = input.value
                  void addCard(st.id, title).then((added) => { if (!added && !input.value) input.value = title })
                  input.value = ''
                }}>
                  <textarea name="title" aria-label="Card title" placeholder="Card title" maxLength={255} autoFocus rows={2}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); e.currentTarget.form?.requestSubmit() }
                      if (e.key === 'Escape') setAdding(null)
                    }} />
                  <div className="deck-add-actions">
                    <Button type="submit" kind="primary">Add card</Button>
                    <IconButton icon="x" label="Close" type="button" onClick={() => setAdding(null)} />
                  </div>
                </form>
              ) : (
                <button type="button" className="deck-add-button" onClick={() => setAdding(st.id)}><span aria-hidden>+</span> Add card</button>
              ))}
            </section>
          )
        })}
        {newStack && (
          <section className="deck-stack deck-stack-new" aria-label="New stack">
            <form className="deck-inline" onSubmit={async (e) => {
              e.preventDefault()
              const input = e.currentTarget.elements.namedItem('title') as HTMLInputElement
              const t = input.value
              if (!t.trim()) return
              input.value = ''
              try {
                const st = await dapi.createStack(id, t)
                setView((v) => (v ? merge(v, { board: id, by: me, stacks: [st], removed: {} }) : v))
              } catch (err) {
                if (!input.value) input.value = t
                toast(err instanceof ApiError ? err.message : 'The stack was not added')
              }
            }}>
              <input name="title" aria-label="Stack title" placeholder="Stack title" maxLength={100} autoFocus onKeyDown={(e) => { if (e.key === 'Escape') setNewStack(false) }} />
              <div className="deck-add-actions">
                <Button type="submit" kind="primary">Add stack</Button>
                <IconButton icon="x" label="Close" type="button" onClick={() => setNewStack(false)} />
              </div>
            </form>
          </section>
        )}
      </div>

      {openCard && (
        <CardPanel key={openCard.id} card={openCard} view={view} me={me} tick={detailTick} canEdit={!!perm?.edit && !b.archived}
          onClose={() => closePanel(`/deck/board/${id}`)}
          onChange={(ids, local, send) => run(ids, local, send)}
          onMenu={cardMenu(openCard)} />
      )}
      {!openCard && panel && <BoardPanel view={view} me={me} onClose={() => setPanel(false)} onChanged={async () => { await load(); await onBoardsChanged() }} />}
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <FilterDialog open={filtering} view={view} me={me} filter={cardFilter} onChange={setCardFilter} onClose={() => setFiltering(false)} />
      <MoveCardDialog open={!!moveDialog} boards={boards} from={id} onClose={() => setMoveDialog(null)}
        onMove={async (stack) => {
          const c = moveDialog!
          await run([c.id], (v) => v, async () => {
            const { cards, leftOff } = await dapi.moveCard(c.id, stack, 0)
            if (leftOff) toast(leftOff === 1 ? '1 attachment was left off: the person who added it cannot open that board' : `${leftOff} attachments were left off: the people who added them cannot open that board`)
            return cards
          })
          if (cardId === c.id && !view.stacks.some((s) => s.id === stack)) navigate(`/deck/board/${id}`)
        }} />
    </div>
  )
}

// dropGhosts takes out a card shown while its making was on its way
// (a negative id) once the made card arrives by the event stream first.
function dropGhosts(v: BoardView, c: Change, me: number): BoardView {
  if (c.by !== me || !c.cards?.length) return v
  const made = c.cards
  return { ...v, cards: v.cards.filter((x) => x.id > 0 || !made.some((m) => m.stackId === x.stackId && m.title === x.title)) }
}

// keyIndex turns a keyboard aim (a place among the other cards) into the
// drop line's index in the list as drawn (the card itself still in it).
function keyIndex(list: Card[], id: number, k: number): number {
  const at = list.findIndex((c) => c.id === id)
  return at >= 0 && k > at ? k + 1 : k
}
