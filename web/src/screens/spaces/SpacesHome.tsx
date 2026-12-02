// The Spaces home, as SharePoint's start page: one's spaces, and the news
// from every space one can read, newest first. Members (not guests) make
// communication spaces here; team spaces come with their teams. With no
// space yet, New space stands in the empty state itself (one button, not a
// second one in the header), so the first step is where the eye lands.
import { useState, type FormEvent } from 'react'
import { api, type User } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Dialog, Empty, ErrorText, Field, Loading, Page, useAction } from '../../ui/ui'
import { NewsCards } from './news'
import { spaceHref, type NewsItem, type Space } from './sapi'

export default function SpacesHome({ user, spaces, reload }: { user: User; spaces: Space[] | null; reload: () => unknown }) {
  const news = useData(() => api<{ news: NewsItem[] }>('GET', '/spaces/news?scope=all&limit=12'))
  const [creating, setCreating] = useState(false)
  useUsable(spaces !== null)
  const canCreate = user.kind !== 'guest'
  const create = <Button kind="primary" icon="plus" onClick={() => setCreating(true)}>New space</Button>
  const none = spaces !== null && spaces.length === 0
  return (
    <Page title="Spaces" action={canCreate && !none && create}>
      {spaces === null ? <Loading /> : none ? (
        <Empty icon="spaces" text="No spaces yet">{canCreate && create}</Empty>
      ) : (
        <>
          <h2 className="space-section">Your spaces</h2>
          <div className="space-cards">
            {spaces.map((s) => (
              <Link key={s.id} href={spaceHref(s.slug)} className="space-card">
                <span className="space-logo big" aria-hidden>{s.title.slice(0, 1).toUpperCase()}</span>
                <span className="space-card-text">
                  <strong>{s.title}</strong>
                  <span className="muted">{s.isHub ? 'Hub' : s.kind === 'team' ? 'Team space' : 'Space'}</span>
                </span>
              </Link>
            ))}
          </div>
        </>
      )}
      <h2 className="space-section">News</h2>
      {news.data === null ? <Loading /> : news.data.news.length === 0
        ? <p className="muted">No news yet.</p>
        : <NewsCards news={news.data.news} />}
      <CreateSpace open={creating} onClose={() => setCreating(false)} onMade={(s) => { void reload(); navigate(spaceHref(s.slug)) }} />
    </Page>
  )
}

const templates: { id: 'topic' | 'showcase' | 'blank'; name: string }[] = [
  { id: 'topic', name: 'Topic' }, { id: 'showcase', name: 'Showcase' }, { id: 'blank', name: 'Blank' },
]

function CreateSpace({ open, onClose, onMade }: { open: boolean; onClose: () => void; onMade: (s: Space) => void }) {
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [template, setTemplate] = useState<'topic' | 'showcase' | 'blank'>('topic')
  const [everyone, setEveryone] = useState(false)
  const make = useAction(async () => {
    const s = await api<Space>('POST', '/spaces', { title, description, template, everyone })
    onMade(s)
    onClose()
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void make.run()
  }
  return (
    <Dialog open={open} title="New space" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <Field label="Description" maxLength={1000} value={description} onChange={(e) => setDescription(e.target.value)} />
        <fieldset className="choice block">
          <legend>Design</legend>
          {templates.map((t) => (
            <label key={t.id}><input type="radio" name="template" checked={template === t.id} onChange={() => setTemplate(t.id)} />{t.name}</label>
          ))}
        </fieldset>
        <label className="check-row"><input type="checkbox" checked={everyone} onChange={(e) => setEveryone(e.target.checked)} />Everyone may read it (not guests)</label>
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}
