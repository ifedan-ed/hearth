// Comments under a page, news post or wiki page (docs/spaces.md,
// "Comments"): threads one level deep, newest first with their replies in
// order, @mentions of people who can see the page, reactions, editing and
// deleting one's own (managers: any), held comments marked for their
// author and reviewed in place by managers. The server decides everything
// (internal/spaces comments.go); this draws what it says one may do. The
// box and the text are every comment's (ui/comments).
//
// Live: while shown, the tab says it is watching (again every minute) and
// reads the comments again when the server says they changed.
import { useCallback, useEffect, useState } from 'react'
import { api, type Schemas } from '../../../api/client'
import { on, onCatchUp } from '../../../lib/events'
import { ago, when } from '../../../lib/format'
import { CommentBox } from '../../../ui/comments/CommentBox'
import { CommentText } from '../../../ui/comments/CommentText'
import { RowMenu, type MenuAction } from '../../../ui/rowmenu'
import { ask, Avatar, Badge, Button, ErrorText, IconButton, toast, useAction } from '../../../ui/ui'
import { scoreText } from '../held'
import './comments.css'

type View = Schemas['CommentsView']
type Comment = Schemas['ThreadComment']
type Person = Schemas['Mentionable']

// The reactions there are (comments.Reactions), as they are shown.
const REACTIONS: { key: string; emoji: string; name: string }[] = [
  { key: 'like', emoji: '👍', name: 'Like' },
  { key: 'love', emoji: '❤️', name: 'Love' },
  { key: 'celebrate', emoji: '🎉', name: 'Celebrate' },
  { key: 'laugh', emoji: '😄', name: 'Laugh' },
  { key: 'wow', emoji: '😮', name: 'Wow' },
  { key: 'sad', emoji: '😢', name: 'Sad' },
]
const emojiOf = (key: string) => REACTIONS.find((r) => r.key === key)?.emoji ?? key

// The heartbeat that keeps this tab among the page's watchers
// (events.WatchEvery on the server).
const WATCH_MS = 60_000

