// The New space dialog: a communication space's name, description, design
// and whether everyone may read it. Shared by the Spaces home and Files'
// Spaces view (which loads it only when opened), so there is one way to
// make a space.
import { useState, type FormEvent } from 'react'
import { api } from '../../api/client'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import type { Space } from './sapi'

const templates: { id: 'topic' | 'showcase' | 'blank'; name: string }[] = [
  { id: 'topic', name: 'Topic' }, { id: 'showcase', name: 'Showcase' }, { id: 'blank', name: 'Blank' },
]

export default function NewSpace({ open, onClose, onMade }: { open: boolean; onClose: () => void; onMade: (s: Space) => void }) {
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
