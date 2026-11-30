// Duplicates: contacts that look like one person (same email or phone, or
// nearly the same name), each set with the card to keep chosen; merging
// keeps every distinct field of all of them on that card.
import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { navigate } from '../../lib/router'
import { EditorBar } from '../../ui/editorbar'
import { Badge, Button, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { Dot, type Collection } from '../pim/collections'
import { capi, contactPath, keyOf, type DuplicateSet } from './capi'
import { Photo } from './Contacts'

const why: Record<string, string> = { email: 'Same email', phone: 'Same phone', name: 'Similar name' }

export function Duplicates({ books, onChanged }: { books: Collection[]; onChanged: () => void }) {
  const [sets, setSets] = useState<DuplicateSet[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [keep, setKeep] = useState<Record<number, string>>({})
  const [busy, setBusy] = useState(-1)
  useEffect(() => {
    capi.duplicates().then(setSets, setError)
  }, [])
  const bookOf = (id: number) => books.find((b) => b.id === id)

  const merge = async (i: number) => {
    const set = sets![i]
    const first = keep[i] ?? keyOf(set.contacts![0])
    const ordered = [...set.contacts!].sort((a, b) => (keyOf(a) === first ? -1 : keyOf(b) === first ? 1 : 0))
    setBusy(i)
    try {
      const m = await capi.merge(ordered.map((c) => ({ book: c.book, uri: c.uri })))
      setSets((xs) => xs!.filter((_, j) => j !== i))
      toast(`Merged into ${m.fn}`)
      onChanged()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not merge')
    } finally {
      setBusy(-1)
    }
  }

  return (
    <div className="cdupes">
      <EditorBar lead={<span className="only-phone"><IconButton icon="back" label="Back to the list" onClick={() => navigate('/contacts')} /></span>} title="Duplicates" />
      <ErrorText error={error} />
      {sets === null ? <Loading /> : sets.length === 0 ? <Empty icon="checkSquare" text="No duplicates found" /> : (
        <>
          <p className="muted">{sets.length === 1 ? 'One set of contacts looks' : `${sets.length} sets of contacts look`} like the same person. Choose the one to keep; the others are merged into it.</p>
          <ul className="dupe-sets">
            {sets.map((s, i) => (
              <li key={s.contacts!.map(keyOf).join('|')} className="dupe-set">
                <div className="dupe-why">{(s.reasons ?? []).map((r) => <Badge key={r} tone="accent">{why[r] ?? r}</Badge>)}</div>
                <fieldset>
                  <legend className="sr-only">Keep which</legend>
                  {s.contacts!.map((c, j) => {
                    const k = keyOf(c)
                    const chosen = (keep[i] ?? keyOf(s.contacts![0])) === k
                    const b = bookOf(c.book)
                    return (
                      <label key={k} className={`dupe-card${chosen ? ' on' : ''}`}>
                        <input type="radio" name={`keep-${i}`} checked={chosen} onChange={() => setKeep((x) => ({ ...x, [i]: k }))} />
                        <Photo c={c} size={40} />
                        <span className="crow-text">
                          <span className="crow-name">{c.fn}</span>
                          <span className="crow-sub">{[c.email, c.phone, c.org].filter(Boolean).join(' · ')}</span>
                        </span>
                        {b && <span className="dupe-book"><Dot color={b.color} />{b.name}</span>}
                        <a href={contactPath(c)} onClick={(e) => { e.preventDefault(); navigate(contactPath(c)) }} className="dupe-open" aria-label={`Open ${c.fn} ${j + 1}`}>Open</a>
                      </label>
                    )
                  })}
                </fieldset>
                <div className="actions">
                  <Button onClick={() => setSets((xs) => xs!.filter((_, j) => j !== i))}>Not the same</Button>
                  <Button kind="primary" icon="merge" busy={busy === i} onClick={() => void merge(i)}>Merge {s.contacts!.length}</Button>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  )
}