export function PageComments({ space, page }: { space: number; page: number }) {
  const base = `/spaces/${space}/pages/${page}/comments`
  const [view, setView] = useState<View | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(() => api<View>('GET', base).then(setView, setError), [base])
  useEffect(() => {
    void load()
    const watch = () => void api('POST', `${base}/watch`).catch(() => { /* live updates are a nicety */ })
    watch()
    const beat = setInterval(watch, WATCH_MS)
    const off = on('spaces', (d: { comments?: number }) => { if (d.comments === page) void load() })
    const offCatch = onCatchUp(() => void load())
    return () => { clearInterval(beat); off(); offCatch() }
  }, [base, page, load])
  if (!view?.on) return error ? <ErrorText error={error} /> : null
  const all = view.comments
  const threads = all.filter((c) => !c.parentId).reverse()
  const count = all.filter((c) => !c.held).length
  return (
    <section className="pc" aria-label="Comments">
      <h3 className="pc-title">Comments{count > 0 && <span className="pc-count">{count}</span>}</h3>
      {view.canComment && <Composer base={base} onPosted={load} />}
      {threads.length > 0 && (
        <ul className="pc-threads">
          {threads.map((t) => (
            <li key={t.id} className="pc-thread">
              <CommentRow base={base} c={t} view={view} onChanged={load} />
              <Replies base={base} thread={t} replies={all.filter((c) => c.parentId === t.id)} view={view} onChanged={load} />
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

// Replies are a thread's answers and, for those who may write, a reply box
// opened by Reply.
function Replies({ base, thread, replies, view, onChanged }: { base: string; thread: Comment; replies: Comment[]; view: View; onChanged: () => Promise<void> }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      {replies.length > 0 && (
        <ul className="pc-replies">
          {replies.map((r) => <li key={r.id}><CommentRow base={base} c={r} view={view} onChanged={onChanged} /></li>)}
        </ul>
      )}
      {view.canComment && (open
        ? <div className="pc-replies"><Composer base={base} parent={thread.id} autoFocus onPosted={async () => { await onChanged(); setOpen(false) }} onCancel={() => setOpen(false)} /></div>
        : <div className="pc-reply-open"><Button kind="ghost" icon="reply" onClick={() => setOpen(true)}>Reply</Button></div>)}
    </>
  )
}

// Composer writes a comment or a reply, or changes one (edit), with
// @mentions picked from the people who can see the page. onPosted reads the
// comments again before it closes the box: closed first, the words were
// nowhere (or, edited, the old ones again) until the answer came.
function Composer({ base, parent, autoFocus, onPosted, onCancel, edit }: {
  base: string; parent?: number; autoFocus?: boolean; onPosted: () => Promise<void> | void; onCancel?: () => void; edit?: Comment
}) {
  return (
    <CommentBox label={edit ? 'Edit comment' : parent ? 'Reply' : 'Add a comment'} action={edit ? 'Save' : parent ? 'Reply' : 'Post'}
      text={edit?.body} mentioned={edit?.mentioned} autoFocus={autoFocus} onCancel={onCancel}
      find={async (q) => (q ? (await api<{ people: Person[] }>('GET', `${base}/people?q=${encodeURIComponent(q)}`)).people : [])}
      onSend={async (body, mentions) => {
        if (edit) {
          await api('PUT', `${base}/${edit.id}`, { body, mentions })
        } else {
          const c = await api<Comment>('POST', base, { body, mentions, parentId: parent })
          if (c.held) toast('Held for review')
        }
        await onPosted()
      }} />
  )
}

// CommentRow is one comment: who and when, the text with its mentions,
// its reactions, and what one may do with it.
function CommentRow({ base, c, view, onChanged }: { base: string; c: Comment; view: View; onChanged: () => Promise<void> }) {
  const [editing, setEditing] = useState(false)
  const [picking, setPicking] = useState(false)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await onChanged() })
  const react = (key: string, mine: boolean) => act.run(() => api('POST', `${base}/${c.id}/react`, { reaction: key, on: !mine }))
  const del = () => act.run(async () => {
    if (await ask('Delete this comment?', 'Delete')) await api('DELETE', `${base}/${c.id}`)
  })
  const review = (approve: boolean) => act.run(async () => {
    await api('POST', `/space-comments/${c.id}/review`, { approve })
    toast(approve ? 'Approved' : 'Rejected')
  })
  const actions: MenuAction[] = [
    { label: 'Edit', icon: 'pencil', run: () => setEditing(true), hidden: !c.mine },
    { label: 'Delete', icon: 'trash', danger: true, run: () => void del(), hidden: !c.mine && !view.canManage },
  ]
  const mine = new Set<string>(c.reactions.filter((r) => r.mine).map((r) => r.reaction))
  return (
    <article className={`pc-comment${c.held ? ' held' : ''}`} aria-label={`Comment by ${c.authorName || 'Someone'}`}>
      <Avatar name={c.authorName || '?'} size={32} />
      <div className="pc-main">
        <div className="pc-head">
          <strong>{c.authorName || 'Someone'}</strong>
          <time dateTime={c.createdAt} title={when(c.createdAt)}>{ago(c.createdAt)}{c.editedAt ? ' · edited' : ''}</time>
          {c.held && <Badge tone="warn">Held for review</Badge>}
          {actions.some((a) => a !== 'sep' && !a.hidden) && !editing && (
            <IconButton icon="more" label="Comment actions" onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.left, y: r.bottom }) }} />
          )}
        </div>
        {editing
          ? <Composer base={base} edit={c} autoFocus onPosted={async () => { await onChanged(); setEditing(false) }} onCancel={() => setEditing(false)} />
          : <CommentText text={c.body} people={c.mentioned} />}
        {c.held && view.canManage && c.scores && (
          <p className="pc-scores muted">{scoreText(c.scores)}</p>
        )}
        <ErrorText error={act.error} />
        {!c.held && (
          <div className="pc-reactions">
            {c.reactions.map((r) => (
              <button key={r.reaction} type="button" className={`pc-chip${r.mine ? ' mine' : ''}`} aria-pressed={r.mine}
                aria-label={`${REACTIONS.find((x) => x.key === r.reaction)?.name ?? r.reaction}: ${r.count}`} onClick={() => void react(r.reaction, r.mine)}>
                <span aria-hidden="true">{emojiOf(r.reaction)}</span>{r.count}
              </button>
            ))}
            <IconButton icon="react" label="React" aria-expanded={picking} onClick={() => setPicking((p) => !p)} />
          </div>
        )}
        {picking && (
          <div className="pc-pick" role="group" aria-label="Reactions">
            {REACTIONS.map((r) => (
              <button key={r.key} type="button" aria-label={r.name} aria-pressed={mine.has(r.key)} className={mine.has(r.key) ? 'mine' : ''}
                onClick={() => { setPicking(false); void react(r.key, mine.has(r.key)) }}>{r.emoji}</button>
            ))}
          </div>
        )}
        {c.held && view.canManage && (
          <div className="actions pc-review">
            <Button busy={act.busy} onClick={() => void review(false)}>Reject</Button>
            <Button kind="primary" busy={act.busy} onClick={() => void review(true)}>Approve</Button>
          </div>
        )}
      </div>
      {menu && <RowMenu at={menu} actions={actions} close={() => setMenu(null)} />}
    </article>
  )
}
