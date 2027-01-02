// The Tags section of a file's details: its tags as chips, each with its
// remove button, and a field that adds one (the person's existing tags
// offered as they type).
import { useEffect, useState, type FormEvent } from 'react'
import { useData } from '../../../lib/data'
import { Icon } from '../../../ui/icons'
import { Button, ErrorText, useAction } from '../../../ui/ui'
import { filesApi, type Item } from '../fapi'

export function TagsSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const [tags, setTags] = useState(item.tags)
  const [name, setName] = useState('')
  useEffect(() => setTags(item.tags), [item])
  const all = useData(() => filesApi.tags())
  // Shown at once; put back if the server refuses.
  const act = useAction(async (tag: string, on: boolean) => {
    const before = tags
    setTags((xs) => (on ? [...xs.filter((x) => x.name.toLowerCase() !== tag.toLowerCase()), { id: -Date.now(), name: tag }] : xs.filter((x) => x.name !== tag)))
    setName('')
    try {
      const t = await filesApi.setTag(item.path, tag, on)
      if (on) setTags((xs) => xs.map((x) => (x.name.toLowerCase() === t.name.toLowerCase() ? t : x)))
      onChanged()
    } catch (e) {
      setTags(before)
      throw e
    }
  })
  const add = (e: FormEvent) => {
    e.preventDefault()
    if (name.trim()) void act.run(name.trim(), true)
  }
  return (
    <div className="stack" style={{ gap: 8 }}>
      {tags.length > 0 && (
        <div className="chips">
          {tags.map((t) => (
            <span className="chip" key={t.id}>{t.name}<button aria-label={`Remove tag ${t.name}`} onClick={() => act.run(t.name, false)}><Icon name="x" size={14} /></button></span>
          ))}
        </div>
      )}
      <form className="dp-inline" onSubmit={add}>
        <input className="dp-field" list="tag-names" aria-label="Add a tag" placeholder="Add a tag" maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
        <datalist id="tag-names">{(all.data?.tags ?? []).map((t) => <option key={t.id} value={t.name} />)}</datalist>
        <Button type="submit" icon="plus" aria-label="Add tag" />
      </form>
      <ErrorText error={act.error} />
    </div>
  )
}
