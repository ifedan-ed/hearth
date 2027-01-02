// Deck's dialogs: a board's title and colour, importing a Deck export,
// a new card (/deck/new-card), moving a card to another board, and
// choosing files from Hearth Files to attach.
import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { type Item } from '../files/fapi'
import { Crumbs, useFolder } from '../files/pick'
import { stacksOf } from './board'
import { COLORS, dapi, type Board, type BoardView, type Imported } from './dapi'

// BoardDialog makes a board or changes one's title and colour.
export function BoardDialog({ open, board, onSave, onClose }: { open: boolean; board?: Board; onSave: (title: string, color: string) => Promise<void>; onClose: () => void }) {
  const [title, setTitle] = useState('')
  const [color, setColor] = useState(COLORS[0])
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!open) return
    setTitle(board?.title ?? '')
    setColor(board?.color ?? COLORS[Math.floor(Math.random() * COLORS.length)])
    setError(null)
  }, [open, board])
  const save = async () => {
    setBusy(true)
    try {
      await onSave(title, color)
      onClose()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open={open} title={board ? 'Edit board' : 'New board'} onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save() }}>
        <Field label="Title" value={title} maxLength={100} required autoFocus onChange={(e) => setTitle(e.target.value)} />
        <ColorPicker value={color} onChange={setColor} />
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={busy} disabled={!title.trim()}>{board ? 'Save' : 'Create'}</Button>
        </div>
      </form>
    </Dialog>
  )
}

// ColorPicker is Deck's row of colours.
export function ColorPicker({ value, onChange }: { value: string; onChange: (c: string) => void }) {
  return (
    <div className="deck-colors" role="radiogroup" aria-label="Colour">
      {COLORS.map((c) => (
        <button key={c} type="button" role="radio" aria-checked={value === c} aria-label={'#' + c} className="deck-color"
          style={{ background: '#' + c }} onClick={() => onChange(c)}>
          {value === c && <Icon name="check" size={16} />}
        </button>
      ))}
    </div>
  )
}

// ImportDialog reads a Deck export (JSON) into new boards.
export function ImportDialog({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: (r: Imported) => Promise<void> }) {
  const [file, setFile] = useState<File | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<Imported | null>(null)
  useEffect(() => { if (open) { setFile(null); setError(null); setResult(null) } }, [open])
  const go = async () => {
    if (!file) return
    setBusy(true)
    try {
      const r = await dapi.importFile(file)
      setResult(r)
      await onDone(r)
      if (!r.unmatched.length && !r.missingFiles?.length) onClose()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open={open} title="Import board" onClose={onClose}>
      {result ? (
        <>
          {result.unmatched.length > 0 && <p>Not on this server, so left out: {result.unmatched.join(', ')}</p>}
          {(result.missingFiles?.length ?? 0) > 0 && <p>Attachments not in your Files, so left off: {result.missingFiles.join(', ')}</p>}
          <div className="actions"><Button kind="primary" onClick={onClose}>Close</Button></div>
        </>
      ) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void go() }}>
          <div className="field">
            <label htmlFor="deck-import">Deck boards (JSON export)</label>
            <input id="deck-import" type="file" accept=".json,application/json" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
          </div>
          <ErrorText error={error} />
          <div className="actions">
            <Button type="button" onClick={onClose}>Cancel</Button>
            <Button type="submit" kind="primary" busy={busy} disabled={!file}>Import</Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}

// StackChooser picks a board (those one may edit) and one of its stacks.
function StackChooser({ boards, board, setBoard, stack, setStack }: {
  boards: Board[]; board: number; setBoard: (id: number) => void; stack: number; setStack: (id: number) => void
}) {
  const [view, setView] = useState<BoardView | null>(null)
  useEffect(() => {
    setView(null)
    setStack(0) // never one of the board chosen before
    if (!board) return
    let live = true
    void dapi.board(board).then((v) => {
      if (!live) return
      setView(v)
      setStack(stacksOf(v)[0]?.id ?? 0)
    }, () => live && setStack(0))
    return () => { live = false }
  }, [board, setStack])
  return (
    <>
      <div className="field">
        <label htmlFor="deck-pick-board">Board</label>
        <select id="deck-pick-board" value={board || ''} onChange={(e) => setBoard(Number(e.target.value))}>
          <option value="" disabled>Choose a board</option>
          {boards.map((b) => <option key={b.id} value={b.id}>{b.title}</option>)}
        </select>
      </div>
      <div className="field">
        <label htmlFor="deck-pick-stack">Stack</label>
        <select id="deck-pick-stack" value={stack || ''} disabled={!view} onChange={(e) => setStack(Number(e.target.value))}>
          {view && stacksOf(view).length === 0 && <option value="">The board has no stacks</option>}
          {view && stacksOf(view).map((s) => <option key={s.id} value={s.id}>{s.title}</option>)}
        </select>
      </div>
    </>
  )
}

// NewCardDialog makes a card from /deck/new-card: a board, a stack, a
// title; the card opens.
export function NewCardDialog({ open, boards, onClose }: { open: boolean; boards: Board[]; onClose: () => void }) {
  const [board, setBoard] = useState(0)
  const [stack, setStack] = useState(0)
  const [title, setTitle] = useState('')
  const { run, busy, error, setError } = useAction(async () => {
    const c = await dapi.createCard(stack, title)
    onClose()
    navigate(`/deck/board/${c.boardId}/card/${c.id}`)
  })
  useEffect(() => { if (open) { setBoard(0); setTitle(''); setError(null) } }, [open, setError])
  // The first board, once the boards are there; a list that only changed
  // leaves what was chosen and typed.
  useEffect(() => { if (open && !boards.some((b) => b.id === board)) setBoard(boards[0]?.id ?? 0) }, [open, boards, board])
  return (
    <Dialog open={open} title="New card" onClose={onClose}>
      {boards.length === 0 ? <p className="muted">No board to add a card to</p> : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void run() }}>
          <StackChooser boards={boards} board={board} setBoard={setBoard} stack={stack} setStack={setStack} />
          <Field label="Title" value={title} maxLength={255} required onChange={(e) => setTitle(e.target.value)} />
          <ErrorText error={error} />
          <div className="actions">
            <Button type="button" onClick={onClose}>Cancel</Button>
            <Button type="submit" kind="primary" busy={busy} disabled={!stack || !title.trim()}>Create</Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}

// MoveCardDialog moves a card to a stack on any board one may edit.
export function MoveCardDialog({ open, boards, from, onMove, onClose }: {
  open: boolean; boards: Board[]; from: number; onMove: (stack: number, board: number) => Promise<void>; onClose: () => void
}) {
  const [board, setBoard] = useState(from)
  const [stack, setStack] = useState(0)
  const { run, busy, error, setError } = useAction(async () => { await onMove(stack, board); onClose() })
  useEffect(() => { if (open) { setBoard(from); setError(null) } }, [open, from, setError])
  return (
    <Dialog open={open} title="Move card" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void run() }}>
        <StackChooser boards={boards} board={board} setBoard={setBoard} stack={stack} setStack={setStack} />
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={busy} disabled={!stack}>Move</Button>
        </div>
      </form>
    </Dialog>
  )
}

