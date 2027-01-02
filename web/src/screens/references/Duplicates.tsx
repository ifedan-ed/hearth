// Duplicates: records of one library that are the same paper (the same
// DOI, PMID or ISBN, or the same title, year and first author), then
// those that may be (the same long title a year apart, or one copy
// without authors), for the whole library or one collection and those
// under it. A group is merged (Merge.tsx: the best of each field kept,
// the others to the trash) or marked Not duplicates, never dropped
// without a person's say. Each group carries its rows, so the screen
// never reads the whole library.
import { useEffect, useMemo, useState } from 'react'
import { navigate } from '../../lib/router'
import { NavToggle } from '../../ui/layout'
import { Badge, Button, Empty, ErrorText, Loading, toast } from '../../ui/ui'
import { MergeDialog } from './Merge'
import { placePath } from './ReferencesScreen'
import { collectionTree, rapi, type Collection, type DuplicateGroup } from './rapi'

const why: Record<string, string> = {
  doi: 'Same DOI', pmid: 'Same PMID', isbn: 'Same ISBN', title: 'Same title, year and author', similar: 'Similar: check',
}

type Props = { lib: number; name: string; coll: number; collections: Collection[]; canEdit: boolean; canDelete: boolean; onChanged: () => void }

export function Duplicates({ lib, name, coll, collections, canEdit, canDelete, onChanged }: Props) {
  const [groups, setGroups] = useState<DuplicateGroup[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [version, setVersion] = useState(0)
  const [merging, setMerging] = useState<DuplicateGroup | null>(null)
  useEffect(() => {
    let live = true
    setGroups(null)
    setError(null)
    rapi.duplicates(lib, coll || undefined).then((g) => { if (live) setGroups(g) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [lib, coll, version])
  const tree = useMemo(() => collectionTree(collections), [collections])
  const reload = () => { setVersion((v) => v + 1); onChanged() }

  const notDuplicates = async (g: DuplicateGroup) => {
    try {
      await rapi.distinct(lib, g.ids)
      toast('Marked as different references', { label: 'Undo', run: async () => { await rapi.distinct(lib, g.ids, true); reload() } })
      reload()
    } catch (e) {
      setError(e)
    }
  }

  return (
    <div className="ref-page">
      <div className="ref-head">
        <NavToggle />
        <h1 className="ref-title">Duplicates</h1>
        <select className="ref-dupe-scope" value={coll} aria-label="Find duplicates in"
          onChange={(e) => navigate(placePath({ lib, coll: Number(e.target.value), view: 'duplicates' }))}>
          <option value={0}>All of {name}</option>
          {tree.map(({ c, depth }) => <option key={c.id} value={c.id}>{'  '.repeat(depth) + c.name}</option>)}
        </select>
      </div>
      <ErrorText error={error} />
      {groups === null ? (error ? <Button onClick={() => setVersion((v) => v + 1)}>Try again</Button> : <Loading />) : groups.length === 0 ? <Empty icon="checkSquare" text="No duplicates found" /> : (
        <ul className="ref-dupes">
          {groups.map((g) => (
            <li key={g.reason + g.ids.join('-')} className="ref-dupe">
              <div className="ref-dupe-head">
                <Badge tone={g.possible ? 'warn' : 'accent'}>{why[g.reason] ?? g.reason}</Badge>
                <span className="grow" />
                {canEdit && <Button kind="ghost" onClick={() => void notDuplicates(g)}>Not duplicates</Button>}
                {canDelete && <Button icon="merge" onClick={() => setMerging(g)}>Merge</Button>}
              </div>
              <ul>
                {g.items.map((r) => (
                  <li key={r.id} className="ref-dupe-row">
                    <button type="button" className="ref-row-main" onClick={() => navigate(placePath({ lib, record: r.id }))}>
                      <span className="ref-row-title">{r.title || '(no title)'}</span>
                      <span className="ref-row-sub">{[r.authors, r.container, r.year || '', r.doi || (r.pmid ? 'PMID ' + r.pmid : ''), 'added ' + new Date(r.added).toLocaleDateString()].filter(Boolean).join(' · ')}</span>
                    </button>
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      )}
      {merging && <MergeDialog lib={lib} ids={merging.ids} onClose={() => setMerging(null)}
        onDone={(kept) => {
          setMerging(null)
          toast(`${merging.ids.length - 1 === 1 ? '1 copy' : `${merging.ids.length - 1} copies`} merged and moved to the trash`,
            { label: 'Open', run: () => navigate(placePath({ lib, record: kept })) })
          reload()
        }} />}
    </div>
  )
}
