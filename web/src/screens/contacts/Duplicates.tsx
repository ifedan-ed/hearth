// Duplicates: contacts that look like one person (same email or phone, or
// nearly the same name), each set with the card to keep chosen; merging
// keeps every distinct field of all of them on that card.
import { useCallback, useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { goBack, Link } from '../../lib/router'
import { EditorBar } from '../../ui/editorbar'
import { Badge, Button, Empty, IconButton, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { Dot, type Collection } from '../pim/collections'
import { capi, contactPath, keyOf, type DuplicateSet } from './capi'
import { Photo } from './Contacts'

const why: Record<string, string> = { email: 'Same email', phone: 'Same phone', name: 'Similar name' }
const keyOfSet = (s: DuplicateSet) => s.contacts!.map(keyOf).join('|')

export function Duplicates({ books, onChanged }: { books: Collection[]; onChanged: () => void }) {
  const [sets, setSets] = useState<DuplicateSet[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  // The card to keep, by the set's own key: sets leave the list.
  const [keep, setKeep] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(-1)
  const load = useCallback(() => capi.duplicates().then((x) => { setSets(x); setError(null) }, setError), [])
  useEffect(() => { void load() }, [load])
  const bookOf = (id: number) => books.find((b) => b.id === id)

  const merge = async (i: number) => {
    const set = sets![i]
    const first = keep[keyOfSet(set)] ?? keyOf(set.contacts![0])
    const ordered = [...set.contacts!].sort((a, b) => (keyOf(a) === first ? -1 : keyOf(b) === first ? 1 : 0))
    setBusy(i)
    try {
      const m = await capi.merge(ordered.map((c) => ({ book: c.book, uri: c.uri })))
      setSets((xs) => xs!.filter((x) => x !== set))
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
      <EditorBar lead={<span className="only-phone"><IconButton icon="back" label="Back to the list" onClick={() => goBack('/contacts')} /></span>} title="Duplicates" />
      {error ? <NotNow error={error} retry={load} /> : sets === null ? <Loading /> : sets.length === 0 ? <Empty icon="checkSquare" text="No duplicates found" /> : (
        <>
          <p className="muted">{sets.length === 1 ? 'One set of contacts looks' : `${sets.length} sets of contacts look`} like the same person. Choose the one to keep; the others are merged into it.</p>
          <ul className="dupe-sets">
            {sets.map((s, i) => (
              <li key={keyOfSet(s)} className="dupe-set">
                <div className="dupe-why">{(s.reasons ?? []).map((r) => <Badge key={r} tone="accent">{why[r] ?? r}</Badge>)}</div>
                <fieldset>
                  <legend className="sr-only">Keep which</legend>
                  {s.contacts!.map((c, j) => {
                    const k = keyOf(c)
                    const chosen = (keep[keyOfSet(s)] ?? keyOf(s.contacts![0])) === k
                    const b = bookOf(c.book)
                    return (
                      <label key={k} className={`dupe-card${chosen ? ' on' : ''}`}>
                        <input type="radio" name={`keep-${keyOfSet(s)}`} checked={chosen} onChange={() => setKeep((x) => ({ ...x, [keyOfSet(s)]: k }))} />
                        <Photo c={c} size={40} />
                        <span className="crow-text">
                          <span className="crow-name">{c.fn}</span>
                          <span className="crow-sub">{[c.email, c.phone, c.org].filter(Boolean).join(' · ')}</span>
                        </span>
                        {b && <span className="dupe-book"><Dot color={b.color} />{b.name}</span>}
                        <Link href={contactPath(c)} className="dupe-open" aria-label={`Open ${c.fn} ${j + 1}`}>Open</Link>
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