// FilesPicker chooses files from Hearth Files (folders open on click,
// files tick on and off); they are attached where they are. Drawn only
// while open (it lists a folder as soon as it is).
export function FilesPicker({ open, onPick, onClose }: { open: boolean; onPick: (file: Item) => Promise<unknown>; onClose: () => void }) {
  const [path, setPath] = useState('/')
  const [chosen, setChosen] = useState<Map<number, Item>>(new Map())
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const { items, error: listError } = useFolder(path)
  useEffect(() => { if (open) { setPath('/'); setChosen(new Map()); setError(null) } }, [open])
  const flip = (it: Item) => {
    const next = new Map(chosen)
    if (next.has(it.id)) next.delete(it.id)
    else next.set(it.id, it)
    setChosen(next)
  }
  return (
    <Dialog open={open} wide title="Attach from Files" onClose={onClose}>
      <Crumbs path={path} go={setPath} className="deck-pick-crumbs" />
      <ErrorText error={listError ?? error} />
      <ul className="deck-pick" role="listbox" aria-multiselectable="true" aria-label="Files">
        {items === null ? <li><Loading /></li> : items.length === 0 ? <li className="muted deck-pick-empty">Empty folder</li> : items.map((it) => (
          <li key={it.path}>
            {it.isDir
              ? <button type="button" className="deck-pick-row" onClick={() => setPath(it.path)}><Icon name="folder" size={20} /><span className="deck-pick-name">{it.name}</span><Icon name="chevron" size={16} /></button>
              : <button type="button" className={`deck-pick-row${chosen.has(it.id) ? ' chosen' : ''}`} role="option" aria-selected={chosen.has(it.id)} onClick={() => flip(it)}>
                <Icon name={chosen.has(it.id) ? 'circleCheck' : 'file'} size={20} /><span className="deck-pick-name">{it.name}</span>
              </button>}
          </li>
        ))}
      </ul>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} disabled={chosen.size === 0} onClick={async () => {
          setBusy(true)
          try {
            // One attached is no longer chosen: after a failure Attach goes on with the rest.
            for (const it of chosen.values()) {
              await onPick(it)
              setChosen((now) => new Map([...now].filter(([id]) => id !== it.id)))
            }
            onClose()
          } catch (e) {
            setError(e instanceof ApiError ? e : new ApiError(0, 'error', 'Not attached'))
          } finally {
            setBusy(false)
          }
        }}>Attach{chosen.size ? ` ${chosen.size}` : ''}</Button>
      </div>
    </Dialog>
  )
}
