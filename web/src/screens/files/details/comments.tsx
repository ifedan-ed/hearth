// The Comments section of a file's details: what people wrote about it,
// oldest first as a conversation reads, one's own editable, and a box to
// add one. The box and the text are every comment's (ui/comments).
import { useState } from 'react'
import { useData } from '../../../lib/data'
import { ago, when } from '../../../lib/format'
import { CommentBox } from '../../../ui/comments/CommentBox'
import { CommentText } from '../../../ui/comments/CommentText'
import { Avatar, ErrorText, IconButton, useAction } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { filesApi, type Item } from '../fapi'

export function CommentsSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const { data, error, reload } = useData(() => filesApi.comments(item.path), [item.path, item.comments])
  const [editing, setEditing] = useState(0)
  const changed = async () => {
    await reload()
    onChanged()
  }
  const del = useAction(async (id: number) => {
    await filesApi.deleteComment(item.path, id)
    await changed()
  })
  return (
    <>
      {!data ? <Waiting error={error} retry={reload} /> : data.comments.length > 0 && (
        <ul className="feed">
          {data.comments.map((c) => (
            <li key={c.id}>
              <Avatar name={c.authorName || c.author} size={28} />
              <div className="what">
                <strong style={{ fontWeight: 500 }}>{c.authorName || c.author}</strong>
                {editing === c.id
                  ? <CommentBox label="Comment" action="Save" text={c.body} autoFocus onCancel={() => setEditing(0)}
                      onSend={async (body) => { await filesApi.editComment(item.path, c.id, body); await changed(); setEditing(0) }} />
                  : <CommentText text={c.body} />}
              </div>
              {editing !== c.id && (
                <span className="row" style={{ gap: 0, alignItems: 'flex-start' }}>
                  <time dateTime={c.createdAt} title={when(c.createdAt)}>{ago(c.createdAt)}</time>
                  {c.mine && <>
                    <IconButton icon="pencil" label="Edit comment" onClick={() => setEditing(c.id)} />
                    <IconButton icon="trash" label="Delete comment" onClick={() => void del.run(c.id)} />
                  </>}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      <ErrorText error={del.error} />
      <CommentBox label="New comment" placeholder="Comment" onSend={async (body) => { await filesApi.addComment(item.path, body); await changed() }} />
    </>
  )
}
