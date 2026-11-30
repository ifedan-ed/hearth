// The Comments section of a file's details: what people wrote about it,
// oldest first as a conversation reads, one's own editable, and a box to
// add one (with dictation).
import { useRef, useState, type FormEvent } from 'react'
import { useData } from '../../../lib/data'
import { ago, when } from '../../../lib/format'
import { DictateButton } from '../../../ui/dictate/Dictate'
import { Avatar, Button, ErrorText, IconButton, Loading, useAction } from '../../../ui/ui'
import { filesApi, type Item } from '../fapi'

export function CommentsSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const { data, reload } = useData(() => filesApi.comments(item.path), [item.path])
  const [body, setBody] = useState('')
  const newBox = useRef<HTMLTextAreaElement>(null)
  const editBox = useRef<HTMLTextAreaElement>(null)
  const [editing, setEditing] = useState<{ id: number; body: string } | null>(null)
  const act = useAction(async (fn: () => Promise<unknown>) => {
    await fn()
    await reload()
    onChanged()
  })
  const add = (e: FormEvent) => {
    e.preventDefault()
    if (body.trim()) void act.run(async () => { await filesApi.addComment(item.path, body); setBody('') })
  }
  return (
    <>
      {!data ? <Loading /> : data.comments.length > 0 && (
        <ul className="feed">
          {data.comments.map((c) => (
            <li key={c.id}>
              <Avatar name={c.authorName || c.author} size={28} />
              <span className="what">
                <strong style={{ fontWeight: 500 }}>{c.authorName || c.author}</strong>{' '}
                {editing?.id === c.id ? (
                  <form className="comment-box stack" style={{ gap: 6 }} onSubmit={(e) => { e.preventDefault(); void act.run(async () => { await filesApi.editComment(item.path, c.id, editing.body); setEditing(null) }) }}>
                    <textarea ref={editBox} aria-label="Comment" value={editing.body} onChange={(e) => setEditing({ id: c.id, body: e.target.value })} />
                    <div className="row"><Button type="submit" kind="primary">Save</Button><Button type="button" onClick={() => setEditing(null)}>Cancel</Button><DictateButton target={editBox} /></div>
                  </form>
                ) : <span style={{ whiteSpace: 'pre-wrap' }}>{c.body}</span>}
              </span>
              <span className="row" style={{ gap: 0, alignItems: 'flex-start' }}>
                <time dateTime={c.createdAt} title={when(c.createdAt)}>{ago(c.createdAt)}</time>
                {c.mine && editing?.id !== c.id && <>
                  <IconButton icon="pencil" label="Edit comment" onClick={() => setEditing({ id: c.id, body: c.body })} />
                  <IconButton icon="trash" label="Delete comment" onClick={() => act.run(() => filesApi.deleteComment(item.path, c.id))} />
                </>}
              </span>
            </li>
          ))}
        </ul>
      )}
      <form className="comment-box stack" style={{ gap: 8 }} onSubmit={add}>
        <textarea ref={newBox} aria-label="New comment" placeholder="Comment" maxLength={10000} value={body} onChange={(e) => setBody(e.target.value)} />
        <ErrorText error={act.error} />
        <div className="actions"><DictateButton target={newBox} /><Button kind="primary" type="submit" busy={act.busy}>Post</Button></div>
      </form>
    </>
  )
}
