// Deck inside Hearth's frame: the boards
// in the left navigation (Upcoming cards, All boards with each board,
// Archived boards, Shared with you, Deleted boards with undo), the open
// board's stacks as columns in the content, and a card's or the board's
// details in the right sidebar.
//
// Routes: /deck (all boards), /deck/upcoming, /deck/archived,
// /deck/shared, /deck/board/<id>, /deck/board/<id>/card/<card>,
// /deck/new-card (an address of its own).
//
// Changes made anywhere reach this screen through the event stream
// ("deck" events, internal/deck/live.go): the board list reloads when a
// board's summary changed; the open board merges the change.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { ApiError } from '../../api/client'
import { on, onCatchUp } from '../../lib/events'
import { Link, match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useSeen } from '../../lib/seen'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavToggle } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, Button, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { BoardScreen } from './Board'
import { BoardDialog, ImportDialog, NewCardDialog } from './dialogs'
import { dapi, type Board, type Change } from './dapi'
import { Upcoming } from './Upcoming'
import './deck.css'

type Dialogs = { kind: 'new' } | { kind: 'edit'; board: Board } | { kind: 'import' } | { kind: 'card' }

export default function DeckScreen({ path, boot }: ScreenProps) {
  const me = boot.user?.id ?? 0
  const member = boot.user?.kind !== 'guest'
  const [boards, setBoards] = useSeen<Board[] | null>('boards', null)
  const [error, setError] = useState<unknown>(null)
  const [dialog, setDialog] = useState<Dialogs | null>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  // The open board hears the changes made to it from here.
  const boardListener = useRef<((c: Change) => void) | null>(null)

  const boardRoute = match('/deck/board/:id', path) ?? match('/deck/board/:id/card/:card', path)
  const boardId = Number(boardRoute?.id) || 0
  const cardId = Number(boardRoute?.card) || 0

  const load = useCallback(async () => {
    try {
      setBoards(await dapi.boards())
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => { void load() }, [load])
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const off = on('deck', (c: Change) => {
      boardListener.current?.(c)
      if (c.summary) {
        clearTimeout(t)
        t = setTimeout(() => void load(), 150)
      }
    })
    const back = onCatchUp(() => void load())
    return () => { off(); back(); clearTimeout(t) }
  }, [load])

  // /deck/new-card opens its dialog here.
  useEffect(() => {
    if (path === '/deck/new-card') { setDialog({ kind: 'card' }); navigate('/deck', true) }
  }, [path])

  const live = useMemo(() => (boards ?? []).filter((b) => !b.deletedAt && !b.archived), [boards])
  const archived = useMemo(() => (boards ?? []).filter((b) => !b.deletedAt && b.archived), [boards])
  const shared = useMemo(() => (boards ?? []).filter((b) => !b.deletedAt && !b.perm.owner), [boards])
  const deleted = useMemo(() => (boards ?? []).filter((b) => b.deletedAt), [boards])
  useUsable(boards !== null || !!error)

  const boardMenu = (e: React.MouseEvent, b: Board) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: boardActions(b) })
  }
  const boardActions = (b: Board): MenuAction[] => [
    { label: 'Edit board', icon: 'pencil', hidden: !b.perm.manage, run: () => setDialog({ kind: 'edit', board: b }) },
    { label: 'Duplicate board', icon: 'duplicate', hidden: !member, run: () => void act(async () => {
      const copy = await dapi.duplicateBoard(b.id)
      await load()
      navigate(`/deck/board/${copy.id}`)
    }) },
    { label: 'Export board', icon: 'download', run: () => { location.href = dapi.exportURL(b.id) } },
    { label: b.archived ? 'Unarchive board' : 'Archive board', icon: b.archived ? 'unarchive' : 'archive', hidden: !b.perm.manage,
      run: () => void act(async () => { await dapi.updateBoard(b.id, { archived: !b.archived }); await load() }) },
    'sep',
    { label: 'Leave board', icon: 'logout', hidden: b.perm.owner, danger: true, run: () => void act(async () => {
      if (!(await ask(`Leave ${b.title}? You will no longer see it.`, 'Leave'))) return
      await dapi.leave(b.id)
      await load()
      if (boardId === b.id) navigate('/deck', true)
    }) },
    { label: 'Delete board', icon: 'trash', hidden: !b.perm.manage, danger: true, run: () => void deleteBoard(b) },
  ]
  const act = async (fn: () => Promise<void>) => {
    try {
      await fn()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  const deleteBoard = (b: Board) => act(async () => {
    await dapi.deleteBoard(b.id)
    await load()
    if (boardId === b.id) navigate('/deck', true)
    toast(`${b.title} deleted`, { label: 'Undo', run: () => void act(async () => { await dapi.restoreBoard(b.id); await load() }) })
  })

  const boardRow = (b: Board) => (
    <NavItem key={b.id} name={b.title} lead={<span className="deck-dot" style={{ background: '#' + b.color }} />}
      href={`/deck/board/${b.id}`} active={b.id === boardId} className={b.shared ? 'deck-shared-row' : undefined}
      onContextMenu={(e) => boardMenu(e, b)}
      actions={<>
        {b.shared && <span className="deck-shared-mark" title={b.perm.owner ? 'Shared' : `Shared by ${b.owner.name}`}><Icon name="people" size={18} label={b.perm.owner ? 'Shared' : `Shared by ${b.owner.name}`} /></span>}
        <IconButton icon="more" label={`Actions for ${b.title}`} onClick={(e) => boardMenu(e, b)} />
      </>} />
  )

  const current = boards?.find((b) => b.id === boardId)
  return (
    <AppFrame className="deck-app" navigation={
      <AppNavigation label="Boards" top={member ? <Button kind="primary" icon="plus" onClick={() => setDialog({ kind: 'new' })}>New board</Button> : undefined}
        footer={member ? <NavItem name="Import board" icon="importIn" onClick={() => setDialog({ kind: 'import' })} /> : undefined}>
        <NavItem name="Upcoming cards" icon="calendarDay" href="/deck/upcoming" active={path === '/deck/upcoming'} />
        <NavItem name="All boards" icon="deck" href="/deck" active={path === '/deck'} count={live.length || undefined} />
        {boards === null && !error && <Loading />}
        <div className="deck-board-rows">{live.map(boardRow)}</div>
        {archived.length > 0 && <NavItem name="Archived boards" icon="archive" href="/deck/archived" active={path === '/deck/archived'} count={archived.length} />}
        {shared.length > 0 && <NavItem name="Shared with you" icon="people" href="/deck/shared" active={path === '/deck/shared'} count={shared.length} />}
        {deleted.length > 0 && (
          <>
            <NavCaption title="Deleted boards" />
            {deleted.map((b) => (
              <NavItem key={b.id} name={b.title} dim lead={<span className="deck-dot" style={{ background: '#' + b.color }} />}
                actions={<IconButton icon="restore" label={`Restore ${b.title}`} onClick={() => void act(async () => { await dapi.restoreBoard(b.id); await load(); toast(`${b.title} restored`) })} />} />
            ))}
          </>
        )}
      </AppNavigation>
    }>
      {boardId ? (
        <BoardScreen key={boardId} id={boardId} cardId={cardId} me={me} summary={current} listen={(f) => { boardListener.current = f }}
          onBoardMenu={(e, b) => boardMenu(e, b)} onBoardsChanged={load} />
      ) : (
        <div className="deck-page">
          <div className="deck-head">
            <NavToggle />
            <h1>{path === '/deck/upcoming' ? 'Upcoming cards' : path === '/deck/archived' ? 'Archived boards' : path === '/deck/shared' ? 'Shared with you' : 'All boards'}</h1>
          </div>
          {boards !== null && <ErrorText error={error} />}
          {path === '/deck/upcoming' ? <Upcoming /> : boards === null ? error ? <NotNow error={error} retry={load} /> : <Loading /> : (
            <BoardGrid boards={path === '/deck/archived' ? archived : path === '/deck/shared' ? shared : live}
              empty={path === '/deck/archived' ? 'No archived boards' : path === '/deck/shared' ? 'No boards shared with you' : 'No boards yet'}
              onNew={member && path === '/deck' ? () => setDialog({ kind: 'new' }) : undefined} onMenu={boardMenu} />
          )}
        </div>
      )}

      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <BoardDialog open={dialog?.kind === 'new' || dialog?.kind === 'edit'} board={dialog?.kind === 'edit' ? dialog.board : undefined} onClose={() => setDialog(null)}
        onSave={async (title, color) => {
          if (dialog?.kind === 'edit') {
            await dapi.updateBoard(dialog.board.id, { title, color })
            await load()
          } else {
            const b = await dapi.createBoard(title, color)
            await load()
            navigate(`/deck/board/${b.id}`)
          }
        }} />
      <ImportDialog open={dialog?.kind === 'import'} onClose={() => setDialog(null)} onDone={async (r) => {
        await load()
        toast(`Imported ${r.boards.length} ${r.boards.length === 1 ? 'board' : 'boards'}`)
        if (r.boards[0]) navigate(`/deck/board/${r.boards[0].id}`)
      }} />
      <NewCardDialog open={dialog?.kind === 'card'} boards={live.filter((b) => b.perm.edit)} onClose={() => setDialog(null)} />
    </AppFrame>
  )
}

// BoardGrid is the boards as tiles (All boards, Archived, Shared with you).
function BoardGrid({ boards, empty, onNew, onMenu }: { boards: Board[]; empty: string; onNew?: () => void; onMenu: (e: React.MouseEvent, b: Board) => void }) {
  if (!boards.length) return <Empty icon="deck" text={empty}>{onNew && <Button kind="primary" onClick={onNew}>New board</Button>}</Empty>
  return (
    <ul className="deck-grid">
      {boards.map((b) => (
        <li key={b.id} className="deck-tile" style={{ ['--board' as string]: '#' + b.color }} onContextMenu={(e) => onMenu(e, b)}>
          <Link href={`/deck/board/${b.id}`}>
            <span className="deck-tile-title">{b.title}</span>
            <span className="deck-tile-sub">{b.perm.owner ? (b.shared ? 'Shared' : 'Yours') : `Shared by ${b.owner.name}`}</span>
          </Link>
          <IconButton icon="more" label={`Actions for ${b.title}`} onClick={(e) => onMenu(e, b)} />
        </li>
      ))}
    </ul>
  )
}
